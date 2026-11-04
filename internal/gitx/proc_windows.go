//go:build windows

package gitx

import "os/exec"

func setProcessGroup(cmd *exec.Cmd) {}

// killProcessGroup reaches the direct child only: the standard library has no job
// object, so a helper git started survives until it writes to a closed pipe.
func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
