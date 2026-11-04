//go:build !windows

package pty

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	creackpty "github.com/creack/pty"
)

// killGrace is how long a child gets to exit on SIGTERM before SIGKILL.
const killGrace = 1500 * time.Millisecond

type unixSession struct {
	cmd  *exec.Cmd
	ptmx *os.File

	done   chan struct{}
	code   int32
	signal int
}

func Start(spec Spec) (Session, error) {
	if len(spec.Argv) == 0 {
		return nil, errors.New("pty: empty argv")
	}
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = spec.Cwd
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	ptmx, err := creackpty.StartWithSize(cmd, &creackpty.Winsize{Rows: spec.Rows, Cols: spec.Cols})
	if err != nil {
		return nil, err
	}
	s := &unixSession{cmd: cmd, ptmx: ptmx, done: make(chan struct{})}
	go s.reap()
	return s, nil
}

// reap is the only caller of Wait: an exec.Cmd reaped twice panics.
func (s *unixSession) reap() {
	_ = s.cmd.Wait()
	if state := s.cmd.ProcessState; state != nil {
		if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			s.code, s.signal = -1, int(ws.Signal())
		} else {
			s.code = int32(state.ExitCode())
		}
	}
	close(s.done)
}

func (s *unixSession) Read(p []byte) (int, error) { return s.ptmx.Read(p) }

func (s *unixSession) Write(p []byte) error {
	_, err := s.ptmx.Write(p)
	return err
}

func (s *unixSession) Resize(rows, cols uint16) error {
	return creackpty.Setsize(s.ptmx, &creackpty.Winsize{Rows: rows, Cols: cols})
}

func (s *unixSession) Kill() {
	pid := s.cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	go func() {
		time.Sleep(killGrace)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}()
}

func (s *unixSession) Wait() (int32, int) {
	<-s.done
	return s.code, s.signal
}

func (s *unixSession) Close() error { return s.ptmx.Close() }

func (s *unixSession) Pid() int { return s.cmd.Process.Pid }
