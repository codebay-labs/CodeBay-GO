package hostrouter

import (
	"context"
	"errors"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestArchitectureRefusalDoesNotRetryOrDeploy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "calls")
	// Exact mux error seen in the field. Local fake SSH cannot dial any host.
	script := "#!/bin/sh\necho attempt >> " + shellQuote(marker) + "\necho 'mux_client_request_session: session request failed: Session open refused by peer' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := New(Options{PulseInterval: -1})
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var steps []string
	_, _, err := r.ensureRemoteDaemonBinary(ctx, "fixture", sshConfig{}, 0, func(p protocol.HostProgress) { steps = append(steps, p.Step) })
	if err == nil || !isSSHChannelFailure(err) || !strings.Contains(err.Error(), "Session open refused by peer") {
		t.Fatalf("missing refusal detail: %v", err)
	}
	data, _ := os.ReadFile(marker)
	if strings.Count(string(data), "attempt") != 1 || len(steps) != 1 || steps[0] != "checking architecture" {
		t.Fatalf("calls=%q steps=%v", data, steps)
	}
	// Other control probes also stop immediately at exit255.
	_, err = r.sshOutputRetry(ctx, "fixture", sshConfig{}, "uname -m")
	if !isSSHChannelFailure(err) {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(marker)
	if strings.Count(string(data), "attempt") != 2 {
		t.Fatalf("refusal retried: %q", data)
	}
}

func TestHostConnectionProgressRetainsAttemptStart(t *testing.T) {
	r := New(Options{PulseInterval: -1})
	defer r.Close()
	r.mu.Lock()
	flight, status, _ := r.launchFlightLocked("fixture", false, false)
	r.mu.Unlock()
	// launchFlightLocked registers a waitgroup slot; no dial goroutine for fixture.
	defer func() { flight.cancel(); r.wg.Done() }()
	started := status.Progress.StartedAtMS
	if started == 0 {
		t.Fatal("missing start time")
	}
	r.reportProgress("fixture", flight.attempt, .3, "checking architecture")
	r.reportProgress("fixture", flight.attempt, .4, "checking binary")
	st, e := r.StatusOf("fixture")
	if e != nil || st.Progress.StartedAtMS != started || st.Progress.Step != "checking binary" {
		t.Fatalf("status=%+v err=%v", st, e)
	}
	r.reportProgress("fixture", flight.attempt-1, .6, "stale")
	st, e = r.StatusOf("fixture")
	if e != nil || st.Progress.Step != "checking binary" {
		t.Fatalf("stale progress accepted: %+v", st)
	}
	if classifyConnectFailure(errors.New("probe remote architecture: refused")) != "architecture_failed" {
		t.Fatal("incorrect host error class")
	}
}
