package codebay

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sync"
)

// buildStamp hashes this process's own binary once: an upgrade replaces the file
// under the running process, so later reads could see the new bytes or a deleted
// inode. An empty stamp reads as "older than any bundle" and retires the daemon.
var buildStamp = sync.OnceValue(func() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
})

// BuildStamp returns the sha256 hash of the current executable.
func BuildStamp() string { return buildStamp() }
