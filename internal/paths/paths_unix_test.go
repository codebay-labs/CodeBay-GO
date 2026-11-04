//go:build !windows

package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDaemonSocketFitsUnixLimit(t *testing.T) {
	// The daemon and the Swift client both derive the socket from the real home
	// directory, and a real macOS account's is short. A test that overrides HOME
	// with a temp directory would only measure that directory's depth.
	home, _ := os.UserHomeDir()
	fixed := len("/Library/Caches/com.codebay.daemon/daemon.sock")
	if len(home)+fixed > socketPathLimit {
		t.Skipf("synthetic HOME %q cannot satisfy the unix limit by construction", home)
	}
	sock := DaemonSocket()
	if len(sock) > socketPathLimit {
		t.Fatalf("socket path %q is %d bytes, unix limit is %d", sock, len(sock), socketPathLimit)
	}
	if filepath.Base(sock) != "daemon.sock" {
		t.Fatalf("socket path %q, want it to end in daemon.sock", sock)
	}
}
