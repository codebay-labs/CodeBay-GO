package shellenv

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scriptedShell writes a fake login shell that prints what the test tells it.
func scriptedShell(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shell")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestApplyTakesTheShellsPath covers the Finder case: the window starts with a
// minimal PATH, and the shell's PATH must become the one sessions see.
func TestApplyTakesTheShellsPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no login shell PATH")
	}
	dir := t.TempDir()
	node := filepath.Join(dir, "node")
	if err := os.WriteFile(node, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	shell := scriptedShell(t, "printf 'chatter\\n'\nprintf '"+marker+"%s"+marker+"' \""+dir+":/usr/bin:/bin\"")
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")
	apply(context.Background())
	if got := os.Getenv("PATH"); !strings.HasPrefix(got, dir+":") {
		t.Fatalf("PATH = %q, want the shell's", got)
	}
	if found, err := exec.LookPath("node"); err != nil || found != node {
		t.Fatalf("LookPath(node) = %q, %v; want %q", found, err, node)
	}
}

// TestApplyFallsBackToCommonDirs keeps brew and system tools reachable when the
// shell cannot be asked.
func TestApplyFallsBackToCommonDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows has no login shell PATH")
	}
	t.Setenv("SHELL", scriptedShell(t, "exit 1"))
	t.Setenv("PATH", "/usr/bin:/bin")
	// loginPath also tries /bin/zsh and /bin/bash, which answer on a CI
	// runner; a cancelled probe is what makes the shell unusable.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	apply(ctx)
	got := os.Getenv("PATH")
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"} {
		if !strings.Contains(got, dir) {
			t.Fatalf("PATH = %q, missing %s", got, dir)
		}
	}
}

// TestBetweenMarkersIgnoresShellNoise keeps rc output out of the PATH.
func TestBetweenMarkersIgnoresShellNoise(t *testing.T) {
	path, ok := betweenMarkers("noise __CODEBAY_PATH__/a:/b__CODEBAY_PATH__ more")
	if !ok || path != "/a:/b" {
		t.Fatalf("betweenMarkers = %q, %v", path, ok)
	}
	if _, ok := betweenMarkers("no markers"); ok {
		t.Fatal("betweenMarkers accepted text without markers")
	}
}

// TestWithCommonDirsAddsOnlyMissing keeps the user's ordering and avoids
// duplicates.
func TestWithCommonDirsAddsOnlyMissing(t *testing.T) {
	got := withCommonDirs("/usr/bin:/opt/homebrew/bin:/bin")
	if got != "/opt/homebrew/sbin:/usr/local/bin:/usr/local/sbin:/usr/bin:/opt/homebrew/bin:/bin" {
		t.Fatalf("withCommonDirs = %q", got)
	}
}
