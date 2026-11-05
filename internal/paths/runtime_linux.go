//go:build linux

package paths

import (
	"fmt"
	"os"
	"path/filepath"
)

// RuntimeDir follows XDG_RUNTIME_DIR; without one, a per-user directory under
// /tmp keeps the 0700 guarantee that /tmp itself cannot give.
func RuntimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "codebay-go")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("codebay-go-%d", os.Getuid()))
}
