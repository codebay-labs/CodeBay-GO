package lsp

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Start launches a language server process and connects a Client to its
// stdin/stdout. The process is killed when the client closes. extraEnv is the
// user's environment for this server, one KEY=VALUE per entry, laid over the
// process's own.
func Start(command string, args []string, dir string, extraEnv ...string) (*Client, error) {
	cmd := exec.Command(command, args...)
	cmd.Dir = dir
	env := os.Environ()
	if os.Getenv("GOTOOLCHAIN") == "" {
		// A go.mod that asks for a newer Go than the one on PATH is unreadable
		// to `go list` unless the toolchain may switch, and gopls asks it for
		// the package metadata every definition and hover needs.
		env = append(env, "GOTOOLCHAIN=auto")
	}
	cmd.Env = mergeEnv(env, extraEnv)
	return StartCommand(cmd)
}

// StartCommand starts a fully configured command and connects a Client to its
// stdio. It is how a remote language server runs: the command is ssh, and the
// server's stdin/stdout travel over that channel.
func StartCommand(cmd *exec.Cmd) (*Client, error) {
	label := "language server"
	if len(cmd.Args) > 0 {
		label = cmd.Args[0]
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: %s stdin: %w", label, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("lsp: %s stdout: %w", label, err)
	}
	stderr := &stderrBuffer{}
	cmd.Stderr = stderr
	setupProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("lsp: start %s: %w", label, err)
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

// mergeEnv lays extra over base, one line per name: a language that sets GOROOT
// replaces the one this app was started with rather than adding a second.
func mergeEnv(base, extra []string) []string {
	if len(extra) == 0 {
		return base
	}
	replaced := make(map[string]bool, len(extra))
	kept := make([]string, 0, len(base)+len(extra))
	for _, entry := range extra {
		if name, _, ok := strings.Cut(entry, "="); ok {
			replaced[strings.TrimSpace(name)] = true
		}
	}
	for _, entry := range base {
		name, _, ok := strings.Cut(entry, "=")
		if ok && replaced[strings.TrimSpace(name)] {
			continue
		}
		kept = append(kept, entry)
	}
	return append(kept, extra...)
}

// procConn joins a child's stdin and stdout into one stream. Reads come from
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
