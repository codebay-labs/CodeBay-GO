//go:build windows

package paths

import (
	"os"
	"path/filepath"
)

// DataDir uses LocalAppData; settings that should follow the user across
// machines would need Roaming, but the index and tabs are machine-local.
func DataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base, _ = os.UserConfigDir()
	}
	return filepath.Join(base, "CodeBay")
}
