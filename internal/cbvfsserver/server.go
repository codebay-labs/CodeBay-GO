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
	// A symlink's target is literal text, not a path to resolve: preserving
	// relative targets keeps the link valid on the server (and lets the jail
	// check happen when the link is actually traversed). Only the link's own
	// pathname must stay inside the share root.
	if r.Method == "Symlink" {
		link, err := s.resolve(r.Target)
		if err != nil {
			return err
		}
		return os.Symlink(r.Filepath, link)
	}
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
	case "Rename", "Link":
		t, err := s.resolve(r.Target)
		if err != nil {
			return err
		}
		switch r.Method {
		case "Rename":
			return os.Rename(p, t)
		case "Link":
			return os.Link(p, t)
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

func (l linkInfo) Name() string       { return string(l) }
func (l linkInfo) Size() int64        { return int64(len(l)) }
func (l linkInfo) Mode() os.FileMode  { return os.ModeSymlink | 0777 }
func (l linkInfo) ModTime() time.Time { return time.Time{} }
func (l linkInfo) IsDir() bool        { return false }
func (l linkInfo) Sys() any           { return nil }
