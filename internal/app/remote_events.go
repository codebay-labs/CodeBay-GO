package app

import "github.com/codebay-labs/codebay-go/internal/protocol"

// applyHostEvent folds one daemon host lifecycle event into the remote view.
// It reports whether the event belonged to the host lifecycle stream. Host
// state is owned by the daemon HostRouter; the window only mirrors it.
func (a *App) applyHostEvent(ev protocol.Event) bool {
	return false
}

// syncHostStates refreshes the mirrored host connection states from the
// daemon snapshot. It must be safe to call on the UI goroutine and return
// without blocking on RPC.
func (a *App) syncHostStates() {}
