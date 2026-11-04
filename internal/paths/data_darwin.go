//go:build darwin

package paths

import (
	"os"
	"path/filepath"
)

// DataDir mirrors the existing macOS app directory so the Go writer and the
// Swift reader open the same files without a migration.
func DataDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "CodeBay")
}
