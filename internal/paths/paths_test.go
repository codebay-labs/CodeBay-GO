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
