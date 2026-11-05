//go:build windows

package paths

import (
	"os"
	"path/filepath"
)

// DataDir uses LocalAppData; settings that should follow the user across
// machines would need Roaming, but the index and tabs are machine-local. The
// name is this app's own, so a second app's files stay untouched.
func DataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base, _ = os.UserConfigDir()
	}
	return filepath.Join(base, "CodeBayGo")
}
