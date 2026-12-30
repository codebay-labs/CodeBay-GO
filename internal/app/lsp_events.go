package app

import "github.com/codebay-labs/codebay-go/internal/protocol"

// applyLSPEvent folds one daemon LSP event (diagnostics, status, install) into
// the open reader tabs. It reports whether the event belonged to the LSP
// stream. Language server processes live in the daemon; the window only
// mirrors their state.
func (a *App) applyLSPEvent(ev protocol.Event) bool {
	return false
}

// syncLSPStates refreshes the mirrored LSP workspace state from the daemon
// snapshot. It must be safe to call on the UI goroutine and return without
// blocking on RPC.
func (a *App) syncLSPStates() {}
