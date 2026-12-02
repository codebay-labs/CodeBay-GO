package app

import (
	"os"
	"testing"
)

// TestDaemonCommandIsThisExecutable: the daemon is the same program started
// with --daemon, so an installed app ships one binary and needs nothing beside
// it or on PATH.
func TestDaemonCommandIsThisExecutable(t *testing.T) {
	path, args := daemonCommand("")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if path != self {
		t.Fatalf("daemon = %q, want this executable %q", path, self)
	}
	if len(args) != 1 || args[0] != "--daemon" {
		t.Fatalf("args = %v, want [--daemon]", args)
	}
	_, args = daemonCommand("/tmp/build.sock")
	if len(args) != 3 || args[0] != "--daemon" || args[1] != "--socket" || args[2] != "/tmp/build.sock" {
		t.Fatalf("args = %v, want [--daemon --socket /tmp/build.sock]", args)
	}
}
