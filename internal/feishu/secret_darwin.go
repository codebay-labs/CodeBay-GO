package feishu

import (
	"context"
	"encoding/hex"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

var validApp = regexp.MustCompile(`^cli_[a-zA-Z0-9_-]{1,100}$`)

// The packaged application uses CGO_ENABLED=0. Keep secrets out of process arguments.
func putSecret(id, secret string) error {
	if !validApp.MatchString(id) || secret == "" || len(secret) > 256 {
		return errors.New("invalid Feishu credentials")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "-i")
	cmd.Stdin = strings.NewReader("add-generic-password -U -s CodeBay.Feishu -a " + id + " -X " + hex.EncodeToString([]byte(secret)) + "\n")
	if err := cmd.Run(); err != nil {
		return errors.New("Keychain write failed")
	}
	stored, e := getSecret(id)
	if e != nil || stored != secret {
		return errors.New("Keychain verification failed")
	}
	return nil
}
func getSecret(id string) (string, error) {
	if !validApp.MatchString(id) {
		return "", errors.New("invalid Feishu App ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, e := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", "CodeBay.Feishu", "-a", id, "-w").Output()
	if e != nil {
		return "", errors.New("Keychain: enter the App Secret or grant access")
	}
	return strings.TrimSpace(string(data)), nil
}
