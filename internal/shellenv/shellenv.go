// Package shellenv gives a window started from Finder the PATH a login shell
// has, where node, Homebrew and version managers live.
package shellenv

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// marker brackets the PATH a shell prints, so rc-file chatter cannot be read as
// part of it.
const marker = "__CODEBAY_PATH__"

// timeout bounds the shell; a slow rc must not hold the window shut.
const timeout = 2 * time.Second

// Apply replaces this process's PATH with the login shell's, so programs it
// starts find the commands the user's terminal does.
func Apply() {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	apply(ctx)
}

func apply(ctx context.Context) {
	if runtime.GOOS == "windows" {
		return
	}
	if path, ok := loginPath(ctx); ok {
		os.Setenv("PATH", path)
		return
	}
	os.Setenv("PATH", withCommonDirs(os.Getenv("PATH")))
}

// loginPath asks the login shell for PATH, which is where version managers add
// their directories. A GUI app is not guaranteed SHELL, so usual shells follow.
func loginPath(ctx context.Context) (string, bool) {
	shell := os.Getenv("SHELL")
	candidates := []string{shell, "/bin/zsh", "/bin/bash"}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if candidate == "" || seen[candidate] {
			continue
		}
		seen[candidate] = true
		script := "printf '" + marker + "%s" + marker + "' \"$PATH\""
		command := exec.CommandContext(ctx, candidate, "-lic", script)
		var out strings.Builder
		command.Stdout = &out
		if err := command.Run(); err != nil {
			continue
		}
		if path, ok := betweenMarkers(out.String()); ok {
			return path, true
		}
	}
	return "", false
}

func betweenMarkers(text string) (string, bool) {
	start := strings.Index(text, marker)
	if start < 0 {
		return "", false
	}
	rest := text[start+len(marker):]
	end := strings.Index(rest, marker)
	if end < 0 {
		return "", false
	}
	path := strings.TrimSpace(rest[:end])
	return path, path != ""
}

// withCommonDirs adds the usual install locations to path, in front, once.
func withCommonDirs(path string) string {
	existing := map[string]bool{}
	for _, dir := range strings.Split(path, ":") {
		existing[dir] = true
	}
	var front []string
	for _, dir := range []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/local/sbin"} {
		if !existing[dir] {
			front = append(front, dir)
			existing[dir] = true
		}
	}
	if len(front) == 0 {
		return path
	}
	if path == "" {
		return strings.Join(front, ":")
	}
	return strings.Join(front, ":") + ":" + path
}
