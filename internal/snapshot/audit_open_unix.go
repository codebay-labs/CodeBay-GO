//go:build unix

package snapshot

import (
	"golang.org/x/sys/unix"
	"os"
)

func openAuditFile(root *os.Root, path string) (*os.File, error) {
	return root.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
}
