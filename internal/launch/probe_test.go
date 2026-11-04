package launch

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeRunsOnceForConcurrentCallers(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	p := &Probe{
		Machine: Machine{GOOS: "darwin", Env: Env{"SHELL": "/bin/sh"}},
		Run: func(string) (string, error) {
			calls.Add(1)
			<-release
			return "/probe/bin", nil
		},
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if path, status := p.PATH(); path != "/probe/bin" || status != ProbeReady {
				t.Errorf("got %q %v", path, status)
			}
		}()
	}
	waitForStatus(t, p, ProbeRunning)
	close(release)
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("probe ran %d times, want 1", got)
	}
}

func TestProbeFailureIsNotAnEmptyPATH(t *testing.T) {
	var calls atomic.Int32
	p := &Probe{
		Machine: Machine{GOOS: "darwin", Env: Env{}},
		Run: func(string) (string, error) {
			calls.Add(1)
			return "", errors.New("rc file hangs")
		},
	}
	path, status := p.PATH()
	if path != "" || status != ProbeFailed {
		t.Fatalf("got %q %v", path, status)
	}
	// The failure is remembered: a launch must not re-run the probe each time.
	if _, status := p.PATH(); status != ProbeFailed || calls.Load() != 1 {
		t.Fatalf("status %v after %d probes", status, calls.Load())
	}
}

func TestEffectivePATHMergesProbeAndInstallDirs(t *testing.T) {
	p := &Probe{
		Machine: Machine{GOOS: "darwin", Home: "/home/test", Env: Env{}},
		Run:     func(string) (string, error) { return "/opt/probe/bin:/usr/bin", nil },
	}
	merged := p.EffectivePATH(Machine{GOOS: "darwin", Home: "/home/test", Env: Env{}}, "/usr/bin:/bin")
	for _, want := range []string{"/opt/probe/bin", "/home/test/.local/bin", "/usr/local/bin"} {
		if !strings.Contains(merged, want) {
			t.Errorf("%q missing from %q", want, merged)
		}
	}
	if parts := strings.Split(merged, ":"); parts[0] != "/usr/bin" || parts[1] != "/bin" {
		t.Errorf("explicit PATH lost priority: %q", merged)
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(merged, ":") {
		if seen[part] {
			t.Errorf("duplicate %q", part)
		}
		seen[part] = true
	}
}

func TestParseProbeOutput(t *testing.T) {
	output := "welcome to zsh\n" + probeMarker + "/opt/homebrew/bin:/usr/bin\n"
	if got := parseProbeOutput(output); got != "/opt/homebrew/bin:/usr/bin" {
		t.Fatalf("got %q", got)
	}
	if got := parseProbeOutput("no marker here"); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestProbeUsesTheLoginShell(t *testing.T) {
	if _, err := probeShellPATH(""); err == nil {
		t.Fatal("empty shell must not probe")
	}
}

func waitForStatus(t *testing.T, p *Probe, want ProbeStatus) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, status := p.Peek(); status == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("probe never reached status %v", want)
}
