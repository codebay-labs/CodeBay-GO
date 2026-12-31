//go:build windows

package hostrouter

import (
	"os/exec"
	"sync"
)

type askpassBroker struct {
	mu sync.Mutex
}

func newAskpassBroker() *askpassBroker { return &askpassBroker{} }

func (b *askpassBroker) passwordFor(string) string  { return "" }
func (b *askpassBroker) setPassword(string, string) {}
func (b *askpassBroker) clearPassword(string)       {}
func (b *askpassBroker) preload(string)             {}
func (b *askpassBroker) batchMode(string) []string  { return []string{"-o", "BatchMode=yes"} }
func (b *askpassBroker) applyEnv(*exec.Cmd, string) {}
func (b *askpassBroker) closeAll()                  {}

// RunAskpass is a no-op on Windows, where ssh askpass uses the native dialog.
func RunAskpass(string) {}

func setProcessGroup(*exec.Cmd) {}
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
