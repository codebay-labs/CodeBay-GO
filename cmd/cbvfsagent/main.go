//go:build linux

// cbvfsagent mounts a Mac share (reached over an ssh -R unix socket speaking
// sftp) as a local FUSE directory. No root, no install: /dev/fuse is 0666 and
// fusermount3 is setuid on mainstream distros. Exits when the mount goes away.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"github.com/pkg/sftp"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: cbvfsagent <socket> <mountpoint>")
		os.Exit(2)
	}
	sock, mnt := os.Args[1], os.Args[2]
	if err := os.MkdirAll(mnt, 0755); err != nil {
		fatal(err)
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		fatal(err)
	}
	cl, err := sftp.NewClientPipe(conn, conn)
	if err != nil {
		fatal(err)
	}
	// One-second entry/attr cache: without it every stat/readdir is an ssh RTT
	// (git/rg/go build crawl), while Mac-side edits still appear within a
	// second. Mutations made through this mount invalidate their own entries.
	cacheTTL := time.Second
	server, err := fs.Mount(mnt, &node{cl: cl}, &fs.Options{
		EntryTimeout: &cacheTTL,
		AttrTimeout:  &cacheTTL,
		MountOptions: fuse.MountOptions{Options: []string{"fsname=cbvfs"}, MaxWrite: 1 << 20, MaxBackground: 128},
	})
	if err != nil {
		fatal(err)
	}
	server.Wait()
	_ = cl.Close()
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "cbvfsagent:", err)
	os.Exit(1)
}

func join(a, b string) string {
	if a == "" {
		return b
	}
	return a + "/" + b
}

func toErrno(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	var se *sftp.StatusError
	if errors.As(err, &se) {
		switch se.Code {
		case 2:
			return syscall.ENOENT
		case 3:
			return syscall.EACCES
		case 11:
			return syscall.EEXIST
		}
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return syscall.ENOENT
	case errors.Is(err, os.ErrExist):
		return syscall.EEXIST
	case errors.Is(err, os.ErrPermission):
		return syscall.EACCES
	}
	return syscall.EIO
}

func fillAttr(a *fuse.Attr, fi os.FileInfo) {
	a.Size = uint64(fi.Size())
	a.Mode = uint32(fi.Mode())
	a.Mtime = uint64(fi.ModTime().Unix())
	a.Atime = a.Mtime
	a.Ctime = a.Mtime
	a.Nlink = 1
	if fi.IsDir() {
		a.Nlink = 2
	}
	a.Uid = uint32(os.Getuid())
	a.Gid = uint32(os.Getgid())
}

type node struct {
	fs.Inode
	cl   *sftp.Client
	path string
}

func (n *node) child(name string) *node { return &node{cl: n.cl, path: join(n.path, name)} }

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	c := n.child(name)
	fi, err := n.cl.Lstat(c.path)
	if err != nil {
		return nil, toErrno(err)
	}
	fillAttr(&out.Attr, fi)
	return n.NewInode(ctx, c, fs.StableAttr{Mode: uint32(fi.Mode())}), 0
}

func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	fi, err := n.cl.Lstat(n.path)
	if err != nil {
		return toErrno(err)
	}
	fillAttr(&out.Attr, fi)
	return 0
}

func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	ents, err := n.cl.ReadDir(n.path)
	if err != nil {
		return nil, toErrno(err)
	}
	out := make([]fuse.DirEntry, 0, len(ents))
	for _, e := range ents {
		out = append(out, fuse.DirEntry{Name: e.Name(), Mode: uint32(e.Mode()) & syscall.S_IFMT})
	}
	return fs.NewListDirStream(out), 0
}

func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	f, err := n.cl.OpenFile(n.path, int(flags))
	if err != nil {
		return nil, 0, toErrno(err)
	}
	return &handle{f: f}, 0, 0
}

func (n *node) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	c := n.child(name)
	f, err := n.cl.OpenFile(c.path, int(flags)|os.O_CREATE)
	if err != nil {
		return nil, nil, 0, toErrno(err)
	}
	_ = n.cl.Chmod(c.path, os.FileMode(mode))
	fi, err := n.cl.Lstat(c.path)
	if err != nil {
		f.Close()
		return nil, nil, 0, toErrno(err)
	}
	fillAttr(&out.Attr, fi)
	return n.NewInode(ctx, c, fs.StableAttr{Mode: uint32(fi.Mode())}), &handle{f: f}, 0, 0
}

func (n *node) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	c := n.child(name)
	if err := n.cl.Mkdir(c.path); err != nil {
		return nil, toErrno(err)
	}
	_ = n.cl.Chmod(c.path, os.FileMode(mode))
	fi, err := n.cl.Lstat(c.path)
	if err != nil {
		return nil, toErrno(err)
	}
	fillAttr(&out.Attr, fi)
	return n.NewInode(ctx, c, fs.StableAttr{Mode: uint32(fi.Mode())}), 0
}

func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	return toErrno(n.cl.Remove(join(n.path, name)))
}

func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	return toErrno(n.cl.RemoveDirectory(join(n.path, name)))
}

func (n *node) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	np, ok := newParent.(*node)
	if !ok {
		return syscall.EXDEV
	}
	return toErrno(n.cl.Rename(join(n.path, name), join(np.path, newName)))
}

func (n *node) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	c := n.child(name)
	if err := n.cl.Symlink(target, c.path); err != nil {
		return nil, toErrno(err)
	}
	fi, err := n.cl.Lstat(c.path)
	if err != nil {
		return nil, toErrno(err)
	}
	fillAttr(&out.Attr, fi)
	return n.NewInode(ctx, c, fs.StableAttr{Mode: uint32(fi.Mode())}), 0
}

func (n *node) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	t, err := n.cl.ReadLink(n.path)
	if err != nil {
		return nil, toErrno(err)
	}
	return []byte(t), 0
}

func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if sz, ok := in.GetSize(); ok {
		if err := n.cl.Truncate(n.path, int64(sz)); err != nil {
			return toErrno(err)
		}
	}
	if m, ok := in.GetMode(); ok {
		if err := n.cl.Chmod(n.path, os.FileMode(m)); err != nil {
			return toErrno(err)
		}
	}
	if at, ok := in.GetATime(); ok {
		mt, _ := in.GetMTime()
		if err := n.cl.Chtimes(n.path, at, mt); err != nil {
			return toErrno(err)
		}
	}
	fi, err := n.cl.Lstat(n.path)
	if err != nil {
		return toErrno(err)
	}
	fillAttr(&out.Attr, fi)
	return 0
}

func (n *node) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	st, err := n.cl.StatVFS(n.path)
	if err != nil {
		// ponytail: fake-but-sane defaults when the server lacks statvfs;
		// upgrade path = real statvfs over sftp if df accuracy ever matters.
		out.Blocks, out.Bfree, out.Bavail = 1<<20, 1<<19, 1<<19
		out.Files, out.Ffree = 1<<20, 1<<19
		out.Bsize, out.NameLen = 4096, 255
		return 0
	}
	out.Blocks, out.Bfree, out.Bavail = st.Blocks, st.Bfree, st.Bavail
	out.Files, out.Ffree = st.Files, st.Ffree
	out.Bsize, out.NameLen = uint32(st.Frsize), 255
	return 0
}

type handle struct{ f *sftp.File }

func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	n, err := h.f.ReadAt(dest, off)
	if err != nil && err != io.EOF {
		return nil, toErrno(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

func (h *handle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	n, err := h.f.WriteAt(data, off)
	if err != nil {
		return 0, toErrno(err)
	}
	return uint32(n), 0
}

func (h *handle) Flush(ctx context.Context) syscall.Errno               { return 0 } // sftp writes land immediately
func (h *handle) Fsync(ctx context.Context, flags uint32) syscall.Errno { return 0 }
func (h *handle) Release(ctx context.Context) syscall.Errno {
	_ = h.f.Close()
	return 0
}
