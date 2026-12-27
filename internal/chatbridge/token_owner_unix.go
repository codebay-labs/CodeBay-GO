//go:build !windows

package chatbridge

import (
	"os"
	"syscall"
)

func tokenOwnedByCurrentUser(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return st.Uid == uint32(os.Getuid())
}
