// Package localdaemon runs the daemon's local data control plane in-process
// for headless fixtures and tests. It binds the same local handlers and
// authentication middleware the daemon serves, without opening a socket,
// launching a child process, or starting any daemon background subsystem.
package localdaemon

import (
	"context"
	"errors"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/daemoncmd"
)

// ErrClosed is returned when Call runs after Close.
var ErrClosed = errors.New("localdaemon: backend closed")

// Backend lazily starts one in-process control plane and closes it when told.
// A fresh Backend is cheap; the stores open on the first RPC and then persist
// for the lifetime of the value. Call and Close are safe to race.
type Backend struct {
	mu     sync.Mutex
	opened bool
	closed bool
	inner  *daemoncmd.InProcess
	err    error
}

// New returns an unopened in-process control plane.
func New() *Backend { return &Backend{} }

// Call runs one local RPC through the in-process control plane, opening the
// stores on first use. Calls are serialized with Close, so a call either
// completes before the backend shuts down or fails with ErrClosed.
func (b *Backend) Call(ctx context.Context, method string, params, out any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	if !b.opened {
		b.opened = true
		b.inner, b.err = daemoncmd.NewInProcess()
	}
	if b.err != nil {
		return b.err
	}
	return b.inner.Call(ctx, method, params, out)
}

// Close releases the resources held by the in-process control plane. It is
// idempotent and waits for any in-flight Call to return.
func (b *Backend) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	if b.inner != nil {
		b.inner.Close()
		b.inner = nil
	}
}
