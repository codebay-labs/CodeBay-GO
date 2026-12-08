# CBVFS 挂载式共享目录 实现计划

目标: 用「Mac sftp server + ssh -R unix socket + 远端 go-fuse agent」替换 mutagen 双向同步。零首传、零副本、零冲突、按需读。设计见 docs/superpowers/specs/2026-12-08-cbvfs-mount-design.md（用户 m00837 批准，mutagen 直接删）。
架构: app 内 cbvfsserver(jail 到 Mac 共享目录) → ssh -N -R /tmp/cbvfs-<id>.sock:127.0.0.1:<port> → 远端 ~/.codebay/cbvfsagent <sock> <项目服务器路径> 挂 FUSE。agent 随卸载退出；app 退出/删项目/改目录时 fusermount3 -u + kill forward + server.Close。
技术栈: github.com/pkg/sftp v1.13.6（Handlers 接口）、github.com/hanwen/go-fuse/v2 v2.7.2（fs.Inode rawBridge）。均已 go get（GOTOOLCHAIN=auto）。CGO_ENABLED=0 交叉 linux agent。
性能天花板: 每 VFS op 一 RTT；rg/git 全仓遍历慢 → ponytail 注释记升级路径（远端跑 rg/git，或 readdirplus/attr 缓存）。

## 任务 1: cbvfsserver（jail + sftp Handlers）+ 单测

新文件 internal/cbvfsserver/server.go（含 jail）:

```go file=internal/cbvfsserver/server.go
// Package cbvfsserver serves one Mac directory over sftp on a loopback listener.
// The remote cbvfs agent reaches it through an ssh -R unix socket; the jail in
// resolve() is the trust boundary: nothing outside root is reachable.
package cbvfsserver

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

var errEscape = errors.New("cbvfs: path escapes share root")

type Server struct {
	root string
	ln   net.Listener
}

// New starts serving root (must exist, be a dir) on 127.0.0.1:<random>.
func New(root string) (*Server, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("cbvfs: %s is not a directory", root)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{root: real, ln: ln}
	go s.accept()
	return s, nil
}

func (s *Server) Addr() string { return s.ln.Addr().String() }
func (s *Server) Close() error { return s.ln.Close() }

func (s *Server) accept() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			srv := sftp.NewRequestServer(c, sftp.Handlers{FileGet: s, FilePut: s, FileCmd: s, FileList: s})
			_ = srv.Serve()
			_ = c.Close()
		}()
	}
}

// resolve maps a client path to a host path inside root. Missing leaves are
// allowed (create); symlinks are resolved and re-checked so a link inside the
// share cannot point outside it.
func (s *Server) resolve(p string) (string, error) {
	full := filepath.Join(s.root, filepath.Clean("/"+filepath.FromSlash(p)))
	real, err := evalDeepest(full)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(s.root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errEscape
	}
	return real, nil
}

// evalDeepest resolves symlinks on the deepest existing ancestor and re-appends
// the missing tail (missing components cannot be symlinks, so cannot escape).
func evalDeepest(full string) (string, error) {
	tail := ""
	for {
		r, err := filepath.EvalSymlinks(full)
		if err == nil {
			return filepath.Join(r, tail), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(full)
		if parent == full {
			return "", err
		}
		tail = filepath.Join(filepath.Base(full), tail)
		full = parent
	}
}

func (s *Server) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	p, err := s.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

func (s *Server) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	p, err := s.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	pf := r.Pflags()
	f := os.O_CREATE
	switch {
	case pf.Read && pf.Write:
		f |= os.O_RDWR
	case pf.Write || pf.Append:
		f |= os.O_WRONLY
	default:
		f |= os.O_RDONLY
	}
	if pf.Append {
		f |= os.O_APPEND
	} else if pf.Trunc {
		f |= os.O_TRUNC
	}
	if pf.Excl {
		f |= os.O_EXCL
	}
	return os.OpenFile(p, f, 0644)
}

func (s *Server) Filecmd(r *sftp.Request) error {
	p, err := s.resolve(r.Filepath)
	if err != nil {
		return err
	}
	switch r.Method {
	case "Setstat":
		a, af := r.Attributes(), r.AttrFlags()
		if af.Permissions {
			if err := os.Chmod(p, a.FileMode()); err != nil {
				return err
			}
		}
		if af.Size {
			if err := os.Truncate(p, int64(a.Size)); err != nil {
				return err
			}
		}
		if af.Acmodtime {
			return os.Chtimes(p, time.Unix(int64(a.Atime), 0), time.Unix(int64(a.Mtime), 0))
		}
		return nil
	case "Rename", "Link", "Symlink":
		t, err := s.resolve(r.Target)
		if err != nil {
			return err
		}
		switch r.Method {
		case "Rename":
			return os.Rename(p, t)
		case "Link":
			return os.Link(p, t)
		default:
			return os.Symlink(p, t)
		}
	case "Remove", "Rmdir":
		return os.Remove(p) // fails on non-empty dir, which is what Rmdir wants
	case "Mkdir":
		mode := os.FileMode(0755)
		if r.AttrFlags().Permissions {
			mode = r.Attributes().FileMode()
		}
		return os.Mkdir(p, mode)
	}
	return sftp.ErrSshFxOpUnsupported
}

func (s *Server) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	p, err := s.resolve(r.Filepath)
	if err != nil {
		return nil, err
	}
	switch r.Method {
	case "List":
		ents, err := os.ReadDir(p)
		if err != nil {
			return nil, err
		}
		infos := make([]os.FileInfo, 0, len(ents))
		for _, e := range ents {
			if i, err := e.Info(); err == nil {
				infos = append(infos, i)
			}
		}
		sort.Slice(infos, func(i, j int) bool { return infos[i].Name() < infos[j].Name() })
		return listerAt(infos), nil
	case "Stat":
		i, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		return listerAt([]os.FileInfo{i}), nil
	case "Readlink":
		t, err := os.Readlink(p)
		if err != nil {
			return nil, err
		}
		return listerAt([]os.FileInfo{linkInfo(t)}), nil
	}
	return nil, sftp.ErrSshFxOpUnsupported
}

type listerAt []os.FileInfo

func (l listerAt) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[off:])
	if n < len(dst) {
		return n, io.EOF
	}
	return n, nil
}

// linkInfo carries a symlink target as Name(), which is what sftp Readlink sends.
type linkInfo string

func (l linkInfo) Name() string      { return string(l) }
func (l linkInfo) Size() int64       { return int64(len(l)) }
func (l linkInfo) Mode() os.FileMode { return os.ModeSymlink | 0777 }
func (l linkInfo) ModTime() time.Time { return time.Time{} }
func (l linkInfo) IsDir() bool       { return false }
func (l linkInfo) Sys() any          { return nil }
```

新文件 internal/cbvfsserver/server_test.go: jail 表驱动（a.txt、/a.txt、sub/missing 通过；../x、a/../../x、指向根外的 symlink 拒绝）+ net.Pipe 上 sftp.NewClient 全操作回环（write/read/mkdir/list/stat/rename/truncate/chmod/remove/escape 报错）。

```go file=internal/cbvfsserver/server_test.go
package cbvfsserver

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"
)

func TestResolveJail(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root) // macOS TempDir lives under /var -> /private/var
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{root: real}
	// ".." is clamped at the share root by Clean("/"+p), so these stay inside.
	for _, p := range []string{"a.txt", "/a.txt", "sub/missing", "sub/../b.txt", "../x", "a/../../x"} {
		if _, err := s.resolve(p); err != nil {
			t.Fatalf("resolve(%q) = %v, want ok", p, err)
		}
	}
	for _, p := range []string{"escape/f", "escape"} {
		if _, err := s.resolve(p); err == nil {
			t.Fatalf("resolve(%q) escaped jail", p)
		}
	}
}

func TestSftpRoundTrip(t *testing.T) {
	root := t.TempDir()
	s, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c1, c2 := net.Pipe()
	go func() {
		srv := sftp.NewRequestServer(c1, sftp.Handlers{FileGet: s, FilePut: s, FileCmd: s, FileList: s})
		_ = srv.Serve()
	}()
	cl, err := sftp.NewClientPipe(c2, c2)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	f, err := cl.Create("/hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("hello cbvfs")); err != nil {
		t.Fatal(err)
	}
	f.Close()
	b, err := os.ReadFile(filepath.Join(root, "hello.txt"))
	if err != nil || string(b) != "hello cbvfs" {
		t.Fatalf("host file = %q, %v", b, err)
	}
	r, err := cl.Open("/hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil || string(got) != "hello cbvfs" {
		t.Fatalf("read back = %q, %v", got, err)
	}
	if err := cl.Mkdir("/d"); err != nil {
		t.Fatal(err)
	}
	ents, err := cl.ReadDir("/")
	if err != nil || len(ents) != 2 {
		t.Fatalf("list = %v, %v", ents, err)
	}
	if err := cl.Rename("/hello.txt", "/d/h.txt"); err != nil {
		t.Fatal(err)
	}
	if err := cl.Truncate("/d/h.txt", 5); err != nil {
		t.Fatal(err)
	}
	if st, err := cl.Stat("/d/h.txt"); err != nil || st.Size() != 5 {
		t.Fatalf("stat = %v, %v", st, err)
	}
	if err := cl.Remove("/d/h.txt"); err != nil {
		t.Fatal(err)
	}
	if err := cl.RemoveDirectory("/d"); err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Open("/../escape"); err == nil {
		t.Fatal("jail escape over sftp succeeded")
	}
}
```

验证: go test ./internal/cbvfsserver/ && make build。commit。

## 任务 2: cmd/cbvfsagent + Makefile 交叉编译

```go file=cmd/cbvfsagent/main.go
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
	// Zero timeouts: every lookup revalidates over the wire, so Mac-side edits
	// are visible immediately (the whole point of the mount mode).
	zero := time.Duration(0)
	server, err := fs.Mount(mnt, &node{cl: cl}, &fs.Options{
		EntryTimeout: &zero,
		AttrTimeout:  &zero,
		MountOptions: fuse.MountOptions{Options: []string{"fsname=cbvfs"}, MaxWrite: 1 << 20},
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

func (h *handle) Flush(ctx context.Context) syscall.Errno  { return 0 } // sftp writes land immediately
func (h *handle) Fsync(ctx context.Context, flags uint32) syscall.Errno { return 0 }
func (h *handle) Release(ctx context.Context) syscall.Errno {
	_ = h.f.Close()
	return 0
}
```

Makefile: build 依赖加 resources/cbvfsagent-linux-amd64 resources/cbvfsagent-linux-arm64；新增两规则（GOOS=linux CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $@ ./cmd/cbvfsagent）；删除 resources/mutagen 依赖与 mutagen 目标、MUTAGEN_VERSION。.gitignore 加 resources/cbvfsagent-linux-*。mygo 自动把 resources/ 整目录打进 Contents/Resources（已验证 mutagen 如此）。
验证: make build；ls build/darwin-arm64/CodeBay Go.app/Contents/Resources/ 含 cbvfsagent-linux-*。commit。

## 任务 3: app/vfs.go 生命周期 + 钩子替换

新文件 internal/app/vfs.go: vfsMount{srv,fwd,host,mnt,sock}；App 字段 vfs map[string]*vfsMount + mutex（沿用 app 现有锁风格）；
- mountProjectVFS(ctx,p): guard SharedDirEnabled&&LocalMirror!=""&&Remote!=""；先 unmount 同 id；ensureSSHMaster；cbvfsserver.New(p.LocalMirror)；installVFSAgent（uname -m 选 arch，sha256 比对 remoteFileSHA，scp+chmod，套路同 installRemoteDaemon remote.go:655）；sshOutput 清残留（fusermount3 -u mnt; rm -f sock）；exec ssh append(sshForwardArgsBase(host), "-N", "-R", sock+":127.0.0.1:"+port) + sshAskpassEnv + Start；轮询 sshOutput "test -S sock" 至就绪；sshOutput "nohup bin sock mnt >log 2>&1 &"；存 map。失败逐层回滚（kill fwd、srv.Close）。
- unmountProjectVFS(id): sshOutput fusermount3 -u + rm sock（best-effort）、fwd.Process.Kill、srv.Close、delete。
- 钩子: remote.go:238 与 workspace.go:118 的 go createProjectSync → go a.mountProjectVFS(...)；remote.go:462 退出 flush 循环 → 遍历 unmount；projects_ui.go:76/:275 terminate → unmount；:91 create → mount；remote_launch.go:21 flush 行删除（挂载常活，无需 flush）。
- 删除 internal/app/mutagen.go 与 mutagen_test.go；mirrorRoot/defaultLocalMirror 移入 vfs.go（对话框仍用）。
验证: make test && make build。commit。

## 任务 4: UI 与配置收敛

- settings schema.go:91-97 删 mirrorRoot/syncIgnore（保留 sharedDirEnabled）；settings_pages.go:514-520 删两输入、开关副标题改「总开关：把 Mac 目录挂载到服务器项目路径，按需读写、不复制」；store_test.go:439-443 断言同步删。
- projects_ui.go 共享目录对话框: 删服务器路径输入（挂载点=项目服务器路径，只读展示）、删 syncIgnore 输入；Mac 目录输入保留+空目录提示保留（挂载模式下空目录=远端看到空，语义不变）；:129 灰字改「仅远程打开：不挂载 Mac 目录」；:196 警告保留。
- projects store.go:35 SyncSession 字段与 :136 SetSync 删除（调用方仅 mutagen.go）；store_test 相应断言删。
验证: make test && make build。commit。

## 任务 5: 真机 e2e + 收尾

vm121: app 重连远程项目 → 远端 mount 行出现；ls 挂载点=Mac 目录内容；远端 echo>文件 → Mac 秒见；Mac 改文件 → 远端 cat 秒见；远端 rm → Mac 消失；fusermount3 -u 后 agent 进程退出；app 退出后 mount 消失、ssh echo 延迟正常（无 bulk）。
make test && make build 全绿；研究文档 §8 补挂载模式落地状态。commit。

### 可复跑 e2e（internal/cbvfsserver/server_test.go TestManualE2E，CBVFS_E2E=1 才跑）

测试侧：建 tempdir+hello.txt → New server → 写 /tmp/cbvfs-e2e.addr（监听地址）与 /tmp/cbvfs-e2e.root → 轮询 /tmp/cbvfs-e2e.done（240×500ms）→ Close。驱动侧（bash，vm121 为例）：

```bash
export GOTOOLCHAIN=auto
rm -f /tmp/cbvfs-e2e.addr /tmp/cbvfs-e2e.root /tmp/cbvfs-e2e.done
CBVFS_E2E=1 go test ./internal/cbvfsserver -run TestManualE2E -timeout 180s & TPID=$!
for i in $(seq 1 40); do [ -f /tmp/cbvfs-e2e.addr ] && break; sleep 0.5; done
ADDR=$(cat /tmp/cbvfs-e2e.addr); ROOT=$(cat /tmp/cbvfs-e2e.root)
scp -q resources/cbvfsagent-linux-amd64 vm121:/tmp/cbvfsagent-e2e
ssh vm121 "chmod +x /tmp/cbvfsagent-e2e; fusermount3 -u /tmp/cbvfs-e2e-mnt 2>/dev/null; rm -f /tmp/cbvfs-e2e.sock; mkdir -p /tmp/cbvfs-e2e-mnt"
ssh -f -N -R /tmp/cbvfs-e2e.sock:127.0.0.1:${ADDR##*:} vm121
ssh vm121 "nohup /tmp/cbvfsagent-e2e /tmp/cbvfs-e2e.sock /tmp/cbvfs-e2e-mnt >/tmp/cbvfs-e2e.log 2>&1 & sleep 1; grep cbvfs /proc/mounts"
ssh vm121 "cat /tmp/cbvfs-e2e-mnt/hello.txt"                 # 远端读 Mac
ssh vm121 "echo remote-write > /tmp/cbvfs-e2e-mnt/from-remote.txt"; cat "$ROOT/from-remote.txt"   # 远端写 Mac 见
echo mac-edit >> "$ROOT/hello.txt"; ssh vm121 "tail -1 /tmp/cbvfs-e2e-mnt/hello.txt"             # Mac 改远端见
ssh vm121 "rm /tmp/cbvfs-e2e-mnt/from-remote.txt"; ls "$ROOT"                                    # 远端删 Mac 消失
ssh vm121 "fusermount3 -u /tmp/cbvfs-e2e-mnt; sleep 1; pgrep -x cbvfsagent-e2e || echo AGENT_EXITED"
touch /tmp/cbvfs-e2e.done; wait $TPID
for p in $(pgrep -f '^ssh -f -N -R /tmp/cbvfs-e2e.sock'); do kill $p; done   # 锚定 ^ssh，防 pkill -f 杀到自身 shell
```

2026-12-08 真机结果：挂载行 `cbvfs … fuse.rawBridge rw,nosuid,nodev,relatime,user_id=1016,…,max_read=1048576`；读/写/改/删四向全通；卸载后 AGENT_EXITED；test exit 0。
