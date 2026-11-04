//go:build windows

package paths

import (
	"path/filepath"
	"testing"
)

func TestRuntimeDirUsesLocalAppData(t *testing.T) {
	base := "C:\\Users\\test\\AppData\\Local"
	t.Setenv("LOCALAPPDATA", base)
	if got, want := RuntimeDir(), filepath.Join(base, "CodeBay", "run"); got != want {
		t.Fatalf("RuntimeDir() = %q, want %q", got, want)
	}
}
