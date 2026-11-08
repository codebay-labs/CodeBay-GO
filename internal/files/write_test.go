package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestWriteReplacesTheFile keeps the reader's autosave honest: the text lands,
// the file keeps its mode, and no temporary file is left behind.
func TestWriteReplacesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.md")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := New()
	if err := service.Write(context.Background(), dir, "note.md", "new text\n"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new text\n" {
		t.Fatalf("text = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want the file's own 0600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("left %d entries behind: %v", len(entries), entries)
	}
}

// TestWriteStaysInsideTheTree is the guard that matters: an editor must not be
// a way to write anywhere on the disk.
func TestWriteStaysInsideTheTree(t *testing.T) {
	dir := t.TempDir()
	service := New()
	for _, path := range []string{"../escape.txt", "/etc/passwd", "."} {
		if err := service.Write(context.Background(), dir, path, "x"); err == nil {
			t.Errorf("Write(%q) was allowed outside the tree", path)
		}
	}
}

// TestWriteCreatesAMissingFile covers the reader saving a path that is not
// there yet, as a note made in the browser would be.
func TestWriteCreatesAMissingFile(t *testing.T) {
	dir := t.TempDir()
	service := New()
	if err := service.Write(context.Background(), dir, "fresh.md", "hi"); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "fresh.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hi" {
		t.Fatalf("text = %q", got)
	}
}

// TestWriteRefusesADirectory keeps a stray save from failing in a way the
// reader cannot explain.
func TestWriteRefusesADirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := New().Write(context.Background(), dir, "sub", "x")
	if !errors.Is(err, ErrNotAFile) {
		t.Fatalf("err = %v, want ErrNotAFile", err)
	}
}
