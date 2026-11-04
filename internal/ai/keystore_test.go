package ai

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeKey(t *testing.T, directory, contents string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(directory, KeyFileName)
	if err := os.WriteFile(path, []byte(contents), mode); err != nil {
		t.Fatalf("write key: %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod key: %v", err)
	}
	return path
}

func TestKeyStoreLoadsAPrivateFileAndLeavesItsMode(t *testing.T) {
	directory := t.TempDir()
	path := writeKey(t, directory, "  sk-test-123\n", KeyFileMode)

	store := KeyStoreIn(directory)
	if store.Path() != path {
		t.Errorf("path = %q, want %q", store.Path(), path)
	}
	if key := store.Load(); key != "sk-test-123" {
		t.Errorf("key = %q, want it trimmed", key)
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != KeyFileMode {
		t.Errorf("mode = %o after a read, want %o", mode, KeyFileMode)
	}
}

func TestKeyStoreAnswersEmptyForEverythingElse(t *testing.T) {
	if filepath.Base(NewKeyStore().Path()) != KeyFileName {
		t.Errorf("default file = %q", NewKeyStore().Path())
	}
	if key := KeyStoreIn(t.TempDir()).Load(); key != "" {
		t.Errorf("missing file loaded %q", key)
	}
	for name, contents := range map[string]string{"blank": "  \n\t\n", "binary": "\xff\xfe\x00sk"} {
		directory := t.TempDir()
		writeKey(t, directory, contents, 0o600)
		if key := KeyStoreIn(directory).Load(); key != "" {
			t.Errorf("%s file loaded %q", name, key)
		}
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	directory := t.TempDir()
	path := writeKey(t, directory, "sk-secret", 0o000)
	if key := KeyStoreIn(directory).Load(); key != "" {
		t.Errorf("unreadable file loaded %q", key)
	}
	_ = os.Chmod(path, 0o600)
}
