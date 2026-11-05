//go:build darwin

package paths

import (
	"os"
	"path/filepath"
)

// RuntimeDir holds only the socket and the lock, both recreated on start, so
// Caches is the right home and stays short enough for a unix socket path. The
// name is this app's own: the old app's daemon must stay a separate service.
func RuntimeDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Caches", "com.codebay.go")
}
