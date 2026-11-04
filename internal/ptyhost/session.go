package ptyhost

import (
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/journal"
	"github.com/codebay-labs/codebay-go/internal/pty"
)

// Spec is everything needed to start one session.
type Spec struct {
	Argv []string
	Env  []string
	Cwd  string
	Rows uint16
	Cols uint16
	// OnOutput receives each batch with the absolute offset it starts at; it is
	// wired before the pump starts, so the first batch is never dropped.
	OnOutput func(start int64, p []byte)
}

// Session owns one PTY session's output ring and the exit notification on top
// of the platform pty.
type Session struct {
	shell pty.Session
	ring  *journal.Ring

	mu      sync.Mutex
	exited  bool
	code    int32
	signal  int
	waiters []chan struct{}

	onOutput func(start int64, p []byte)
}

func Start(spec Spec, ringSize int) (*Session, error) {
	shell, err := pty.Start(pty.Spec{
		Argv: spec.Argv, Env: spec.Env, Cwd: spec.Cwd, Rows: spec.Rows, Cols: spec.Cols,
	})
	if err != nil {
		return nil, err
	}
	s := &Session{shell: shell, ring: journal.NewRing(ringSize), onOutput: spec.OnOutput}
	go s.pump()
	go s.reap()
	return s, nil
}

func (s *Session) pump() {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.shell.Read(buf)
		if n > 0 {
			start := s.ring.End()
			s.ring.Append(buf[:n])
			if s.onOutput != nil {
				s.onOutput(start, buf[:n])
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Session) reap() {
	code, signal := s.shell.Wait()
	s.mu.Lock()
	s.exited = true
	s.code, s.signal = code, signal
	for _, ch := range s.waiters {
		close(ch)
	}
	s.waiters = nil
	s.mu.Unlock()
}

// WaitExit blocks until the child is reaped, or reports 0/0 after d.
func (s *Session) WaitExit(d time.Duration) (int32, int) {
	s.mu.Lock()
	if s.exited {
		defer s.mu.Unlock()
		return s.code, s.signal
	}
	ch := make(chan struct{})
	s.waiters = append(s.waiters, ch)
	s.mu.Unlock()
	select {
	case <-ch:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.code, s.signal
	case <-time.After(d):
		return 0, 0
	}
}

// TailString is the retained output as text, for tests and CLI output.
func (s *Session) TailString() string {
	return string(s.ring.Range(s.ring.Start(), s.ring.End()))
}

// Range returns banked bytes in [from, to), clamped to what is retained; nil
// means part of that span has already been dropped.
func (s *Session) Range(from, to int64) []byte {
	if end := s.ring.End(); to > end {
		to = end
	}
	if to < from {
		return nil
	}
	return s.ring.Range(from, to)
}

func (s *Session) Write(p []byte) error { return s.shell.Write(p) }

func (s *Session) Resize(rows, cols uint16) error { return s.shell.Resize(rows, cols) }

func (s *Session) Kill() { s.shell.Kill() }

// Pid is the child's pid, for display and for callers that resolve a project.
func (s *Session) Pid() int { return s.shell.Pid() }

func (s *Session) Close() { _ = s.shell.Close() }
