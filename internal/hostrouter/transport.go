package hostrouter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

const (
	defaultConnectSeconds = 60
	connectTimeoutMin     = 5
	connectTimeoutMax     = 600
	sshDoneMarker         = "CODEBAY_SSH_DONE"
	remoteBin             = "$HOME/.codebay/codebay-go"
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
	return filepath.Join(os.TempDir(), "cb-d-ssh-"+safeHost(host)+"-"+shortHash(host))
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

// remoteDaemonSHA returns the expected sha256 of the decompressed remote
// daemon binary next to the running executable or bundled resources.
func remoteDaemonSHA(arch string) string {
	name := remoteDaemonResourceName(arch) + ".sha256"
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "..", "Resources", name))
	}
	candidates = append(candidates, "resources/"+name, "../../resources/"+name)
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		fields := strings.Fields(string(raw))
		if len(fields) > 0 && len(fields[0]) == 64 {
			return strings.ToLower(fields[0])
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

// remoteStartScript starts the remote daemon unless one is already running.
// It prints RUNNING when a matching daemon already exists and STARTED when it
// launched a new one.
func remoteStartScript() string {
	cmd := `CODEBAY_DATA_DIR="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" "$HOME/.codebay/codebay-go" --daemon >>"$HOME/.codebay/daemon.log" 2>&1`
	return fmt.Sprintf(`mkdir -p "$HOME/.codebay"; if pgrep -u "$(id -u)" -f "$HOME/.codebay/[c]odebay-go (--daemon|daemon)($| --socket( |$))" >/dev/null 2>&1; then echo RUNNING; exit 0; fi; c='%s'; if tmux ls >/dev/null 2>&1; then tmux kill-session -t codebay-daemon 2>/dev/null; tmux new-session -d -s codebay-daemon "$c" 2>/dev/null; else setsid nohup sh -c "$c" </dev/null & fi; echo STARTED`, cmd)
}

// remoteRestartScript kills every daemon using this data directory so the
// freshly synced binary is started on the next start call.
func remoteRestartScript() string {
	return `k=""; for p in $(pgrep -u "$(id -u)" -f '[c]odebay-go (--daemon|daemon)($| --socket( |$))'); do e=$(tr '\0' '\n' </proc/$p/environ 2>/dev/null); printf '%s\n' "$e" | grep -qE "(XDG_DATA_HOME|CODEBAY_DATA_DIR)=$HOME/.codebay/data" || continue; k="$k $p"; kill $p 2>/dev/null; done; a=""; for i in $(seq 50); do a=""; for p in $k; do kill -0 $p 2>/dev/null && a="$a $p"; done; [ -z "$a" ] && break; sleep .1; done; [ -n "$a" ] && kill -9 $a 2>/dev/null; if [ -n "$k" ]; then echo "RESTARTED:$k"; else echo CURRENT; fi`
}

func sshMasterAlive(ctx context.Context, path, host string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	check := exec.CommandContext(probeCtx, "ssh", "-o", "ControlPath="+path, "-O", "check", host)
	check.Stdout, check.Stderr = nil, nil
	return check.Run() == nil
}

func (r *Router) sshArgs(dest string, cfg sshConfig) []string {
	args := append(r.askpass.batchMode(dest),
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

func (r *Router) ensureSSHMaster(ctx context.Context, host string, cfg sshConfig) error {
	r.sshMutex.Lock()
	defer r.sshMutex.Unlock()

	path := sshControlPath(host)
	h, port := launch.SplitSSHPort(host)
	if sshMasterAlive(ctx, path, h) {
		return nil
	}
	_ = os.Remove(path)
	args := append(r.askpass.batchMode(host),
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
	cmd := exec.CommandContext(ctx, "ssh", args...)
	r.askpass.applyEnv(cmd, host)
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
		if ctx.Err() != nil {
			return fmt.Errorf("SSH master failed: %w%s", ctx.Err(), sshDiagnosticsHint(diagPath))
		}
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

func (r *Router) sshOutputRetry(ctx context.Context, host string, cfg sshConfig, script string) (string, error) {
	var out string
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		out, err = r.sshOutput(attemptCtx, host, cfg, script)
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

func (r *Router) sshOutput(ctx context.Context, host string, cfg sshConfig, script string) (string, error) {
	out, err := r.sshOutputUntil(ctx, host, cfg, script+"\necho "+sshDoneMarker, sshDoneMarker)
	if i := strings.Index(out, sshDoneMarker); i >= 0 {
		out = out[:i]
	}
	return out, err
}

func (r *Router) sshOutputUntil(ctx context.Context, host string, cfg sshConfig, script, marker string) (string, error) {
	f, err := os.CreateTemp("", "cb-d-ssh-out-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.CommandContext(ctx, "ssh", append(r.sshArgs(host, cfg), script)...)
	r.askpass.applyEnv(cmd, host)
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

func (r *Router) remoteFileSHA(ctx context.Context, target string, cfg sshConfig, path string) (string, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	script := fmt.Sprintf("if [ -f %s ]; then sha256sum %s | cut -d' ' -f1; else echo MISSING; fi; echo CODEBAY_SHA_DONE", path, path)
	out, err := r.sshOutputUntil(checkCtx, target, cfg, script, "CODEBAY_SHA_DONE")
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

func (r *Router) scpRemoteFile(ctx context.Context, target string, cfg sshConfig, local, remote string) error {
	host, port := launch.SplitSSHPort(target)
	args := append(r.askpass.batchMode(target),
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
	r.askpass.applyEnv(cmd, target)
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

// ensureRemoteDaemonBinary checks the remote binary against the bundled
// sha256 and uploads/installs it when missing or outdated. report may be nil.
func (r *Router) ensureRemoteDaemonBinary(ctx context.Context, host string, cfg sshConfig, attempt uint64, report func(frac float64, step string)) (arch string, installed bool, err error) {
	if report == nil {
		report = func(float64, string) {}
	}
	archOut, err := r.sshOutputRetry(ctx, host, cfg, "uname -m")
	if err != nil {
		return "", false, fmt.Errorf("probe remote architecture on %s: %w", host, err)
	}
	arch = linuxArchFromUname(archOut)
	expected := remoteDaemonSHA(arch)
	const remotePath = `"$HOME/.codebay/codebay-go"`
	remoteSHA, err := r.remoteFileSHA(ctx, host, cfg, remotePath)
	if err != nil {
		return "", false, fmt.Errorf("check remote daemon on %s: %w", host, err)
	}
	if expected != "" {
		if remoteSHA == expected {
			return arch, false, nil
		}
	} else if remoteSHA != "" {
		// Without a bundled checksum we can only verify that the binary exists.
		return arch, false, nil
	}
	if remoteSHA == "" {
		check, cerr := r.sshOutputRetry(ctx, host, cfg, `if [ -x "$HOME/.codebay/codebay-go" ]; then echo OK; else echo MISSING; fi`)
		if cerr == nil && strings.Contains(check, "OK") && expected == "" {
			return arch, false, nil
		}
	}
	pkg := remoteDaemonXZ(arch)
	if pkg == "" {
		return "", false, fmt.Errorf("missing bundled linux daemon component (%s) on local host; cannot install it on %s", remoteDaemonResourceName(arch), host)
	}
	data, err := os.ReadFile(pkg)
	if err != nil {
		return "", false, fmt.Errorf("read bundled remote daemon: %w", err)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	const tmp = "/tmp/codebay-install.xz"
	if remote, hashErr := r.remoteFileSHA(ctx, host, cfg, tmp); hashErr != nil || remote != sum {
		var lastErr error
		for range 2 {
			uploadCtx, uploadCancel := context.WithTimeout(ctx, 5*time.Minute)
			scpErr := r.scpRemoteFile(uploadCtx, host, cfg, pkg, tmp)
			uploadCancel()
			if scpErr == nil {
				lastErr = nil
				break
			}
			if remote, hashErr := r.remoteFileSHA(ctx, host, cfg, tmp); hashErr == nil && remote == sum {
				lastErr = nil
				break
			}
			lastErr = scpErr
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if lastErr != nil {
			return "", false, fmt.Errorf("upload remote daemon to %s failed: %w", host, lastErr)
		}
	}
	report(0.6, "installing")
	installCtx, installCancel := context.WithTimeout(ctx, 2*time.Minute)
	out, err := r.sshOutputUntil(installCtx, host, cfg, `mkdir -p "$HOME/.codebay"; xz -dc /tmp/codebay-install.xz > "$HOME/.codebay/codebay-go.new" && chmod +x "$HOME/.codebay/codebay-go.new" && mv -f "$HOME/.codebay/codebay-go.new" "$HOME/.codebay/codebay-go" && rm -f /tmp/codebay-install.xz && echo INSTALLED`, "INSTALLED")
	installCancel()
	if err != nil || !strings.Contains(out, "INSTALLED") {
		return "", false, fmt.Errorf("install remote daemon on %s failed: %v (out=%q)", host, err, out)
	}
	r.appendLog(host, attempt, "installed remote daemon on %s (%s)", host, arch)
	return arch, true, nil
}

// requiredRemoteMethods lists the remote methods the current local daemon
// depends on. A remote daemon missing any of them must be upgraded/restarted.
var requiredRemoteMethods = []string{
	protocol.MethodAgentStart,
	protocol.MethodAgentPrompt,
	protocol.MethodAgentQueue,
	protocol.MethodAgentSteer,
	protocol.MethodAgentElicit,
	protocol.MethodAgentStderr,
	protocol.MethodAgentRevert,
	protocol.MethodAgentTurnDiff,
	protocol.MethodAgentPendingPerm,
	protocol.MethodAgentClose,
	protocol.MethodAgentCancel,
	protocol.MethodAgentApprove,
	protocol.MethodAgentSetPolicies,
	channelmcp.Method,
	protocol.MethodAgentsResolve,
	protocol.MethodFilesListDir,
	protocol.MethodFilesStat,
	protocol.MethodFilesRemove,
	protocol.MethodFilesRename,
	protocol.MethodFilesMkdir,
	protocol.MethodFilesCopy,
	protocol.MethodFilesPreview,
	protocol.MethodQuotaSnapshot,
	protocol.MethodQuotaTest,
	protocol.MethodSettingsGet,
	protocol.MethodWorkspacesList,
	protocol.MethodWorkspacesCreate,
	"workspaces.remove.plan",
	"git.plan.apply",
	protocol.MethodSnapshotCapture,
	protocol.MethodSnapshotRevert,
	protocol.MethodSnapshotDiff,
}

func describeStale(desc protocol.DescribeResult, arch string) bool {
	have := make(map[string]bool, len(desc.Methods))
	for _, m := range desc.Methods {
		have[m] = true
	}
	for _, m := range requiredRemoteMethods {
		if !have[m] {
			return true
		}
	}
	if expected := remoteDaemonSHA(arch); expected != "" && desc.Build != expected {
		return true
	}
	return false
}

func clientRPC(ctx context.Context, c *ipc.Client, method string, params any, out any) error {
	req := struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params,omitempty"`
	}{ID: "hr-1", Method: method, Params: params}
	body, err := jsonMarshal(req)
	if err != nil {
		return err
	}
	frames, err := c.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: body}, func(t ipc.Type) bool {
		return t == ipc.TypeRPC || t == ipc.TypeError
	})
	if err != nil {
		return err
	}
	if len(frames) == 0 {
		return errors.New("remote daemon answered nothing")
	}
	last := frames[len(frames)-1]
	if last.Type == ipc.TypeError {
		return fmt.Errorf("remote daemon: %s", string(last.Payload))
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := jsonUnmarshal(last.Payload, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
		return jsonUnmarshal(resp.Result, out)
	}
	return nil
}

// ensureRemoteDaemonRunning makes sure the remote daemon answers over stdio
// with a compatible build, starting or restarting it when necessary.
func (r *Router) ensureRemoteDaemonRunning(ctx context.Context, host string, cfg sshConfig, arch string, attempt uint64) error {
	dial := func() (*ipc.Client, error) {
		conn, err := r.newRemoteStdioConn(host, cfg)
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}
	try := func() (stale bool, err error) {
		c, err := dial()
		if err != nil {
			return false, err
		}
		defer c.Close()
		if err := c.ProbeHello(ctx); err != nil {
			return false, err
		}
		var desc protocol.DescribeResult
		if err := clientRPC(ctx, c, protocol.MethodDaemonDescribe, nil, &desc); err != nil {
			var pe *protocol.Error
			if errors.As(err, &pe) && pe.Code == protocol.CodeMethodNotFound {
				return true, nil
			}
			return false, err
		}
		return describeStale(desc, arch), nil
	}
	stale, err := try()
	if err == nil && !stale {
		return nil
	}
	if err == nil && stale {
		r.appendLog(host, attempt, "restarting outdated remote daemon on %s", host)
		_, _ = r.sshOutputRetry(ctx, host, cfg, remoteRestartScript())
	} else {
		out, startErr := r.sshOutputRetry(ctx, host, cfg, remoteStartScript())
		if startErr == nil && strings.Contains(out, "RUNNING") {
			// The daemon process exists but does not answer stdio: restart it.
			_, _ = r.sshOutputRetry(ctx, host, cfg, remoteRestartScript())
		}
	}
	_, _ = r.sshOutputRetry(ctx, host, cfg, remoteStartScript())
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for {
		stale, err := try()
		if err == nil && !stale {
			return nil
		}
		lastErr = err
		if stale && err == nil {
			lastErr = fmt.Errorf("remote daemon on %s is outdated", host)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return fmt.Errorf("remote daemon on %s did not become ready over stdio: %w", host, lastErr)
			}
			return fmt.Errorf("remote daemon on %s is outdated and could not be restarted", host)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// connectHost establishes the SSH master, ensures the remote daemon binary and
// service, and verifies a stdio IPC handshake. The returned dial closure opens
// additional stdio connections over the same SSH master.
func (r *Router) connectHost(ctx context.Context, host string, attempt uint64, report func(frac float64, step string)) (func() (*ipc.Client, error), func(), error) {
	cfg := readSSHConfig(r.opts.Settings)
	r.askpass.preload(host)
	report(0.1, "ssh")
	r.appendLog(host, attempt, "opening SSH connection to %s", host)
	if err := r.ensureSSHMaster(ctx, host, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			r.askpass.clearPassword(host)
			if pw := loadKeychainPassword(host); pw != "" {
				r.askpass.setPassword(host, pw)
				if retryErr := r.ensureSSHMaster(ctx, host, cfg); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
		}
		if err != nil {
			if sshNeedsPassword(err.Error()) {
				r.askpass.clearPassword(host)
				return nil, nil, fmt.Errorf("%w: %v", ErrPasswordRequired, err)
			}
			return nil, nil, err
		}
	}
	report(0.15, "ssh")
	report(0.3, "checking")
	arch, _, err := r.ensureRemoteDaemonBinary(ctx, host, cfg, attempt, report)
	if err != nil {
		return nil, nil, err
	}
	if home, herr := r.sshOutputRetry(ctx, host, cfg, `printf '%s\n' "$HOME"`); herr == nil {
		r.setHostHome(host, strings.TrimSpace(home))
	} else {
		r.appendLog(host, attempt, "read home directory: %v", herr)
	}
	report(0.7, "starting")
	if err := r.ensureRemoteDaemonRunning(ctx, host, cfg, arch, attempt); err != nil {
		return nil, nil, err
	}
	report(0.85, "connecting")
	dial := func() (*ipc.Client, error) {
		conn, err := r.newRemoteStdioConn(host, cfg)
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}
	probe, err := dial()
	if err != nil {
		return nil, nil, fmt.Errorf("connect remote %s over stdio: %w", host, err)
	}
	if err := probe.ProbeHello(ctx); err != nil {
		probe.Close()
		return nil, nil, fmt.Errorf("remote %s stdio handshake failed: %w", host, err)
	}
	probe.Close()
	return dial, nil, nil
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

func (r *Router) newRemoteStdioConn(host string, cfg sshConfig) (net.Conn, error) {
	cmd := exec.Command("ssh", append(r.sshArgs(host, cfg), remoteStdioScript)...)
	r.askpass.applyEnv(cmd, host)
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

// EnsureRemoteDaemon makes sure the remote daemon binary next to the user's
// home directory matches this build. It returns the remote binary path and its
// architecture ("amd64" or "arm64").
func (r *Router) EnsureRemoteDaemon(ctx context.Context, host string) (binPath string, arch string, err error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return "", "", err
	}
	cfg := readSSHConfig(r.opts.Settings)
	runCtx, cancel := context.WithTimeout(ctx, cfg.connectTimeout)
	defer cancel()
	r.askpass.preload(h)
	if err := r.ensureSSHMaster(runCtx, h, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			r.askpass.clearPassword(h)
			if pw := loadKeychainPassword(h); pw != "" {
				r.askpass.setPassword(h, pw)
				if retryErr := r.ensureSSHMaster(runCtx, h, cfg); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
		}
		if err != nil {
			if sshNeedsPassword(err.Error()) {
				r.askpass.clearPassword(h)
				return "", "", fmt.Errorf("%w: %v", ErrPasswordRequired, err)
			}
			return "", "", err
		}
	}
	arch, _, err = r.ensureRemoteDaemonBinary(runCtx, h, cfg, 0, nil)
	if err != nil {
		return "", "", err
	}
	return "~/.codebay/codebay-go", arch, nil
}

// RunSSH runs one shell script on host over the shared SSH master and returns
// its stdout. The script is passed as a single argument to ssh.
func (r *Router) RunSSH(ctx context.Context, host, script string) (string, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(script) == "" {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "script is required")
	}
	cfg := readSSHConfig(r.opts.Settings)
	r.askpass.preload(h)
	if err := r.ensureSSHMaster(ctx, h, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			r.askpass.clearPassword(h)
			if pw := loadKeychainPassword(h); pw != "" {
				r.askpass.setPassword(h, pw)
				if retryErr := r.ensureSSHMaster(ctx, h, cfg); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
		}
		if err != nil {
			if sshNeedsPassword(err.Error()) {
				r.askpass.clearPassword(h)
				return "", fmt.Errorf("%w: %v", ErrPasswordRequired, err)
			}
			return "", err
		}
	}
	args := append(r.sshArgs(h, cfg), script)
	var stdout bytes.Buffer
	diag := &stderrTail{limit: 4 << 10}
	cmd := exec.CommandContext(ctx, "ssh", args...)
	r.askpass.applyEnv(cmd, h)
	cmd.Stdout = &stdout
	cmd.Stderr = diag
	if err := cmd.Run(); err != nil {
		detail := truncateTail(diag.String(), 500)
		if detail != "" {
			return stdout.String(), fmt.Errorf("ssh run on %s: %w: %s", h, err, detail)
		}
		return stdout.String(), fmt.Errorf("ssh run on %s: %w", h, err)
	}
	return stdout.String(), nil
}

// Forward is a running SSH reverse forward. Done closes when the underlying
// ssh process exits, whether stopped explicitly or by the remote side.
type Forward interface {
	// Done reports tunnel process exit.
	Done() <-chan struct{}
	// Stop tears the tunnel down; it is safe to call more than once.
	Stop()
}

type sshForward struct {
	done chan struct{}
	stop func()
	once sync.Once
}

func (f *sshForward) Done() <-chan struct{} { return f.done }
func (f *sshForward) Stop()                 { f.once.Do(f.stop) }

// ReverseForward opens a remote unix socket that forwards to localAddr (for
// example 127.0.0.1:1234). The returned Forward owns the ssh process; callers
// must call Stop when the tunnel is no longer needed.
func (r *Router) ReverseForward(ctx context.Context, host, remoteSocket, localAddr string) (Forward, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return nil, err
	}
	remoteSocket = strings.TrimSpace(remoteSocket)
	if remoteSocket == "" || strings.ContainsAny(remoteSocket, "\r\n\t \x00,") {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "remoteSocket is invalid")
	}
	localAddr = strings.TrimSpace(localAddr)
	if _, _, splitErr := net.SplitHostPort(localAddr); splitErr != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "localAddr must be host:port")
	}
	cfg := readSSHConfig(r.opts.Settings)
	r.askpass.preload(h)
	if err := r.ensureSSHMaster(ctx, h, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			r.askpass.clearPassword(h)
			if pw := loadKeychainPassword(h); pw != "" {
				r.askpass.setPassword(h, pw)
				if retryErr := r.ensureSSHMaster(ctx, h, cfg); retryErr == nil {
					err = nil
				} else {
					err = retryErr
				}
			}
		}
		if err != nil {
			if sshNeedsPassword(err.Error()) {
				r.askpass.clearPassword(h)
				return nil, fmt.Errorf("%w: %v", ErrPasswordRequired, err)
			}
			return nil, err
		}
	}
	args := append(r.askpass.batchMode(h),
		"-o", "StrictHostKeyChecking="+cfg.hostKeyPolicy,
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(cfg),
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ControlPath=none",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
		"-N",
		"-R", remoteSocket+":"+localAddr,
	)
	dest, port := launch.SplitSSHPort(h)
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, dest)
	cmd := exec.Command("ssh", args...)
	r.askpass.applyEnv(cmd, h)
	setProcessGroup(cmd)
	diag := &stderrTail{limit: 4 << 10}
	cmd.Stderr = diag
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout = devnull, devnull
	if err := cmd.Start(); err != nil {
		devnull.Close()
		return nil, fmt.Errorf("start reverse forward on %s: %w", h, err)
	}
	devnull.Close()
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			killProcessGroup(cmd)
			<-done
		})
	}
	fwd := &sshForward{done: done, stop: stopFn}
	timer := time.NewTimer(300 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
		detail := truncateTail(diag.String(), 400)
		if detail != "" {
			return nil, fmt.Errorf("ssh reverse forward on %s exited: %v: %s", h, waitErr, detail)
		}
		return nil, fmt.Errorf("ssh reverse forward on %s exited: %v", h, waitErr)
	case <-ctx.Done():
		fwd.Stop()
		return nil, ctx.Err()
	case <-timer.C:
	}
	return fwd, nil
}

// removeControlMaster closes the shared SSH master for host and removes its
// control socket. It is used by tests and diagnostics rather than normal
// reconnects.
func (r *Router) removeControlMaster(host string) {
	path := sshControlPath(host)
	dest, port := launch.SplitSSHPort(host)
	args := []string{"-o", "ControlPath=" + path, "-O", "exit"}
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, dest)
	_ = exec.Command("ssh", args...).Run()
	_ = os.Remove(path)
}
