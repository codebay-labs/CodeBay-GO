//go:build linux

package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeDirFollowsXDG(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/501")
	if got, want := RuntimeDir(), filepath.Join("/run/user/501", "codebay-go"); got != want {
		t.Fatalf("RuntimeDir() = %q, want %q", got, want)
	}
}

func TestRuntimeDirFallsBackToTmpPerUser(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	want := filepath.Join(os.TempDir(), fmt.Sprintf("codebay-go-%d", os.Getuid()))
	if got := RuntimeDir(); got != want {
		t.Fatalf("RuntimeDir() = %q, want %q", got, want)
	}
}
