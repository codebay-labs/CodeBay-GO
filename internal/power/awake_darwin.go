//go:build darwin

package power

import (
	"errors"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	kIOPMAssertionLevelOn = 255
	kCFStringEncodingUTF8 = 0x08000100
)

type darwinKeeper struct {
	mu       sync.Mutex
	loaded   bool
	loadErr  error
	held     bool
	assertID uint32

	createCFString func(alloc uintptr, cStr string, encoding uint32) uintptr
	releaseCF      func(cf uintptr)
	createAssert   func(assertType uintptr, level uint32, reason uintptr, id *uint32) int32
	releaseAssert  func(id uint32) int32
}

func newPlatformKeeper() Keeper {
	return &darwinKeeper{}
}

func (k *darwinKeeper) ensureLoadedLocked() error {
	if k.loaded {
		return k.loadErr
	}
	k.loaded = true
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		k.loadErr = err
		return err
	}
	iokit, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		k.loadErr = err
		return err
	}
	purego.RegisterLibFunc(&k.createCFString, cf, "CFStringCreateWithCString")
	purego.RegisterLibFunc(&k.releaseCF, cf, "CFRelease")
	purego.RegisterLibFunc(&k.createAssert, iokit, "IOPMAssertionCreateWithName")
	purego.RegisterLibFunc(&k.releaseAssert, iokit, "IOPMAssertionRelease")
	return nil
}

func (k *darwinKeeper) Acquire(reason string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.held {
		return nil
	}
	if err := k.ensureLoadedLocked(); err != nil {
		return err
	}
	// PreventUserIdleSystemSleep allows the display to sleep normally while
	// keeping the CPU/network awake for background agent work.
	cfType := k.createCFString(0, "PreventUserIdleSystemSleep", kCFStringEncodingUTF8)
	if cfType == 0 {
		return errors.New("power: failed to allocate assertion type CFString")
	}
	defer k.releaseCF(cfType)

	cfReason := k.createCFString(0, reason, kCFStringEncodingUTF8)
	if cfReason == 0 {
		return errors.New("power: failed to allocate reason CFString")
	}
	defer k.releaseCF(cfReason)

	var id uint32
	rc := k.createAssert(cfType, kIOPMAssertionLevelOn, cfReason, (*uint32)(unsafe.Pointer(&id)))
	if rc != 0 {
		return errors.New("power: IOPMAssertionCreateWithName failed")
	}
	k.assertID = id
	k.held = true
	return nil
}

func (k *darwinKeeper) Release() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.held {
		return nil
	}
	id := k.assertID
	k.assertID = 0
	k.held = false
	if k.releaseAssert == nil {
		return nil
	}
	if rc := k.releaseAssert(id); rc != 0 {
		return errors.New("power: IOPMAssertionRelease failed")
	}
	return nil
}
