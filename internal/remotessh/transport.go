package remotessh

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

const (
	defaultConnectSeconds = 60
	connectTimeoutMin     = 5
	connectTimeoutMax     = 600
	longProbeTimeout      = 4 * time.Second
	sshDoneMarker         = "CODEBAY_SSH_DONE"
	remoteEnvPrefix       = `CODEBAY_DATA_DIR="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" `
	remoteStdioScript     = remoteEnvPrefix + `exec "$HOME/.codebay/codebay-go" --daemon-stdio`
)

type sshConfig struct {
	hostKeyPolicy  string
	connectTimeout time.Duration
}

func readSSHConfig(store *settings.Store) sshConfig {
	cfg := sshConfig{
		hostKeyPolicy:  "accept-new",
		connectTimeout: defaultConnectSeconds * time.Second,
	}
	if store == nil {
		return cfg
	}
	doc, err := store.Load()
	if err != nil || doc.Values == nil {
		return cfg
	}
	remoteMap, _ := doc.Values["remote"].(map[string]any)
	if remoteMap == nil {
		return cfg
	}
	if pol, ok := remoteMap["hostKeyPolicy"].(string); ok {
		switch pol {
		case "yes", "ask", "accept-new":
			cfg.hostKeyPolicy = pol
		}
	}
	var secs int
	switch v := remoteMap["connectTimeoutSeconds"].(type) {
	case float64:
		secs = int(v)
	case int:
		secs = v
	}
	if secs > 0 {
		if secs < connectTimeoutMin {
			secs = connectTimeoutMin
		} else if secs > connectTimeoutMax {
			secs = connectTimeoutMax
		}
		cfg.connectTimeout = time.Duration(secs) * time.Second
	}
	return cfg
}

func safeHost(host string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, host)
}

func sshControlPath(host string) string {
	return filepath.Join(os.TempDir(), "cb-d-ssh-"+safeHost(host))
}

func sshConnectTimeoutSeconds(cfg sshConfig) string {
	secs := int(cfg.connectTimeout / time.Second)
	if secs <= 0 {
		secs = defaultConnectSeconds
	}
	return strconv.Itoa(secs)
}

func sshNeedsPassword(detail string) bool {
	if strings.Contains(detail, "ssh_askpass:") || !strings.Contains(detail, "Permission denied") {
		return false
	}
	lower := strings.ToLower(detail)
	return strings.Contains(lower, "password") || strings.Contains(lower, "please try again")
}

func remoteWSPort(uid int) int {
	if uid < 0 {
		uid = -uid
	}
	return 30000 + uid%20000
}

func remoteStartScript(wsPort int) string {
	cmd := fmt.Sprintf(`CODEBAY_WS_ADDR=127.0.0.1:%d CODEBAY_DATA_DIR="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" "$HOME/.codebay/codebay-go" --daemon >>"$HOME/.codebay/daemon.log" 2>&1`, wsPort)
	return fmt.Sprintf(`mkdir -p "$HOME/.codebay"; c='%s'; if tmux ls >/dev/null 2>&1; then pgrep -u "$(id -u)" -f "$HOME/.codebay/[c]odebay-go --daemon" >/dev/null 2>&1 || { tmux kill-session -t codebay-daemon 2>/dev/null; tmux new-session -d -s codebay-daemon "$c" 2>/dev/null; }; else setsid nohup sh -c "$c" </dev/null & fi; echo STARTED`, cmd)
}

func remoteDaemonRestartScript(wsPort int) string {
	port := fmt.Sprintf("CODEBAY_WS_ADDR=127.0.0.1:%d", wsPort)
	return fmt.Sprintf(`k=""; for p in $(pgrep -u "$(id -u)" -f '[c]odebay-go --daemon($| )'); do e=$(tr '\0' '\n' </proc/$p/environ); printf '%%s\n' "$e" | grep -qE "(XDG_DATA_HOME|CODEBAY_DATA_DIR)=$HOME/.codebay/data" || continue; printf '%%s\n' "$e" | grep -qx '%s' && continue; k="$k $p"; kill $p 2>/dev/null; done; a=""; for i in $(seq 50); do a=""; for p in $k; do kill -0 $p 2>/dev/null && a="$a $p"; done; [ -z "$a" ] && break; sleep .1; done; [ -n "$a" ] && kill -9 $a 2>/dev/null; if [ -n "$k" ]; then echo "RESTARTED:$k"; else echo CURRENT; fi`, port)
}

func linuxArchFromUname(out string) string {
	if strings.Contains(out, "aarch64") || strings.Contains(out, "arm64") {
		return "arm64"
	}
	return "amd64"
}

func remoteDaemonResourceName(arch string) string {
	if arch == "arm64" {
		return "codebay-linux-arm64"
	}
	return "codebay-linux"
}

func remoteDaemonXZ(arch string) string {
	name := remoteDaemonResourceName(arch) + ".xz"
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "..", "Resources", name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, rel := range []string{"resources/" + name, "../../resources/" + name} {
		if _, err := os.Stat(rel); err == nil {
			return rel
		}
	}
	return ""
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func truncateTail(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	return s[len(s)-limit:]
}

func (b *Bridge) sshArgs(dest string, cfg sshConfig) []string {
	args := append(b.askpass.batchMode(dest),
		"-o", "StrictHostKeyChecking="+cfg.hostKeyPolicy,
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(cfg),
		"-o", "ServerAliveInterval=30",
		"-o", "Compression=yes",
		"-o", "ControlMaster=no",
		"-o", "ControlPath="+sshControlPath(dest),
	)
	h, port := launch.SplitSSHPort(dest)
	if port != "" {
		args = append(args, "-p", port)
	}
	return append(args, h)
}

func (b *Bridge) sshForwardArgs(host string, localPort, wsPort int, cfg sshConfig) []string {
	args := b.sshArgs(host, cfg)
	dest := args[len(args)-1]
	out := make([]string, 0, len(args)+8)
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-o" && i+1 < len(args)-1 && strings.HasPrefix(args[i+1], "ControlPath=") {
			i++
			continue
		}
		out = append(out, args[i])
	}
	out = append(out,
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ControlPath=none",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-N",
		"-L", fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, wsPort),
		dest,
	)
	return out
}

func sshMasterAlive(ctx context.Context, path, host string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	check := exec.CommandContext(probeCtx, "ssh", "-o", "ControlPath="+path, "-O", "check", host)
	check.Stdout, check.Stderr = nil, nil
	return check.Run() == nil
}

func (b *Bridge) ensureSSHMaster(ctx context.Context, host string, cfg sshConfig) error {
	b.sshMasterMu.Lock()
	defer b.sshMasterMu.Unlock()

	path := sshControlPath(host)
	h, port := launch.SplitSSHPort(host)
	if sshMasterAlive(ctx, path, h) {
		return nil
	}
	_ = os.Remove(path)
	args := append(b.askpass.batchMode(host),
		"-o", "StrictHostKeyChecking="+cfg.hostKeyPolicy,
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(cfg),
		"-o", "ControlMaster=yes",
		"-o", "ControlPath="+path,
		"-o", "ControlPersist=600",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-N", "-f",
	)
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, h)
	cmd := exec.Command("ssh", args...)
	b.askpass.applyEnv(cmd, host)
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devnull.Close()
	diag, diagPath := sshDiagnostics()
	defer diag.Close()
	if diagPath != "" {
		defer os.Remove(diagPath)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, diag
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("SSH master failed%s", sshDiagnosticsHint(diagPath))
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("SSH master failed%s", sshDiagnosticsHint(diagPath))
	}
	wait := cfg.connectTimeout
	if wait > 25*time.Second {
		wait = 25 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		if sshMasterAlive(ctx, path, h) {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("SSH master timed out%s", sshDiagnosticsHint(diagPath))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func sshDiagnostics() (*os.File, string) {
	f, err := os.CreateTemp("", "cb-d-ssh-diag-")
	if err != nil {
		devnull, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
		return devnull, ""
	}
	return f, f.Name()
}

func sshDiagnosticsHint(path string) string {
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	_ = os.Remove(path)
	if err != nil {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(string(raw), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return ": " + strings.Join(lines, " ")
}

func (b *Bridge) sshOutputRetry(ctx context.Context, host string, cfg sshConfig, script string) (string, error) {
	var out string
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		out, err = b.sshOutput(attemptCtx, host, cfg, script)
		cancel()
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return out, err
}

func (b *Bridge) sshOutput(ctx context.Context, host string, cfg sshConfig, script string) (string, error) {
	out, err := b.sshOutputUntil(ctx, host, cfg, script+"\necho "+sshDoneMarker, sshDoneMarker)
	if i := strings.Index(out, sshDoneMarker); i >= 0 {
		out = out[:i]
	}
	return out, err
}

func (b *Bridge) sshOutputUntil(ctx context.Context, host string, cfg sshConfig, script, marker string) (string, error) {
	f, err := os.CreateTemp("", "cb-d-ssh-out-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.CommandContext(ctx, "ssh", append(b.sshArgs(host, cfg), script)...)
	b.askpass.applyEnv(cmd, host)
	cmd.Stdout = f
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	read := func() (string, bool) {
		raw, readErr := os.ReadFile(f.Name())
		if readErr != nil {
			return "", false
		}
		out := string(raw)
		return out, strings.Contains(out, marker)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case waitErr := <-done:
			out, found := read()
			if found {
				return out, nil
			}
			if waitErr != nil {
				return out, waitErr
			}
			return out, fmt.Errorf("ssh: marker %q missing", marker)
		case <-ticker.C:
			if out, found := read(); found {
				_ = cmd.Process.Kill()
				<-done
				return out, nil
			}
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			<-done
			out, found := read()
			if found {
				return out, nil
			}
			return out, ctx.Err()
		}
	}
}

func (b *Bridge) remoteFileSHA(ctx context.Context, target string, cfg sshConfig, path string) (string, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	script := fmt.Sprintf("if [ -f %s ]; then sha256sum %s | cut -d' ' -f1; else echo MISSING; fi; echo CODEBAY_SHA_DONE", path, path)
	out, err := b.sshOutputUntil(checkCtx, target, cfg, script, "CODEBAY_SHA_DONE")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if len(line) == 64 && strings.Trim(line, "0123456789abcdef") == "" {
			return line, nil
		}
	}
	return "", nil
}

func (b *Bridge) scpRemoteFile(ctx context.Context, target string, cfg sshConfig, local, remote string) error {
	host, port := launch.SplitSSHPort(target)
	args := append(b.askpass.batchMode(target),
		"-O", "-q",
		"-o", "StrictHostKeyChecking="+cfg.hostKeyPolicy,
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(cfg),
		"-o", "ControlPath=none",
	)
	if port != "" {
		args = append(args, "-P", port)
	}
	args = append(args, local, host+":"+shellQuote(remote))
	f, err := os.CreateTemp("", "cb-d-scp-err-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.CommandContext(ctx, "scp", args...)
	b.askpass.applyEnv(cmd, target)
	setProcessGroup(cmd)
	cmd.Stderr = f
	runErr := cmd.Run()
	killProcessGroup(cmd)
	if runErr != nil {
		if raw, _ := os.ReadFile(f.Name()); len(raw) > 0 {
			return fmt.Errorf("scp: %w: %s", runErr, truncateTail(string(raw), 300))
		}
		return fmt.Errorf("scp: %w", runErr)
	}
	return nil
}

func (b *Bridge) installRemoteDaemonIfMissing(ctx context.Context, host string, cfg sshConfig) error {
	check, err := b.sshOutputRetry(ctx, host, cfg, `if [ -x "$HOME/.codebay/codebay-go" ]; then echo OK; else echo MISSING; fi`)
	if err != nil {
		return err
	}
	if strings.Contains(check, "OK") {
		return nil
	}
	archOut, err := b.sshOutputRetry(ctx, host, cfg, "uname -m")
	if err != nil {
		return err
	}
	arch := linuxArchFromUname(archOut)
	pkg := remoteDaemonXZ(arch)
	if pkg == "" {
		return fmt.Errorf("missing bundled linux daemon (%s) on local host; open CodeBay window to install it on %s", remoteDaemonResourceName(arch), host)
	}
	data, err := os.ReadFile(pkg)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	const tmp = "/tmp/codebay-install.xz"
	if remote, err := b.remoteFileSHA(ctx, host, cfg, tmp); err != nil || remote != sum {
		var lastErr error
		for range 2 {
			uploadCtx, uploadCancel := context.WithTimeout(ctx, 5*time.Minute)
			scpErr := b.scpRemoteFile(uploadCtx, host, cfg, pkg, tmp)
			uploadCancel()
			if scpErr == nil {
				lastErr = nil
				break
			}
			if remote, hashErr := b.remoteFileSHA(ctx, host, cfg, tmp); hashErr == nil && remote == sum {
				lastErr = nil
				break
			}
			lastErr = scpErr
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if lastErr != nil {
			return fmt.Errorf("upload remote daemon failed: %w", lastErr)
		}
	}
	installCtx, installCancel := context.WithTimeout(ctx, 2*time.Minute)
	out, err := b.sshOutputUntil(installCtx, host, cfg, `mkdir -p "$HOME/.codebay"; xz -dc /tmp/codebay-install.xz > "$HOME/.codebay/codebay-go.new" && chmod +x "$HOME/.codebay/codebay-go.new" && mv -f "$HOME/.codebay/codebay-go.new" "$HOME/.codebay/codebay-go" && rm -f /tmp/codebay-install.xz && echo INSTALLED`, "INSTALLED")
	installCancel()
	if err != nil || !strings.Contains(out, "INSTALLED") {
		return fmt.Errorf("install remote daemon failed: %v (out=%q)", err, out)
	}
	return nil
}

func freeLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

type sshForward struct {
	addr  string
	token string
	cmd   *exec.Cmd
	diag  *stderrTail
	done  chan struct{}

	mu      sync.Mutex
	waitErr error
}

func (f *sshForward) dial() (net.Conn, error) {
	return ipc.DialWebSocket(f.addr, f.token)
}

func (f *sshForward) Close() error {
	if f == nil || f.cmd == nil || f.cmd.Process == nil {
		return nil
	}
	return f.cmd.Process.Kill()
}

func (f *sshForward) failure() error {
	select {
	case <-f.done:
		f.mu.Lock()
		err := f.waitErr
		f.mu.Unlock()
		detail := strings.TrimSpace(f.diag.String())
		if err != nil && detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
		if err != nil {
			return err
		}
		if detail != "" {
			return fmt.Errorf("ssh forward exited: %s", detail)
		}
		return fmt.Errorf("ssh forward exited")
	default:
		return nil
	}
}

func (b *Bridge) startRemoteForward(ctx context.Context, host string, wsPort int, token string, cfg sshConfig) (*sshForward, error) {
	localPort, err := freeLocalPort()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("ssh", b.sshForwardArgs(host, localPort, wsPort, cfg)...)
	b.askpass.applyEnv(cmd, host)
	diag := &stderrTail{limit: 8 << 10}
	cmd.Stderr = diag
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer devnull.Close()
	cmd.Stdin, cmd.Stdout = devnull, devnull
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ssh forward: %w", err)
	}
	f := &sshForward{
		addr:  fmt.Sprintf("127.0.0.1:%d", localPort),
		token: token,
		cmd:   cmd,
		diag:  diag,
		done:  make(chan struct{}),
	}
	go func() {
		err := cmd.Wait()
		f.mu.Lock()
		f.waitErr = err
		f.mu.Unlock()
		close(f.done)
	}()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		select {
		case <-f.done:
			_ = f.Close()
			return nil, f.failure()
		case <-ctx.Done():
			_ = f.Close()
			if last != nil {
				return nil, fmt.Errorf("%w (%v)", ctx.Err(), last)
			}
			return nil, ctx.Err()
		case <-ticker.C:
			conn, err := f.dial()
			if err == nil {
				_ = conn.Close()
				return f, nil
			}
			last = err
		}
	}
}

func (b *Bridge) remoteRPCToken(ctx context.Context, host string, cfg sshConfig) (string, error) {
	deadline := time.Now().Add(8 * time.Second)
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		out, err := b.sshOutput(attemptCtx, host, cfg, `cat "$HOME/.codebay/data/codebay-go/rpc-token" 2>/dev/null`)
		cancel()
		if token := strings.TrimSpace(out); err == nil && token != "" {
			return token, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if err != nil {
				return "", err
			}
			return "", fmt.Errorf("remote rpc-token is empty")
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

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

func (b *Bridge) newRemoteStdioConn(host string, cfg sshConfig) (net.Conn, error) {
	cmd := exec.Command("ssh", append(b.sshArgs(host, cfg), remoteStdioScript)...)
	b.askpass.applyEnv(cmd, host)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	diag := &stderrTail{limit: 8 << 10}
	cmd.Stderr = diag
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, err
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

func (c *stdioConn) Read(p []byte) (int, error) {
	n, err := c.out.Read(p)
	if err == nil {
		return n, nil
	}
	c.mu.Lock()
	waitErr := c.waitErr
	c.mu.Unlock()
	if waitErr != nil {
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
		c.mu.Lock()
		err := c.waitErr
		c.mu.Unlock()
		if err != nil {
			return 0, err
		}
		return 0, net.ErrClosed
	default:
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.in.Write(p)
}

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

type sshAddr struct{}

func (sshAddr) Network() string { return "ssh" }
func (sshAddr) String() string  { return "ssh" }

func (c *stdioConn) LocalAddr() net.Addr              { return sshAddr{} }
func (c *stdioConn) RemoteAddr() net.Addr             { return sshAddr{} }
func (c *stdioConn) SetDeadline(time.Time) error      { return nil }
func (c *stdioConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stdioConn) SetWriteDeadline(time.Time) error { return nil }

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

// connectHost establishes a headless SSH tunnel (or stdio fallback) to host's
// remote CodeBay daemon using SSH keys or the macOS Keychain password.
func (b *Bridge) connectHost(ctx context.Context, host string) (func() (*ipc.Client, error), func(), error) {
	cfg := readSSHConfig(b.opts.Settings)
	ctx, cancel := context.WithTimeout(ctx, cfg.connectTimeout)
	defer cancel()

	b.askpass.preload(host)
	if err := b.ensureSSHMaster(ctx, host, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			b.askpass.clearPassword(host)
			if pw := loadKeychainPassword(host); pw != "" {
				b.askpass.setPassword(host, pw)
				if retryErr := b.ensureSSHMaster(ctx, host, cfg); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
		}
		if err != nil {
			return nil, nil, err
		}
	}

	if err := b.installRemoteDaemonIfMissing(ctx, host, cfg); err != nil {
		return nil, nil, err
	}

	uidOut, uerr := b.sshOutputRetry(ctx, host, cfg, "id -u")
	if uerr == nil {
		if uid, perr := strconv.Atoi(strings.TrimSpace(uidOut)); perr == nil && uid >= 0 {
			wsPort := remoteWSPort(uid)
			_, _ = b.sshOutputRetry(ctx, host, cfg, remoteDaemonRestartScript(wsPort))
			_, _ = b.sshOutputRetry(ctx, host, cfg, remoteStartScript(wsPort))
			if token, terr := b.remoteRPCToken(ctx, host, cfg); terr == nil {
				if fwd, ferr := b.startRemoteForward(ctx, host, wsPort, token, cfg); ferr == nil {
					dial := func() (*ipc.Client, error) {
						conn, err := fwd.dial()
						if err != nil {
							return nil, err
						}
						return ipc.NewClient(conn), nil
					}
					probe, err := dial()
					if err == nil {
						if helloErr := probeHello(probe); helloErr == nil {
							probe.Close()
							cleanup := func() { _ = fwd.Close() }
							return dial, cleanup, nil
						}
						probe.Close()
					}
					_ = fwd.Close()
				}
			}
		}
	}

	dial := func() (*ipc.Client, error) {
		conn, err := b.newRemoteStdioConn(host, cfg)
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}
	probe, err := dial()
	if err != nil {
		return nil, nil, fmt.Errorf("connect remote %s over stdio: %w", host, err)
	}
	if err := probeHello(probe); err != nil {
		probe.Close()
		return nil, nil, fmt.Errorf("remote %s stdio handshake failed: %w", host, err)
	}
	probe.Close()
	return dial, nil, nil
}

func probeHello(c *ipc.Client) error {
	_, err := c.Call(ipc.Frame{
		Type:    ipc.TypeHello,
		Payload: []byte(fmt.Sprintf(`{"version":%d}`, ipc.ProtocolVersion)),
	}, func(t ipc.Type) bool {
		return t == ipc.TypeWelcome || t == ipc.TypeError
	})
	return err
}
