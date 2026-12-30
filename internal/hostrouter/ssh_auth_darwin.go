//go:build darwin

package hostrouter

import (
	"context"
	"fmt"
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

func storeKeychainPassword(host, password string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "add-generic-password", "-U", "-s", sshKeychainService, "-a", host, "-w", password).CombinedOutput()
	if err != nil {
		return fmt.Errorf("store ssh password in keychain: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
