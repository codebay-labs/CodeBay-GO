//go:build windows

package acp

import (
	"os/exec"
	"strconv"
	"syscall"
)

// configureProcess puts the agent in its own process group so a stop reaches
// the children a wrapper such as npx starts.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killProcess stops the agent and its children. taskkill walks the tree a
// wrapper such as npx started; a plain Kill would leave node running.
func killProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	if err := exec.Command("taskkill", "/T", "/F", "/PID", pid).Run(); err != nil {
		_ = cmd.Process.Kill()
	}
}
