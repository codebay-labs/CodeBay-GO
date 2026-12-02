package app

import (
	"os"
	"testing"
)

func TestProbeInstallOnly(t *testing.T) {
	host := os.Getenv("CODEBAY_REMOTE_PROBE")
	if host == "" {
		t.Skip("set CODEBAY_REMOTE_PROBE")
	}
	a := &App{}
	if err := a.installRemoteDaemon(host); err != nil {
		t.Fatal(err)
	}
}
