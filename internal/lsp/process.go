package lsp

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Start launches a language server process and connects a Client to its
// stdin/stdout. The process is killed when the client closes.
func Start(command string, args []string, dir string) (*Client, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	if os.Getenv("GOTOOLCHAIN") == "" {
		// A go.mod that asks for a newer Go than the one on PATH is unreadable
		// to `go list` unless the toolchain may switch, and gopls asks it for
		// the package metadata every definition and hover needs.
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=auto")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: %s stdin: %w", command, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: %s stdout: %w", command, err)
	}
	stderr := &stderrBuffer{}
	cmd.Stderr = stderr
	setupProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("lsp: start %s: %w", command, err)
	}
	client := New(&procConn{out: stdout, in: stdin})
	client.cmd = cmd
	client.stderr = stderr
	go func() {
		err := cmd.Wait()
		client.processExit(err)
	}()
	return client, nil
}

// procConn joins a child's stdout and stdin into one stream. Reads come from
// stdout, writes go to stdin.
type procConn struct {
	out io.ReadCloser
	in  io.WriteCloser
}

func (p *procConn) Read(b []byte) (int, error)  { return p.out.Read(b) }
func (p *procConn) Write(b []byte) (int, error) { return p.in.Write(b) }

func (p *procConn) Close() error {
	err := p.in.Close()
	if closeErr := p.out.Close(); err == nil {
		err = closeErr
	}
	return err
}

// processExit records why the server died.
func (c *Client) processExit(err error) {
	if err == nil {
		c.fail(io.EOF)
		return
	}
	if c.Err() == nil {
		detail := c.Stderr()
		if detail != "" {
			c.fail(fmt.Errorf("language server exited: %v: %s", err, detail))
		} else {
			c.fail(fmt.Errorf("language server exited: %w", err))
		}
		return
	}
	c.fail(io.EOF)
}
