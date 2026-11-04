//go:build windows

package lock

import (
	"os"
	"path/filepath"
	"testing"
)

// A second open handle is what a second daemon looks like, so LockFileEx has
// to refuse it too.
func TestSecondFileHandleIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "raw.lock")
	f1, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()
	f2, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()

	if err := lockFile(f1); err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if err := lockFile(f2); err == nil {
		t.Fatal("second file handle acquired the lock")
	}
	if err := unlockFile(f1); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if err := lockFile(f2); err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
}
