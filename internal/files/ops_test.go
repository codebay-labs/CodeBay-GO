package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStatMissingIsNotFound(t *testing.T) {
	root := project(t, false)
	s := New()
	if _, err := s.Stat(context.Background(), root, "nope.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stat missing = %v, want ErrNotFound", err)
	}
	info, err := s.Stat(context.Background(), root, "README.md")
	if err != nil || info.Dir || info.Size == 0 || info.ModTime == 0 {
		t.Fatalf("stat = %+v err=%v", info, err)
	}
}

func TestRemoveJailsPaths(t *testing.T) {
	root := project(t, false)
	s := New()
	if err := s.Remove(context.Background(), root, "../outside"); !errors.Is(err, ErrOutsideRoot) {
		t.Fatalf("escape remove = %v, want ErrOutsideRoot", err)
	}
	if err := s.Remove(context.Background(), root, "src"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "src")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("src survived: %v", err)
	}
}

func TestRenameRefusesOverwrite(t *testing.T) {
	root := project(t, false)
	s := New()
	if err := s.Rename(context.Background(), root, "README.md", "src/main.go"); !errors.Is(err, ErrExists) {
		t.Fatalf("overwrite rename = %v, want ErrExists", err)
	}
	if err := s.Rename(context.Background(), root, "README.md", "src/README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "README.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old name survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "README.md")); err != nil {
		t.Fatalf("new name missing: %v", err)
	}
}

func TestMkdirNested(t *testing.T) {
	root := project(t, false)
	s := New()
	if err := s.Mkdir(context.Background(), root, "a/b/c"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "a", "b", "c"))
	if err != nil || !info.IsDir() {
		t.Fatalf("nested folder = %v err=%v", info, err)
	}
}

func TestCopyFileKeepsMode(t *testing.T) {
	root := project(t, false)
	src := filepath.Join(root, "README.md")
	if err := os.Chmod(src, 0o755); err != nil {
		t.Fatal(err)
	}
	s := New()
	if err := s.Copy(context.Background(), root, "README.md", "copy.md"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "copy.md"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("copy mode = %v err=%v", info, err)
	}
	if err := s.Copy(context.Background(), root, "README.md", "copy.md"); !errors.Is(err, ErrExists) {
		t.Fatalf("taken copy = %v, want ErrExists", err)
	}
}

func TestCopyDirRecursive(t *testing.T) {
	root := project(t, false)
	s := New()
	if err := s.Copy(context.Background(), root, "src", "src2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "src2", "main.go")); err != nil {
		t.Fatalf("recursive copy missing file: %v", err)
	}
}

func TestReadCarriesModTime(t *testing.T) {
	root := project(t, false)
	want := time.Now().Add(-2 * time.Hour).Truncate(time.Millisecond)
	if err := os.Chtimes(filepath.Join(root, "README.md"), want, want); err != nil {
		t.Fatal(err)
	}
	text, err := New().Read(context.Background(), root, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if text.ModTime != want.UnixMilli() {
		t.Fatalf("modTime = %d, want %d", text.ModTime, want.UnixMilli())
	}
}
