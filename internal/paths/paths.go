package paths

import (
	"os"
	"path/filepath"
)

// DaemonSocket is the socket every client of this app's codebayd dials.
func DaemonSocket() string { return filepath.Join(RuntimeDir(), "daemon.sock") }

// LegacyDaemonSocket is where the old macOS app's daemon listens. It is only
// ever stat'ed, never dialed: the two apps keep separate daemons.
func LegacyDaemonSocket() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Caches", "com.codebay.daemon", "daemon.sock")
}
