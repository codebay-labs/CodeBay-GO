// Package pty starts one child on a pseudo-terminal and owns the OS handles
// behind it.
package pty

import "errors"

// ErrUnsupported is returned by Start on a platform with no PTY backend, so a
// caller fails loudly instead of running with a half-working terminal.
var ErrUnsupported = errors.New("pty: unsupported on this platform")

// Spec is everything needed to start one session.
type Spec struct {
	Argv []string
	Env  []string
	Cwd  string
	Rows uint16
	Cols uint16
}

// Session owns one pty master and the child behind it.
type Session interface {
	Read(p []byte) (int, error)
	Write(p []byte) error
	Resize(rows, cols uint16) error
	// Kill signals the whole process group: an agent spawns children, and
	// killing only the leader leaves them running.
	Kill()
	// Wait blocks until the child is reaped and reports its exit code and
	// signal; a signaled exit reports code -1.
	Wait() (code int32, signal int)
	Close() error
	Pid() int
}
