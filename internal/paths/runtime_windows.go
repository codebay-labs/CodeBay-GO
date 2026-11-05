//go:build windows

package paths

import (
	"os"
	"path/filepath"
)

// RuntimeDir lives under LocalAppData: the socket and the lock must outlive a
// logoff but never roam to another machine.
func RuntimeDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base, _ = os.UserCacheDir()
	}
	return filepath.Join(base, "CodeBayGo", "run")
}
