package lock

import (
	"errors"
	"os"
	"path/filepath"
)

type Handle struct{ f *os.File }

// AcquireNamed takes the single-instance lock. The socket file proves nothing:
// a crash leaves it behind and the next start would refuse.
func AcquireNamed(dir, name string) (*Handle, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, errors.New("another " + name + " is running")
	}
	return &Handle{f: f}, nil
}

func (h *Handle) Release() {
	_ = unlockFile(h.f)
	_ = h.f.Close()
}
