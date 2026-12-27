//go:build !darwin && !windows

package power

type noopKeeper struct{}

func newPlatformKeeper() Keeper { return noopKeeper{} }

func (noopKeeper) Acquire(string) error { return nil }
func (noopKeeper) Release() error       { return nil }
