package hostrouter

import (
	"bytes"
	"context"
	"crypto/rand"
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
	defaultConnectSeconds         = 60
	connectTimeoutMin             = 5
	connectTimeoutMax             = 600
	sshDoneMarker                 = "CODEBAY_SSH_DONE"
	remoteBin                     = "$HOME/.codebay/codebay-go"
	remoteComponentUploadTimeout  = 10 * time.Minute
	remoteComponentInstallTimeout = 45 * time.Second
	remoteUpgradeAllowance        = remoteComponentUploadTimeout + remoteComponentInstallTimeout + 15*time.Second
	remoteEnvPrefix               = `CODEBAY_DATA_DIR="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" `
	remoteStdioScript             = remoteEnvPrefix + `exec "$HOME/.codebay/codebay-go" --daemon-stdio`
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
	full := filepath.Join(os.TempDir(), "cb-d-ssh-"+safeHost(host)+"-"+shortHash(host))
	// OpenSSH appends a temporary 17-byte suffix before binding the master.
	// Preserve existing short paths; hashed names fit long aliases and ports.
	if len(full) > 85 {
		return filepath.Join(os.TempDir(), "cb-d-ssh-"+shortHash(host))
	}
	return full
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
	return fmt.Sprintf(`mkdir -p "$HOME/.codebay"; if pgrep -u "$(id -u)" -f "$HOME/.codebay/[c]odebay-go (--daemon|daemon)($| --socket( |$))" >/dev/null 2>&1; then echo RUNNING; elif [ -f "$HOME/.config/systemd/user/codebay-mesh.service" ] && [ -f "$HOME/.codebay/data/codebay-go/mesh.json" ]; then XDG_RUNTIME_DIR="/run/user/$(id -u)" systemctl --user start codebay-mesh.service && echo STARTED; else c='%s'; if tmux ls >/dev/null 2>&1; then tmux kill-session -t codebay-daemon 2>/dev/null; tmux new-session -d -s codebay-daemon "$c" 2>/dev/null; else setsid nohup sh -c "$c" </dev/null & fi; echo STARTED; fi`, cmd)
}

// remoteRestartScript retires only the one verified CodeBay daemon using
// this user's data directory. A slow/ambiguous exit is a blocker, never a
// reason to force-kill a process or a second owner.
func remoteRestartScript() string {
	return `k=""; for p in $(pgrep -u "$(id -u)" -f '[c]odebay-go (--daemon|daemon)($| --socket( |$))'); do exe=$(readlink /proc/$p/exe 2>/dev/null) || continue; case "$exe" in "$HOME/.codebay/codebay-go"|"$HOME/.codebay/codebay-go (deleted)") ;; *) continue;; esac; e=$(tr '\0' '\n' </proc/$p/environ 2>/dev/null); printf '%s\n' "$e" | grep -qFx -e "XDG_DATA_HOME=$HOME/.codebay/data" -e "CODEBAY_DATA_DIR=$HOME/.codebay/data" || continue; if [ -n "$k" ]; then echo BLOCKED_MULTIPLE_OWNERS; exit 1; fi; k="$p"; done; if [ -z "$k" ]; then echo CURRENT; echo CODEBAY_RESTART_DONE; exit 0; fi; kill -TERM "$k" 2>/dev/null || { echo BLOCKED_SHUTDOWN; exit 1; }; for i in $(seq 100); do if ! kill -0 "$k" 2>/dev/null; then echo "RESTARTED:$k"; echo CODEBAY_RESTART_DONE; exit 0; fi; sleep .1; done; echo BLOCKED_SHUTDOWN_TIMEOUT; exit 1`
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
		"-o", "ProxyCommand=false",
		"-o", "ControlPath="+sshControlPath(dest),
	)
	h, port := launch.SplitSSHPort(dest)
	if port != "" {
		args = append(args, "-p", port)
	}
	return append(args, h)
}

// sshMasterGate serializes only a single destination's authentication. Both
// daemon and data-plane consumers share its short negative cache.
type sshMasterGate struct {
	slot    chan struct{}
	lastErr error
	retryAt time.Time
}

func (r *Router) ensureSSHMaster(ctx context.Context, host string, cfg sshConfig) error {
	r.sshMutex.Lock()
	gate := r.sshGates[host]
	if gate == nil {
		gate = &sshMasterGate{slot: make(chan struct{}, 1)}
		r.sshGates[host] = gate
	}
	r.sshMutex.Unlock()
	select {
	case gate.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-gate.slot }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if gate.lastErr != nil && time.Now().Before(gate.retryAt) {
		return gate.lastErr
	}
	err := r.openSSHMaster(ctx, host, cfg)
	if err != nil && !sshNeedsPassword(err.Error()) {
		gate.lastErr = err
		gate.retryAt = time.Now().Add(3 * time.Second)
	} else {
		gate.lastErr = nil
	}
	return err
}
func (r *Router) openSSHMaster(ctx context.Context, host string, cfg sshConfig) error {
	path := sshControlPath(host)
	h, port := launch.SplitSSHPort(host)
	if sshMasterAlive(ctx, path, h) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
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

// A mux session refusal is not a transient command result. Retrying the
// same failed channel four times makes the server busier without recovery.
func isSSHChannelFailure(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 255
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
		if ctx.Err() != nil || isSSHChannelFailure(err) {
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
	diag := &stderrTail{limit: 4096}
	cmd.Stderr = diag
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
				if detail := truncateTail(diag.String(), 500); detail != "" {
					return out, fmt.Errorf("%w: %s", waitErr, detail)
				}
				return out, waitErr
			}
			return out, fmt.Errorf("ssh: marker %q missing", marker)
		case <-ticker.C:
			if out, found := read(); found {
				// A normal command should close its own mux channel. Only
				// detach a background-start command that retains the pipe.
				select {
				case <-done:
				case <-time.After(150 * time.Millisecond):
					_ = cmd.Process.Kill()
					<-done
				}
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
	// A failed checksum command is not a missing file. The exit status must
	// survive the shell; otherwise a congested or denied probe triggers a bulk upload.
	script := fmt.Sprintf(`if [ -f %[1]s ]; then h=$(sha256sum -- %[1]s) || exit $?; printf '%%s\n' "${h%%%% *}"; else echo MISSING; fi; echo CODEBAY_SHA_DONE`, path)
	out, err := r.sshOutputUntil(checkCtx, target, cfg, script, "CODEBAY_SHA_DONE")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "MISSING" {
			return "", nil
		}
		if len(line) == 64 && strings.Trim(line, "0123456789abcdef") == "" {
			return line, nil
		}
	}
	return "", fmt.Errorf("remote component checksum response malformed")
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
func (r *Router) ensureRemoteDaemonBinary(ctx context.Context, host string, cfg sshConfig, attempt uint64, report func(protocol.HostProgress)) (arch string, installed bool, err error) {
	if report == nil {
		report = func(protocol.HostProgress) {}
	}
	// SSH master liveness only checks its control socket. A real command
	// must finish before attempting any binary check, upload or daemon start.
	report(protocol.HostProgressForPhase(0.3, protocol.HostPhaseArchitecture))
	// A local proxy can authenticate the master before it has connected
	// upstream. The first session therefore needs the SSH connection budget.
	budget := cfg.connectTimeout
	if budget <= 0 {
		budget = r.connectTimeout()
	}
	probeCtx, cancel := context.WithTimeout(ctx, budget)
	archOut, err := r.sshOutput(probeCtx, host, cfg, "uname -m")
	cancel()
	if err != nil {
		return "", false, fmt.Errorf("probe remote architecture on %s: %w", host, err)
	}
	detected := strings.TrimSpace(archOut)
	switch detected {
	case "x86_64", "amd64":
		arch = "amd64"
	case "aarch64", "arm64":
		arch = "arm64"
	default:
		return "", false, fmt.Errorf("unsupported remote architecture on %s", host)
	}
	report(protocol.HostProgressForPhase(0.4, protocol.HostPhaseBinary))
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
	const legacyStage = "/tmp/codebay-install.xz"
	tmp := legacyStage
	remote, hashErr := r.remoteFileSHA(ctx, host, cfg, shellQuote(tmp))
	if hashErr != nil {
		return "", false, fmt.Errorf("check staged remote component on %s: %w", host, hashErr)
	}
	var stageToken [16]byte
	if _, randomErr := rand.Read(stageToken[:]); randomErr != nil {
		return "", false, randomErr
	}
	generation := fmt.Sprintf("%x", stageToken[:])
	stageDir := "/tmp/.codebay-install-" + generation
	if remote != sum {
		// Do not overwrite an older partial staging file or another client’s
		// upload. A private per-attempt directory makes real progress observable.
		createCtx, createCancel := context.WithTimeout(ctx, 8*time.Second)
		_, createErr := r.sshOutputUntil(createCtx, host, cfg, "umask 077; mkdir -- "+shellQuote(stageDir)+" && echo CODEBAY_STAGE_CREATED", "CODEBAY_STAGE_CREATED")
		createCancel()
		if createErr != nil {
			return "", false, fmt.Errorf("prepare private component staging on %s: %w", host, createErr)
		}
		tmp = stageDir + "/component.xz"
		defer func() {
			if ctx.Err() != nil {
				return
			} // user cancellation must not open additional work
			cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			// The exact private generation only; no recursive or wildcard cleanup.
			_, _ = r.sshOutputUntil(cleanupCtx, host, cfg, "rm -f -- "+shellQuote(tmp)+" && rmdir -- "+shellQuote(stageDir)+"; echo CODEBAY_STAGE_CLEAN", "CODEBAY_STAGE_CLEAN")
		}()
		report(protocol.HostProgressForPhase(.48, protocol.HostPhaseUpload))
		r.appendLog(host, attempt, "uploading remote daemon component (%d bytes)", len(data))
		uploadCtx, uploadCancel := context.WithTimeout(ctx, remoteComponentUploadTimeout)
		scpErr := monitorComponentUpload(uploadCtx, componentProgressEvery, componentProgressStall,
			func(transferCtx context.Context) error { return r.scpRemoteFile(transferCtx, host, cfg, pkg, tmp) },
			func(sampleCtx context.Context) (componentStageSample, error) {
				return r.componentStageSample(sampleCtx, host, cfg, tmp)
			},
			func(sample componentStageSample) {
				if sample.exists {
					// Keep the phase fraction fixed: an old partial file or
					// preallocated length is not an upload acknowledgement.
					report(protocol.HostUploadProgress(.48, sample.bytes, int64(len(data))))
					r.appendLog(host, attempt, "remote component staging: %d bytes (unverified; write metadata changed)", sample.bytes)
				}
			})
		uploadCancel()
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		// A lost acknowledgement does not imply the data is absent. Verify
		// once; never blindly retransmit after transport or checksum failure.
		report(protocol.HostProgressForPhase(.56, protocol.HostPhaseVerify))
		verified, verifyErr := r.remoteFileSHA(ctx, host, cfg, shellQuote(tmp))
		if verifyErr != nil {
			return "", false, fmt.Errorf("verify uploaded component on %s: %w", host, verifyErr)
		}
		if verified != sum {
			if scpErr != nil {
				return "", false, fmt.Errorf("upload remote daemon to %s failed: %w", host, scpErr)
			}
			return "", false, fmt.Errorf("uploaded component checksum mismatch on %s", host)
		}
	}
	report(protocol.HostProgressForPhase(0.6, protocol.HostPhaseInstall))
	installCtx, installCancel := context.WithTimeout(ctx, remoteComponentInstallTimeout)
	newBin := `"$HOME/.codebay/codebay-go.new.` + generation + `"`
	install := `mkdir -p "$HOME/.codebay" && xz -dc ` + shellQuote(tmp) + ` > ` + newBin
	if expected != "" {
		install += ` && h=$(sha256sum -- ` + newBin + `) && [ "${h%% *}" = ` + shellQuote(expected) + ` ]`
	}
	install += ` && chmod +x ` + newBin + ` && mv -f ` + newBin + ` "$HOME/.codebay/codebay-go" && rm -f -- ` + shellQuote(tmp) + ` && echo INSTALLED`
	out, err := r.sshOutputUntil(installCtx, host, cfg, "if "+install+"; then :; else rm -f -- "+newBin+"; exit 1; fi", "INSTALLED")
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
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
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
	if ctx.Err() != nil {
		return ctx.Err()
	}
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

// A response that identifies a stale daemon is not consent to stop its
// workloads. Confirm all three live execution surfaces before retiring it.
func verifyRemoteUpgradeIdle(ctx context.Context, c *ipc.Client) error {
	checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var agents struct {
		Sessions *[]json.RawMessage `json:"sessions"`
	}
	if err := clientRPC(checkCtx, c, protocol.MethodAgentList, nil, &agents); err != nil || agents.Sessions == nil {
		return errors.New("cannot verify remote Agent activity")
	}
	if len(*agents.Sessions) != 0 {
		return fmt.Errorf("%d remote Agent sessions still exist", len(*agents.Sessions))
	}
	var channels struct {
		RunningCount *int `json:"running_count"`
	}
	if err := clientRPC(checkCtx, c, protocol.MethodChannelsRuntimeSnapshot, nil, &channels); err != nil || channels.RunningCount == nil {
		return errors.New("cannot verify remote channel activity")
	}
	if *channels.RunningCount != 0 {
		return fmt.Errorf("%d remote channel tasks still running", *channels.RunningCount)
	}
	stop := context.AfterFunc(checkCtx, c.Close)
	frames, err := c.Call(ipc.Frame{Type: ipc.TypeList}, func(t ipc.Type) bool { return t == ipc.TypeList || t == ipc.TypeError })
	stop()
	if err != nil || checkCtx.Err() != nil || len(frames) == 0 || frames[len(frames)-1].Type != ipc.TypeList {
		return errors.New("cannot verify remote terminal activity")
	}
	var sessions []json.RawMessage
	if err = json.Unmarshal(frames[len(frames)-1].Payload, &sessions); err != nil {
		return fmt.Errorf("cannot verify remote terminal activity: %w", err)
	}
	if len(sessions) != 0 {
		return fmt.Errorf("%d remote terminal sessions still exist", len(sessions))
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
	try := func(checkIdle bool) (stale bool, err error) {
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
				if checkIdle {
					return false, fmt.Errorf("%w: remote daemon does not expose its ownership/activity state", errRemoteUpgradeBlocked)
				}
				return true, nil
			}
			return false, err
		}
		stale = describeStale(desc, arch)
		if stale && checkIdle {
			if err := verifyRemoteUpgradeIdle(ctx, c); err != nil {
				return false, fmt.Errorf("%w: %v", errRemoteUpgradeBlocked, err)
			}
		}
		return stale, nil
	}
	stale, err := try(true)
	if errors.Is(err, errRemoteUpgradeBlocked) {
		return err
	}
	if err == nil && !stale {
		return nil
	}
	if err == nil && stale {
		r.appendLog(host, attempt, "restarting outdated remote daemon on %s", host)
		restartCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		out, restartErr := r.sshOutputUntil(restartCtx, host, cfg, remoteRestartScript(), "CODEBAY_RESTART_DONE")
		cancel()
		if restartErr != nil || (!strings.Contains(out, "RESTARTED:") && !strings.Contains(out, "CURRENT")) {
			return fmt.Errorf("%w: existing remote daemon did not retire gracefully on %s", errRemoteUpgradeBlocked, host)
		}
	} else {
		out, startErr := r.sshOutputRetry(ctx, host, cfg, remoteStartScript())
		if startErr == nil && strings.Contains(out, "RUNNING") {
			// No live RPC means activity cannot be verified. Do not stop
			// an unresponsive daemon that could own active remote work.
			return fmt.Errorf("%w: remote daemon on %s is running but its activity cannot be verified", errRemoteUpgradeBlocked, host)
		}
	}
	_, _ = r.sshOutputRetry(ctx, host, cfg, remoteStartScript())
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for {
		stale, err := try(false)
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
func (r *Router) connectHost(ctx context.Context, host string, attempt uint64, report func(protocol.HostProgress)) (func() (*ipc.Client, error), func(), error) {
	cfg := readSSHConfig(r.opts.Settings)
	r.askpass.preload(host)
	report(protocol.HostProgressForPhase(0.1, protocol.HostPhaseSSH))
	r.appendLog(host, attempt, "opening SSH connection to %s", host)
	authCtx, authCancel := context.WithTimeout(ctx, r.connectTimeout())
	defer authCancel()
	if err := r.ensureSSHMaster(authCtx, host, cfg); err != nil {
		if sshNeedsPassword(err.Error()) {
			r.askpass.clearPassword(host)
			if pw := loadKeychainPassword(host); pw != "" {
				r.askpass.setPassword(host, pw)
				if retryErr := r.ensureSSHMaster(authCtx, host, cfg); retryErr == nil {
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
	authCancel()
	report(protocol.HostProgressForPhase(0.15, protocol.HostPhaseSSH))
	arch, _, err := r.ensureRemoteDaemonBinary(ctx, host, cfg, attempt, report)
	if err != nil {
		return nil, nil, err
	}
	runtimeCtx, runtimeCancel := context.WithTimeout(ctx, r.connectTimeout())
	defer runtimeCancel()
	if home, herr := r.sshOutputRetry(runtimeCtx, host, cfg, `printf '%s\n' "$HOME"`); herr == nil {
		r.setHostHome(host, strings.TrimSpace(home))
	} else {
		r.appendLog(host, attempt, "read home directory: %v", herr)
	}
	report(protocol.HostProgressForPhase(0.7, protocol.HostPhaseStarting))
	if err := r.ensureRemoteDaemonRunning(runtimeCtx, host, cfg, arch, attempt); err != nil {
		return nil, nil, err
	}
	report(protocol.HostProgressForPhase(0.85, protocol.HostPhaseConnecting))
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
	if err := probe.ProbeHello(runtimeCtx); err != nil {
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
