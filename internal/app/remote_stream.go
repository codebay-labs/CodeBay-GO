package app

import (
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"time"
)

// stdioConn turns one long-lived ssh exec channel into a net.Conn. The remote
// process proxies the daemon socket over its stdin and stdout, so frames stream
// as they are produced instead of being polled in 250ms rounds.
type stdioConn struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  io.ReadCloser
	diag *stderrTail

	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}

	mu      sync.Mutex
	waitErr error
}

var _ net.Conn = (*stdioConn)(nil)

// newRemoteStdioConn opens the persistent exec channel to the server daemon.
func newRemoteStdioConn(host string) (net.Conn, error) {
	cmd := exec.Command("ssh", append(sshArgs(host), remoteStdioScript)...)
	sshAskpassEnv(cmd, host)
	return startStdioConn(cmd)
}

// remoteStdioScript hands the ssh channel to the daemon's stdio proxy, which
// speaks the same frames as the unix socket for as long as ssh stays open.
const remoteStdioScript = remoteEnvPrefix + `exec "$HOME/.codebay/codebay-go" --daemon-stdio`

// startStdioConn starts cmd and joins its stdin/stdout into a net.Conn. The
// command is deliberately not tied to a context: the connection outlives the
// bootstrap that opened it.
func startStdioConn(cmd *exec.Cmd) (*stdioConn, error) {
	label := "daemon stdio"
	if len(cmd.Args) > 0 {
		label = cmd.Args[0]
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%s stdin: %w", label, err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, fmt.Errorf("%s stdout: %w", label, err)
	}
	diag := &stderrTail{limit: 8 << 10}
	cmd.Stderr = diag
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, fmt.Errorf("start %s: %w", label, err)
	}
	c := &stdioConn{cmd: cmd, in: in, out: out, diag: diag, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		c.mu.Lock()
		c.waitErr = err
		c.mu.Unlock()
		close(c.done)
	}()
	return c, nil
}

// Read streams bytes the remote daemon wrote. When ssh exits, its error and
// stderr are attached so a failed handshake says why.
func (c *stdioConn) Read(p []byte) (int, error) {
	n, err := c.out.Read(p)
	if err == nil {
		return n, nil
	}
	if waitErr := c.waitError(); waitErr != nil {
		if detail := c.diag.String(); detail != "" {
			return n, fmt.Errorf("%w: %s", waitErr, detail)
		}
		return n, waitErr
	}
	return n, err
}

func (c *stdioConn) Write(p []byte) (int, error) {
	select {
	case <-c.done:
		return 0, c.failure()
	default:
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.in.Write(p)
}

// Close ends the channel: closing stdin lets the remote proxy exit, and killing
// ssh releases the channel even if the proxy is stuck.
func (c *stdioConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		_ = c.out.Close()
		err = c.in.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
	})
	return err
}

// Diagnose returns the tail of ssh's stderr for connection failure messages.
func (c *stdioConn) Diagnose() string {
	if c == nil || c.diag == nil {
		return ""
	}
	return c.diag.String()
}

func (c *stdioConn) waitError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waitErr
}

func (c *stdioConn) failure() error {
	if err := c.waitError(); err != nil {
		return err
	}
	return net.ErrClosed
}

func (c *stdioConn) LocalAddr() net.Addr              { return sshAddr{} }
func (c *stdioConn) RemoteAddr() net.Addr             { return sshAddr{} }
func (c *stdioConn) SetDeadline(time.Time) error      { return nil }
func (c *stdioConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stdioConn) SetWriteDeadline(time.Time) error { return nil }

// stderrTail keeps the last limit bytes written to it. Language and ssh
// processes can be chatty; only the end explains why they died.
type stderrTail struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (s *stderrTail) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	if len(s.buf) > s.limit {
		s.buf = append(s.buf[:0], s.buf[len(s.buf)-s.limit:]...)
	}
	return len(p), nil
}

func (s *stderrTail) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.buf)
}
