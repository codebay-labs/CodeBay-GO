//go:build !windows

package daemoncmd

import (
	"os"
	"os/signal"
	"syscall"
)

func shutdownSignal() <-chan os.Signal {
	// A remote daemon lives in a tmux session; killing that session hangs up
	// its pane, and the hangup must not take the daemon down with it.
	signal.Ignore(syscall.SIGHUP)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	return ch
}
