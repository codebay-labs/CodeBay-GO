//go:build linux

package paths

import (
	"os"
	"path/filepath"
)

// DataDir follows XDG_DATA_HOME, falling back to the documented default. The
// name is this app's own, so the old app's files stay untouched.
func DataDir() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "codebay-go")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "codebay-go")
}
