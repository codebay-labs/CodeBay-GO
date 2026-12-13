// Package verifyapi runs a topic's acceptance check on the machine that owns the
// toolchain, so "finished" is a machine's verdict rather than the account of the
// agent that did the work.
//
// It executes a command the owner typed, at the same trust level as agent.start
// (which already runs an arbitrary argv). It is bounded all the same: a wall-clock
// deadline, an output ceiling, and a working directory that must exist.
package verifyapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// DefaultTimeout is how long a check runs before it is cut off. A build that
// takes longer than this is not an acceptance check, it is a job.
const DefaultTimeout = 180 * time.Second

// MaxTimeout bounds what a caller may ask for.
const MaxTimeout = 15 * time.Minute

// maxOutput keeps one verdict small enough to store on the topic and render.
const maxOutput = 64 * 1024

// Params is the body of verify.run.
type Params struct {
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

// Result is one verdict. Output holds stdout and stderr interleaved in the order
// the check wrote them, because a failure's reason is usually on stderr while
// its context is on stdout.
type Result struct {
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	Truncated  bool   `json:"truncated,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out,omitempty"`
}

// Service answers verify.run.
type Service struct{}

func New() *Service { return &Service{} }

// Run executes one acceptance check and reports what the machine said.
func (s *Service) Run(ctx context.Context, raw json.RawMessage) (any, error) {
	var p Params
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	command := strings.TrimSpace(p.Command)
	if command == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "command is required")
	}
	cwd := strings.TrimSpace(p.Cwd)
	if cwd == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "cwd is required")
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "not a directory: %s", cwd)
	}
	timeout := DefaultTimeout
	if p.TimeoutSec > 0 {
		timeout = time.Duration(p.TimeoutSec) * time.Second
		if timeout > MaxTimeout {
			timeout = MaxTimeout
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	started := time.Now()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
	cmd.Dir = cwd
	// A check must not stop to ask for a password nobody can answer.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "CI=1")
	var buf cappedBuffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err = cmd.Run()
	res := Result{
		Output:     buf.String(),
		Truncated:  buf.truncated,
		DurationMs: time.Since(started).Milliseconds(),
	}
	if runCtx.Err() != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, nil
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
		res.ExitCode = 0
	case errors.As(err, &exit):
		res.ExitCode = exit.ExitCode()
	default:
		// The check itself could not start: a missing shell or an unreadable
		// directory is not a failed acceptance, it is no verdict at all.
		return nil, protocol.Errorf(protocol.CodeInternal, "cannot run the check: %v", err)
	}
	return res, nil
}

// cappedBuffer collects output up to a ceiling and keeps draining past it, so a
// chatty check cannot block on a full pipe or grow the daemon's memory.
type cappedBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := maxOutput - b.buf.Len()
	if room <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		b.buf.Write(p[:room])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *cappedBuffer) String() string { return b.buf.String() }
