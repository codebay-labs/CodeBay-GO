package paths

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
)

// HostTunnelSocket is the local unix socket that proxies raw IPC frames to the
// daemon on host. It lives beside the main daemon socket and is recreated on
// every daemon start, so clients discover it through hosts.status/connect.
func HostTunnelSocket(host string) string {
	sum := sha256.Sum256([]byte(host))
	name := "host-" + hex.EncodeToString(sum[:8]) + ".sock"
	return filepath.Join(RuntimeDir(), name)
}
