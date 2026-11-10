//go:build windows

package daemoncmd

import (
	"os"
	"os/signal"
)

// Windows delivers Ctrl+C as os.Interrupt and has no SIGTERM to also wait for.
func shutdownSignal() <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt)
	return ch
}
