package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// writeDaemon drops a file called codebayd at dir with mode and returns dir.
func writeDaemon(t *testing.T, dir string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "codebayd"), []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestDaemonBinaryInPinsTheSearchOrder: the bundled resource wins, then the
// executable's directory, then the macOS Contents/Resources beside a MacOS dir.
func TestDaemonBinaryInPinsTheSearchOrder(t *testing.T) {
	root := t.TempDir()
	resources := writeDaemon(t, filepath.Join(root, "bundle", "Contents", "Resources"), 0o755)
	executable := filepath.Join(root, "bundle", "Contents", "MacOS", "CodeBay")
	if err := os.MkdirAll(filepath.Dir(executable), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDaemon(t, filepath.Dir(executable), 0o755)

	if got := daemonBinaryIn(resources, executable); got != filepath.Join(resources, "codebayd") {
		t.Fatalf("with a bundled daemon = %q, want the resource", got)
	}

	// Without one, the copy beside the executable is next.
	os.Remove(filepath.Join(resources, "codebayd"))
	if got := daemonBinaryIn(resources, executable); got != filepath.Join(filepath.Dir(executable), "codebayd") {
		t.Fatalf("beside the executable = %q", got)
	}

	// Then the macOS resource directory reached from MacOS, which step one
	// removed: put it back.
	os.Remove(filepath.Join(filepath.Dir(executable), "codebayd"))
	writeDaemon(t, resources, 0o755)
	if got := daemonBinaryIn("", executable); got != filepath.Join(resources, "codebayd") {
		t.Fatalf("contents resources = %q, want %q", got, filepath.Join(resources, "codebayd"))
	}
}

// TestDaemonBinaryInRejectsNonExecutables: a data file called codebayd must not
// be launched as one.
func TestDaemonBinaryInRejectsNonExecutables(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no executable bit")
	}
	resources := writeDaemon(t, filepath.Join(t.TempDir(), "Resources"), 0o644)
	if got := daemonBinaryIn(resources, ""); got != "" {
		t.Fatalf("daemon = %q, want none", got)
	}
}
