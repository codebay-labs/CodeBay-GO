//go:build !windows

package hostrouter

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
)

type askpassBroker struct {
	mu    sync.Mutex
	pw    map[string]string
	socks map[string]net.Listener
	paths map[string]string
}

func newAskpassBroker() *askpassBroker {
	return &askpassBroker{
		pw:    map[string]string{},
		socks: map[string]net.Listener{},
		paths: map[string]string{},
	}
}

func (b *askpassBroker) passwordFor(host string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pw[host]
}

func (b *askpassBroker) sockPath(host string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.socks[host] == nil {
		return ""
	}
	return b.paths[host]
}

func (b *askpassBroker) setPassword(host, pw string) {
	if pw == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pw[host] = pw
	if b.socks[host] != nil {
		return
	}
	path := filepath.Join(os.TempDir(), fmt.Sprintf("cb-d-pw-%d-%s", os.Getpid(), safeHost(host)))
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		delete(b.pw, host)
		return
	}
	_ = os.Chmod(path, 0o600)
	b.socks[host] = ln
	b.paths[host] = path
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			b.mu.Lock()
			current := b.pw[host]
			b.mu.Unlock()
			_, _ = conn.Write([]byte(current + "\n"))
			_ = conn.Close()
		}
	}()
}

func (b *askpassBroker) clearPassword(host string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pw, host)
	if ln := b.socks[host]; ln != nil {
		_ = ln.Close()
		delete(b.socks, host)
	}
	if path := b.paths[host]; path != "" {
		_ = os.Remove(path)
		delete(b.paths, host)
	}
}

func (b *askpassBroker) preload(host string) {
	if b.passwordFor(host) != "" {
		return
	}
	if pw := loadKeychainPassword(host); pw != "" {
		b.setPassword(host, pw)
	}
}

func (b *askpassBroker) batchMode(host string) []string {
	if b.passwordFor(host) != "" {
		return nil
	}
	return []string{"-o", "BatchMode=yes"}
}

func (b *askpassBroker) applyEnv(cmd *exec.Cmd, host string) {
	sock := b.sockPath(host)
	if sock == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd.Env = append(os.Environ(),
		"SSH_ASKPASS="+exe,
		"SSH_ASKPASS_REQUIRE=force",
		"CODEBAY_SSH_ASKPASS_SOCK="+sock,
	)
}

func (b *askpassBroker) closeAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for host, ln := range b.socks {
		_ = ln.Close()
		delete(b.socks, host)
	}
	for host, path := range b.paths {
		_ = os.Remove(path)
		delete(b.paths, host)
	}
	clear(b.pw)
}

// RunAskpass is the binary's askpass mode, branched in main before any window
// setup: ssh execs the binary with no tty and reads one password off stdout.
func RunAskpass(sock string) {
	if err := askpassReply(sock, os.Stdout); err != nil {
		os.Exit(1)
	}
}

// askpassReply fetches one password from the daemon's askpass broker socket.
func askpassReply(sock string, w io.Writer) error {
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = io.Copy(w, conn)
	return err
}

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}
