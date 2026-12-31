package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// BuildDaemonSocket names the historical per-build address. It is retained
// for migration diagnostics; new desktop startup must use one data owner and
// never create a second daemon merely because the executable changed.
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
