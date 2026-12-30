// Package remotessh is a thin compatibility layer kept for packages that
// still refer to the legacy bridge type. All real host management lives in
// internal/hostrouter.
package remotessh

import "github.com/codebay-labs/codebay-go/internal/hostrouter"

// HostStatus is the legacy status shape for one remote host.
type HostStatus = hostrouter.HostStatus

// Options configures the daemon host router.
type Options = hostrouter.Options

// Bridge is the previous name of the daemon host router.
type Bridge = hostrouter.Router

// ErrPasswordRequired reports that SSH needs an interactive password.
var ErrPasswordRequired = hostrouter.ErrPasswordRequired

// NewBridge creates a daemon host router using the legacy name.
func NewBridge(opts Options) *Bridge {
	return hostrouter.New(opts)
}
