package paths

import (
	"path/filepath"
	"testing"
)

func TestRuntimeDirIsAbsolute(t *testing.T) {
	if dir := RuntimeDir(); !filepath.IsAbs(dir) {
		t.Fatalf("RuntimeDir() = %q, want an absolute path", dir)
	}
}

// TestDaemonSocketIsNotTheLegacyOne keeps the two apps' daemons apart: this
// app must never adopt the old one by dialing its socket.
func TestDaemonSocketIsNotTheLegacyOne(t *testing.T) {
	sock, legacy := DaemonSocket(), LegacyDaemonSocket()
	if sock == legacy {
		t.Fatalf("daemon socket %q is the old app's", sock)
	}
	if filepath.Base(legacy) != "daemon.sock" {
		t.Fatalf("legacy socket = %q", legacy)
	}
}
