package app

import (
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
	if err := (&App{}).installRemoteDaemon(host); err != nil {
		t.Fatal(err)
	}
	t.Logf("installed in %s", time.Since(start).Round(time.Millisecond))
}
