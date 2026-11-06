//go:build darwin

package paths

import (
	"os"
	"path/filepath"
)

// DataDir is this app's own: the old app's files are neither read nor written,
// so the two programs can run at the same time.
func DataDir() string {
	if dir := os.Getenv("CODEBAY_DATA_DIR"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Application Support", "CodeBay Go")
}
