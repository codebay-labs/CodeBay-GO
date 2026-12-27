//go:build windows

package power

import (
	"runtime"
	"sync"

	"golang.org/x/sys/windows"
)

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var (
	kernel32DLL            = windows.NewLazySystemDLL("kernel32.dll")
	procSetThreadExecState = kernel32DLL.NewProc("SetThreadExecutionState")
)

type windowsKeeper struct {
	mu     sync.Mutex
	held   bool
	cmdCh  chan bool
	doneCh chan error
}

func newPlatformKeeper() Keeper {
	return &windowsKeeper{}
}

func (k *windowsKeeper) ensureWorkerLocked() {
	if k.cmdCh != nil {
		return
	}
	k.cmdCh = make(chan bool)
	k.doneCh = make(chan error)
	go func() {
		// SetThreadExecutionState is per-OS-thread, so pin one worker thread
		// for both acquire and release calls.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		for want := range k.cmdCh {
			flags := uintptr(esContinuous)
			if want {
				flags |= esSystemRequired
			}
			r1, _, err := procSetThreadExecState.Call(flags)
			if r1 == 0 {
				k.doneCh <- err
			} else {
				k.doneCh <- nil
			}
		}
	}()
}

func (k *windowsKeeper) Acquire(_ string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.held {
		return nil
	}
	k.ensureWorkerLocked()
	k.cmdCh <- true
	err := <-k.doneCh
	if err == nil {
		k.held = true
	}
	return err
}

func (k *windowsKeeper) Release() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.held {
		return nil
	}
	k.ensureWorkerLocked()
	k.cmdCh <- false
	err := <-k.doneCh
	k.held = false
	return err
}

func (k *windowsKeeper) Close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	var err error
	if k.held && k.cmdCh != nil {
		k.cmdCh <- false
		err = <-k.doneCh
		k.held = false
	}
	if k.cmdCh != nil {
		close(k.cmdCh)
		k.cmdCh = nil
		k.doneCh = nil
	}
	return err
}
