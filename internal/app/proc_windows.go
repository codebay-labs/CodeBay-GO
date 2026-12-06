//go:build windows

package app

import "os/exec"

func setProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup reaches the direct child only: the standard library has no
// job object, so an ssh child scp started survives its parent.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
