//go:build unix

package sessionlock

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// holdLease takes the session lease the way DSH does, so a probe can be tested
// without a second process: on macOS and Linux a second open of the same file
// conflicts with the first descriptor even inside one process.
func holdLease(t *testing.T, dir string) *os.File {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(filepath.Join(dir, LeaseName), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		t.Fatalf("flock: %v", err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func TestLockedWithoutALeaseFile(t *testing.T) {
	dir := t.TempDir()
	held, err := Locked(dir)
	if err != nil {
		t.Fatalf("Locked(%q): %v", dir, err)
	}
	if held {
		t.Fatal("a session that never materialized reports no writer")
	}
	if held, err := Locked(""); err != nil || held {
		t.Fatalf("Locked(\"\") = %v, %v; want false, nil", held, err)
	}
}

func TestLockedWhenAnotherWriterHoldsIt(t *testing.T) {
	dir := t.TempDir()
	holdLease(t, dir)
	held, err := Locked(dir)
	if err != nil {
		t.Fatalf("Locked: %v", err)
	}
	if !held {
		t.Fatal("a held lease must report a writer")
	}
}

func TestLockedLeavesAFreeLeaseFree(t *testing.T) {
	dir := t.TempDir()
	lease := holdLease(t, dir)
	release := func() { lease.Close() }
	release()
	held, err := Locked(dir)
	if err != nil || held {
		t.Fatalf("Locked = %v, %v; want false, nil", held, err)
	}
	// The probe must give the lease back: taking it again has to succeed.
	again, err := os.OpenFile(filepath.Join(dir, LeaseName), os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err := syscall.Flock(int(again.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("probe kept the lease: %v", err)
	}
	_ = syscall.Flock(int(again.Fd()), syscall.LOCK_UN)
}

func TestDirForTranscript(t *testing.T) {
	if got := DirForTranscript("/a/b/session.v4.jsonl.zstd"); got != "/a/b" {
		t.Fatalf("DirForTranscript = %q", got)
	}
	if got := DirForTranscript(""); got != "" {
		t.Fatalf("DirForTranscript(\"\") = %q", got)
	}
}
