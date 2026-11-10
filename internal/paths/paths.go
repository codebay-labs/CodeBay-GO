package paths

import "path/filepath"

// DaemonSocket is the socket every client of this app's daemon dials.
func DaemonSocket() string { return filepath.Join(RuntimeDir(), "daemon.sock") }
