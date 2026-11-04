package launch

import (
	"strings"
	"sync"
)

// probeMarker marks where rc-file noise ends, so it can be stripped from stdout.
const probeMarker = "__CODEBAY_PATH__="

// ProbeStatus says what a PATH probe has to say. "Not ready yet" is not "the
// shell has no PATH": the latter must never be cached as a bare environment.
type ProbeStatus int

const (
	// ProbeIdle means nothing has asked yet.
	ProbeIdle ProbeStatus = iota
	// ProbeRunning means one caller is probing and the others are waiting on it.
	ProbeRunning
	// ProbeReady means the value is the login shell's own PATH.
	ProbeReady
	// ProbeFailed means the probe could not answer; there is no value to merge.
	ProbeFailed
)

// Probe resolves the login shell's PATH once per process. An app started by
// launchd gets a minimal PATH where Homebrew and npm agents are invisible.
type Probe struct {
	Machine Machine
	// Run is the injectable half: tests replace the subprocess.
	Run func(shell string) (string, error)

	mu     sync.Mutex
	done   chan struct{}
	path   string
	status ProbeStatus
}

// Default is the process-wide probe, so a warm-up at startup is what the first
// click reuses.
var Default = &Probe{}

// parseProbeOutput keeps what follows the marker on its own line, which is the
// only part of the output that is not rc-file noise.
func parseProbeOutput(output string) string {
	_, rest, ok := strings.Cut(output, probeMarker)
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(rest, "\n")
	return strings.TrimSpace(line)
}

// Peek reports what is known without starting or waiting for a probe.
func (p *Probe) Peek() (string, ProbeStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.path, p.status
}

// PATH returns the probed PATH and its status. Concurrent callers share one
// probe: one login shell per process, not one per session.
func (p *Probe) PATH() (string, ProbeStatus) {
	for {
		p.mu.Lock()
		switch p.status {
		case ProbeReady, ProbeFailed:
			path, status := p.path, p.status
			p.mu.Unlock()
			return path, status
		case ProbeRunning:
			done := p.done
			p.mu.Unlock()
			<-done
		default:
			done := make(chan struct{})
			p.done, p.status = done, ProbeRunning
			p.mu.Unlock()
			p.run(done)
			return p.Peek()
		}
	}
}

// WarmUp starts the probe without waiting, for callers with nothing to do yet.
func (p *Probe) WarmUp() { go p.PATH() }

// run executes one probe outside the lock and publishes its outcome.
func (p *Probe) run(done chan struct{}) {
	run := p.Run
	if run == nil {
		run = probeShellPATH
	}
	path, err := run(p.shellName())
	p.mu.Lock()
	if err != nil || strings.TrimSpace(path) == "" {
		p.path, p.status = "", ProbeFailed
	} else {
		p.path, p.status = strings.TrimSpace(path), ProbeReady
	}
	close(done)
	p.mu.Unlock()
}

// shellName is the shell to probe: the user's login shell, or the one a fresh
// Terminal window would start.
func (p *Probe) shellName() string {
	m := p.Machine.normalized()
	if shell := m.Env["SHELL"]; shell != "" && isExecutable(shell, m.GOOS) {
		return shell
	}
	if m.GOOS == "windows" {
		return ""
	}
	return "/bin/zsh"
}

// EffectivePATH merges an explicit PATH (first: it is the user's own), the probed
// login-shell PATH and the well-known install directories.
func (p *Probe) EffectivePATH(m Machine, base string) string {
	m = m.normalized()
	sep := pathSeparator(m.GOOS)
	var parts []string
	seen := map[string]bool{}
	add := func(raw string) {
		for _, dir := range strings.Split(raw, sep) {
			if dir = strings.TrimSpace(dir); dir != "" && !seen[dir] {
				seen[dir] = true
				parts = append(parts, dir)
			}
		}
	}
	add(base)
	if path, status := p.PATH(); status == ProbeReady {
		add(path)
	}
	add(strings.Join(installDirs(m), sep))
	return strings.Join(parts, sep)
}
