//go:build !windows

package acp

import (
	"os/exec"
	"syscall"
	"time"
)

// configureProcess puts the agent in its own process group: wrappers such as
// npx start the real server as a child, and stopping the group stops both.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcess stops the agent and every process in its group. A process that
// ignores the polite signal is killed once the group has had a moment to go.
func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	go func() {
		time.Sleep(2 * time.Second)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}()
}
