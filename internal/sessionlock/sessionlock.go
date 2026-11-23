// Package sessionlock answers whether a DSH session is being written by another
// process.
//
// DSH serialises writes to one conversation with a kernel lock on the session's
// session.lock file, held for the whole life of the write handle: POSIX takes a
// non-blocking flock(2) on macOS and Linux, Windows holds a named kernel
// semaphore instead. Trying the same lock without blocking tells us whether a
// writer exists, which is what the rail shows before a click. Only a DSH
// session has such a lease; other agents keep no equivalent lock.
package sessionlock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// LeaseName is the lock file DSH keeps beside a session's transcript.
const LeaseName = "session.lock"

// Locked reports whether a process holds the write lease of the session whose
// artifacts live in dir. It never creates the lease file: a session that never
// materialized has no file, and therefore no writer either.
func Locked(dir string) (bool, error) {
	if dir == "" {
		return false, nil
	}
	file, err := os.Open(filepath.Join(dir, LeaseName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	defer file.Close()
	return locked(file)
}

// DirForTranscript is the artifact directory a transcript file lives in, which
// is where its lease file sits.
func DirForTranscript(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Dir(path)
}
