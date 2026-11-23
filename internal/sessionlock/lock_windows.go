//go:build windows

package sessionlock

import "os"

// locked cannot see DSH's lease on Windows: there DSH holds a named kernel
// semaphore derived from the lock path rather than a lock on a file, and that
// object is invisible from the filesystem. A probe therefore reports "not
// locked" and the rail shows no hint; the write still fails with DSH's own
// "session is already owned" message.
func locked(_ *os.File) (bool, error) {
	return false, nil
}
