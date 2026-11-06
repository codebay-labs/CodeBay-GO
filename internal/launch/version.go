package launch

import (
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// versionProbeTimeout bounds one CLI's answer: a program that hangs on --version
// must not hold the settings page.
const versionProbeTimeout = 3 * time.Second

// versionToken is what a version answer looks like: digits and dots, optionally
// behind a leading v. Anything else is prose, not a version.
var versionToken = regexp.MustCompile(`^v?[0-9]+(\.[0-9]+)*([-.][0-9A-Za-z]+)*$`)

// Version runs the executable's own --version and returns the version token it
// prints ("v2.1.292"), or an error when it prints none.
func Version(ctx context.Context, executable string) (string, error) {
	if executable == "" {
		return "", errors.New("no executable")
	}
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, executable, "--version").Output()
	if err != nil {
		return "", err
	}
	return ParseVersion(string(out))
}

// ParseVersion is the answer half: the first token that reads as a version.
func ParseVersion(output string) (string, error) {
	for _, field := range strings.Fields(output) {
		token := strings.Trim(field, "(),;:")
		if !versionToken.MatchString(token) {
			continue
		}
		if token[0] == 'v' {
			return token, nil
		}
		return "v" + token, nil
	}
	return "", errors.New("no version in the output")
}

// Help runs the executable's own --help and returns its first headBudget
// characters: the model needs the flags, not the whole manual.
func Help(ctx context.Context, executable string) (string, error) {
	if executable == "" {
		return "", errors.New("no executable")
	}
	ctx, cancel := context.WithTimeout(ctx, versionProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, executable, "--help").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if len(text) > 4000 {
		text = text[:4000] + "\n[truncated]"
	}
	if err != nil && text == "" {
		return "", err
	}
	return text, nil
}
