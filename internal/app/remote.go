package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// remoteBackend is one server's daemon reached through an SSH tunnel: the same
// binary as the local daemon, so every workspace RPC (files, git, terminals,
// agents, history) works on the server unchanged.
type remoteBackend struct {
	host      string
	transport *daemonTransport
	agent     *agentClient
}

func (a *App) remoteBackendFor(host string) *remoteBackend {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	return a.remotes[host]
}

// ensureRemoteBackend starts the server daemon if needed, forwards its
// WebSocket over SSH and dials the two clients. The server binary must already
// be installed; the error carries the one-time command.
func (a *App) ensureRemoteBackend(host string) (*remoteBackend, error) {
	a.remotesMu.Lock()
	if b := a.remotes[host]; b != nil {
		a.remotesMu.Unlock()
		return b, nil
	}
	if boot, ok := a.remoteBoots[host]; ok {
		a.remotesMu.Unlock()
		<-boot.done
		return boot.b, boot.err
	}
	boot := &remoteBoot{done: make(chan struct{})}
	if a.remoteBoots == nil {
		a.remoteBoots = map[string]*remoteBoot{}
	}
	a.remoteBoots[host] = boot
	a.remotesMu.Unlock()
	// The ssh round trips run without the lock: a render asking for the
	// backend mid-boot gets nil instead of freezing behind the handshake.
	boot.b, boot.err = a.bootstrapRemote(host)
	a.remotesMu.Lock()
	delete(a.remoteBoots, host)
	if boot.err == nil {
		if a.remotes == nil {
			a.remotes = map[string]*remoteBackend{}
		}
		a.remotes[host] = boot.b
	}
	close(boot.done)
	a.remotesMu.Unlock()
	if boot.err == nil {
		a.runs.UseRemoteDaemon(host, boot.b.transport)
	}
	return boot.b, boot.err
}

// remoteBoot is one in-flight bootstrap; waiters read its result after done.
type remoteBoot struct {
	done chan struct{}
	b    *remoteBackend
	err  error
}

func (a *App) bootstrapRemote(host string) (*remoteBackend, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := ensureSSHMaster(ctx, host); err != nil {
		return nil, err
	}
	out, err := sshOutput(ctx, host, `test -x "$HOME/.codebay/codebay-go" && echo OK`)
	if err != nil || strings.TrimSpace(out) != "OK" {
		if ierr := a.installRemoteDaemon(host); ierr != nil {
			return nil, ierr
		}
	} else if local := remoteDaemonSHA(); local != "" {
		// The bundle carries a newer daemon than the server runs: ship it and
		// restart once idle, so a session is never killed mid-turn.
		remote, _ := sshOutput(ctx, host, `sha256sum "$HOME/.codebay/codebay-go" 2>/dev/null | cut -d' ' -f1`)
		if strings.TrimSpace(remote) != local {
			if ierr := a.installRemoteDaemon(host); ierr != nil {
				return nil, ierr
			}
			a.post(func() { a.status = t("远程组件已更新，空闲时重启 daemon", "Remote component updated; daemon restarts when idle") })
			a.restartRemoteIfIdle(host)
		}
	}
	// An isolated XDG home keeps this daemon apart from one the user runs.
	_, _ = sshOutput(ctx, host, remoteStartScript)
	// Some SSH bridges forward exec channels but not ports: speak the daemon's
	// frames over an exec stdio proxy instead of a forwarded socket.
	probe, err := sshDaemonConn(host)
	if err != nil {
		return nil, err
	}
	pc, err := newDaemonClient(ctx, probe)
	if err != nil {
		probe.Close()
		return nil, fmt.Errorf("%s%v", t("SSH 通道连不上服务器的 daemon：", "the SSH channel cannot reach the server daemon: "), err)
	}
	pc.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		conn, err := sshDaemonConn(host)
		if err != nil {
			return nil, err
		}
		return newDaemonClient(ctx, conn)
	})
	agent, err := dialAgentClientWith(func() (*ipc.Client, error) {
		return ipc.NewClient(newExecConn(host, "call")), nil
	}, func(ev protocol.Event) {
		a.post(func() { a.applyAgentEvent(ev) })
	})
	if err != nil {
		return nil, err
	}
	return &remoteBackend{host: host, transport: transport, agent: agent}, nil
}

// remoteEnvPrefix isolates the remote daemon's state from any daemon the user
// runs on the same machine.
const remoteEnvPrefix = `XDG_DATA_HOME="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" `

// sshDaemonConn is one exec-channel connection to the remote daemon.
func sshDaemonConn(host string) (net.Conn, error) {
	return newExecConn(host, "auto"), nil
}

type sshAddr struct{}

func (sshAddr) Network() string { return "ssh" }
func (sshAddr) String() string  { return "ssh" }

// closeRemotes ends the tunnels when the window quits; the server daemons keep
// their sessions, exactly like the local one.
func (a *App) closeRemotes() {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	for host, b := range a.remotes {
		b.agent.Close()
		b.transport.closeAll()
		_ = exec.Command("ssh", "-o", "ControlPath="+sshControlPath(host), "-O", "exit", host).Run()
	}
	a.remotes = map[string]*remoteBackend{}
}


// remoteStartScript starts the isolated daemon; a second start loses the lock
// and exits, so calling it on every bootstrap is safe.
const remoteStartScript = `mkdir -p "$HOME/.codebay"; XDG_DATA_HOME="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" nohup "$HOME/.codebay/codebay-go" --daemon >>"$HOME/.codebay/daemon.log" 2>&1 & echo STARTED`

// remoteDaemonSHA is the build stamp of the bundled daemon, for deciding
// whether the server runs an older one.
func remoteDaemonSHA() string {
	if exe, err := os.Executable(); err == nil {
		if raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "..", "Resources", "codebay-linux.sha256")); err == nil {
			return strings.TrimSpace(string(raw))
		}
	}
	for _, rel := range []string{"resources/codebay-linux.sha256", "../../resources/codebay-linux.sha256"} {
		if raw, err := os.ReadFile(rel); err == nil {
			return strings.TrimSpace(string(raw))
		}
	}
	return ""
}

// restartRemoteIfIdle replaces a running old daemon with the new binary only
// when no terminal or agent session lives in it; otherwise the new binary
// waits on disk for the next idle bootstrap.
func (a *App) restartRemoteIfIdle(host string) {
	b := a.remoteBackendFor(host)
	if b == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if live, err := b.transport.live(ctx); err != nil || len(live) > 0 {
		return
	}
	var agents struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	if err := b.transport.rpc(ctx, protocol.MethodAgentList, map[string]any{}, &agents); err != nil || len(agents.Sessions) > 0 {
		return
	}
	_ = b.transport.rpc(ctx, "daemon.shutdown", map[string]any{}, nil)
	_, _ = sshOutput(ctx, host, remoteStartScript)
	a.remotesMu.Lock()
	delete(a.remotes, host)
	a.remotesMu.Unlock()
	a.post(func() { a.status = t("远程 daemon 已重启到新版本", "Remote daemon restarted on the new version") })
}

// remoteDaemonGZ locates the bundled linux daemon gzip: inside the app bundle
// first, then the repo tree for dev runs and probes.
func remoteDaemonGZ() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "..", "Resources", "codebay-linux.gz")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, rel := range []string{"resources/codebay-linux.gz", "../../resources/codebay-linux.gz"} {
		if _, err := os.Stat(rel); err == nil {
			return rel
		}
	}
	return ""
}

// installRemoteDaemon ships the bundled linux daemon to the server on first
// connect. The transfer rides exec argv chunks: some SSH bridges corrupt scp
// and bulk stdin, but carry short exec commands reliably.
func (a *App) installRemoteDaemon(host string) error {
	gz := remoteDaemonGZ()
	if gz == "" {
		return fmt.Errorf("%s", t("安装包里缺少 linux 组件，请先 make build", "the bundle carries no linux component; run make build first"))
	}
	data, err := os.ReadFile(gz)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	const chunk = 90000
	const tmp = "/tmp/codebay-install.gz"
	for i := 0; i < len(data); i += chunk {
		end := i + chunk
		if end > len(data) {
			end = len(data)
		}
		op := ">>"
		if i == 0 {
			op = ">"
		}
		script := "echo " + base64.StdEncoding.EncodeToString(data[i:end]) + " | base64 -d " + op + " " + tmp
		if _, err := sshOutput(ctx, host, script); err != nil {
			return fmt.Errorf("%s%v", t("传输远程组件失败：", "shipping the remote component failed: "), err)
		}
		pct := end * 100 / len(data)
		a.post(func() { a.status = fmt.Sprintf(t("安装远程组件 %d%%", "Installing remote component %d%%"), pct) })
	}
	// Write beside then rename: a running daemon holds its inode, and rename
	// replaces the directory entry without touching the live process.
	out, err := sshOutput(ctx, host, `mkdir -p "$HOME/.codebay"; gunzip -c /tmp/codebay-install.gz > "$HOME/.codebay/codebay-go.new" && chmod +x "$HOME/.codebay/codebay-go.new" && mv -f "$HOME/.codebay/codebay-go.new" "$HOME/.codebay/codebay-go" && rm -f /tmp/codebay-install.gz && echo INSTALLED`)
	// Some servers wrap mv/rm with verbose wrappers: look for the marker line
	// instead of comparing the whole output.
	if err != nil || !strings.Contains(out, "INSTALLED") {
		return fmt.Errorf("%s%v (out=%q)", t("服务器安装远程组件失败：", "the server failed to install the remote component: "), err, out)
	}
	a.post(func() { a.status = t("远程组件已安装", "Remote component installed") })
	return nil
}

// sshArgs is the non-interactive ssh invocation for a destination that may
// carry a :port suffix. All execs multiplex over one ControlMaster connection:
// some bridges stall for tens of seconds per new connection, but carry a
// established one reliably.
func sshArgs(host string) []string {
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ServerAliveInterval=30",
		// Thin pipes: compress the whole channel in both directions — RPC
		// answers, terminal streams and install chunks alike — instead of
		// inventing a binary protocol beside the JSON one.
		"-o", "Compression=yes",
		// Client-only: the master is started separately with its stdio on
		// /dev/null, so it can never hold a call's output pipe.
		"-o", "ControlMaster=no",
		"-o", "ControlPath=" + sshControlPath(host),
	}
	h, port := launch.SplitSSHPort(host)
	if port != "" {
		args = append(args, "-p", port)
	}
	return append(args, h)
}

// sshControlPath is a short local socket name for the master connection.
func sshControlPath(host string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, host)
	return filepath.Join(os.TempDir(), "cb-ssh-"+safe)
}

// ensureSSHMaster brings up the multiplexing master once; every later exec
// rides it instead of paying the bridge's per-connection setup.
func ensureSSHMaster(ctx context.Context, host string) error {
	path := sshControlPath(host)
	h, port := launch.SplitSSHPort(host)
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ControlMaster=yes",
		"-o", "ControlPath=" + path,
		"-o", "ControlPersist=600",
		"-N", "-f",
	}
	if port != "" {
		args = append(args, "-p", port)
	}
	args = append(args, h)
	cmd := exec.Command("ssh", args...)
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer devnull.Close()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Wait()
	deadline := time.Now().Add(25 * time.Second)
	for {
		check := exec.CommandContext(ctx, "ssh", "-o", "ControlPath="+path, "-O", "check", h)
		check.Stdout, check.Stderr = nil, nil
		if err := check.Run(); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s", t("SSH 主连接建立失败", "the SSH master connection did not come up"))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func sshOutput(ctx context.Context, host, script string) (string, error) {
	f, err := os.CreateTemp("", "cb-ssh-out-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(host), script)...)
	cmd.Stdout = f
	if err := cmd.Run(); err != nil {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	out, err := io.ReadAll(f)
	return string(out), err
}

// fileService is the project browser's surface: the local implementation reads
// this machine, the remote one asks the server daemon over RPC.
type fileService interface {
	List(ctx context.Context, directory string) (files.Tree, error)
	Search(ctx context.Context, directory, query string, paths []string) (files.Matches, error)
	Read(ctx context.Context, directory, path string) (files.Text, error)
	Write(ctx context.Context, directory, path, text string) error
}

func (a *App) filesFor(projectID string) fileService {
	if p, ok := a.project(projectID); ok {
		return a.filesForProject(p)
	}
	return files.New()
}

func (a *App) filesForProject(p projects.Project) fileService {
	if p.Remote != "" {
		if b := a.remoteBackendFor(p.Remote); b != nil {
			return remoteFiles{b.transport}
		}
		// No tunnel yet: fail loud instead of reading the wrong machine.
		return remoteFiles{}
	}
	return files.New()
}

type remoteFiles struct{ d *daemonTransport }

func (r remoteFiles) List(ctx context.Context, dir string) (files.Tree, error) {
	var out files.Tree
	err := r.d.rpc(ctx, protocol.MethodFilesList, map[string]any{"directory": dir}, &out)
	return out, err
}

func (r remoteFiles) Search(ctx context.Context, dir, query string, paths []string) (files.Matches, error) {
	var out files.Matches
	err := r.d.rpc(ctx, protocol.MethodFilesSearch, map[string]any{"directory": dir, "query": query, "paths": paths}, &out)
	return out, err
}

func (r remoteFiles) Read(ctx context.Context, dir, path string) (files.Text, error) {
	var out files.Text
	err := r.d.rpc(ctx, protocol.MethodFilesRead, map[string]any{"directory": dir, "path": path}, &out)
	return out, err
}

func (r remoteFiles) Write(ctx context.Context, dir, path, text string) error {
	return r.d.rpc(ctx, protocol.MethodFilesWrite, map[string]any{"directory": dir, "path": path, "text": text}, nil)
}

// agentClientFor picks the control plane that owns the tab's session.
func (a *App) agentClientFor(tab *Tab) *agentClient {
	if tab != nil && tab.remote != "" {
		if b := a.remoteBackendFor(tab.remote); b != nil {
			return b.agent
		}
		return nil
	}
	return a.agentRPC
}
