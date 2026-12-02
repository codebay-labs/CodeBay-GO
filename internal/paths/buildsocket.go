package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// BuildDaemonSocket is a daemon socket named for this executable build. An
// upgraded app must not adopt the previous build's daemon: that process speaks
// the old method set, and the app has no way to make it learn new ones. The
// default socket stays for older builds to find their own daemon; a daemon for
// this build lives beside it under a name that changes when the binary does.
func BuildDaemonSocket() string {
	exe, err := os.Executable()
	if err != nil {
		return DaemonSocket()
	}
	info, err := os.Stat(exe)
	if err != nil {
		return DaemonSocket()
	}
	// Size and modification time are what change when this binary is rebuilt;
	// the path is part of the hash so two installs never share a daemon.
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d", exe, info.Size(), info.ModTime().UnixNano())))
	return filepath.Join(RuntimeDir(), "daemon-"+hex.EncodeToString(sum[:6])+".sock")
}
