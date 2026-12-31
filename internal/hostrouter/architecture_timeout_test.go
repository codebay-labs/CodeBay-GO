package hostrouter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestArchitectureUsesSSHConnectionBudget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir := t.TempDir()
	// A proxy may authenticate the local master before its first channel is ready.
	// An unsupported architecture ends the probe without any deployment.
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nsleep 9\necho test-arch\necho "+sshDoneMarker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := New(Options{PulseInterval: -1})
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	probe := func(budget time.Duration) error {
		_, _, err := r.ensureRemoteDaemonBinary(ctx, "fixture", sshConfig{connectTimeout: budget}, 0, func(protocol.HostProgress) {})
		return err
	}
	if err := probe(15 * time.Second); err == nil || !strings.Contains(err.Error(), "unsupported remote architecture") {
		t.Fatalf("cold channel: %v", err)
	}
	if err := probe(100 * time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("short timeout: %v", err)
	}
}
