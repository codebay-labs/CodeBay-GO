package ai

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveWritesAndClearsTheKey(t *testing.T) {
	dir := t.TempDir()
	store := KeyStoreIn(dir)
	if err := store.Save("  sk-test  "); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got := store.Load(); got != "sk-test" {
		t.Fatalf("load = %q", got)
	}
	info, err := os.Stat(filepath.Join(dir, KeyFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != KeyFileMode {
		t.Fatalf("mode = %v, want %v", info.Mode().Perm(), KeyFileMode)
	}
	if err := store.Save(""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got := store.Load(); got != "" {
		t.Fatalf("key still there: %q", got)
	}
}
