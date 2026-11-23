//go:build unix

package sessionlock

import (
	"errors"
	"os"
	"syscall"
)

// locked asks for the lease without waiting. A free lease is taken and given
// back at once, so the window another writer can trip over lasts microseconds;
// a held one reports EWOULDBLOCK, which is the answer we want.
func locked(file *os.File) (bool, error) {
	err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return true, nil
		}
		return false, err
	}
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	return false, nil
}
