//go:build windows

package app

import (
	"os/exec"
	"syscall"
)

// detachProcess starts the daemon without a console of its own, so quitting the
// app does not take the sessions with it.
func detachProcess(command *exec.Cmd) {
	// DETACHED_PROCESS, from winbase.h.
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008}
}
