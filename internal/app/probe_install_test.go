package app

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestProbeInstallRemoteDaemon(t *testing.T) {
	host := os.Getenv("CODEBAY_REMOTE_PROBE")
	if host == "" {
		t.Skip("CODEBAY_REMOTE_PROBE not set")
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	arch, err := remoteHostArch(ctx, host)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&App{}).installRemoteDaemon(host, arch); err != nil {
		t.Fatal(err)
	}
	t.Logf("installed in %s", time.Since(start).Round(time.Millisecond))
}
