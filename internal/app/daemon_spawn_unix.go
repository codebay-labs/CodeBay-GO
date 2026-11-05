//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// detachProcess starts the daemon in a session of its own, so quitting the app
// does not hang it up: sessions kept on quit must outlive the window.
func detachProcess(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
