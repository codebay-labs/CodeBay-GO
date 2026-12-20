//go:build darwin

package remotessh

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

const sshKeychainService = "codebay-ssh"

func loadKeychainPassword(host string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", sshKeychainService, "-a", host, "-w").Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\n")
}
