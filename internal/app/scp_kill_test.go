//go:build !windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A cancelled scp must take its ssh child with it: a surviving child keeps the
// bridge session open and stalls every other channel through that bridge.
func TestScpRemoteFileKillsChildOnTimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	fake := filepath.Join(dir, "scp")
	script := `#!/bin/sh
sleep 60 & echo $! > ` + strconv.Quote(pidFile) + `
wait
`
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// Headroom for the fake scp's shell startup under parallel test load: a
	// tighter budget kills it before it records the child pid (flaky).
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := scpRemoteFile(ctx, "host", "local", "remote"); err == nil {
		t.Fatal("expected a timeout error")
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if syscall.Kill(pid, 0) != nil {
			return // the child died with the group: the fix works
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("scp child %d survived the cancelled upload", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
