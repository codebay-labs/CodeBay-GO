//go:build windows

package dshembed

import "os/exec"

// setProcessGroup is a no-op: Windows has no process groups to join without a
// job object, which the standard library does not expose.
func setProcessGroup(cmd *exec.Cmd) {}

// terminateHost kills the direct child: there is no SIGTERM to send.
func terminateHost(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// killHost kills the direct child.
func killHost(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
