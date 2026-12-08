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
