package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// remoteBackend is one server's daemon reached through an SSH tunnel: the same
// binary as the local daemon, so every workspace RPC (files, git, terminals,
// agents, history) works on the server unchanged.
type remoteBackend struct {
	host      string
	arch      string
	transport *daemonTransport
	agent     *agentClient
	forward   *sshForward
	wsPort    int

	// staleChecked marks a describe answer that matched this build: a stale
	// daemon whose restart is blocked by live sessions stays unchecked, so the
	// next ensure retries the retirement once they close.
	staleChecked bool

	// lastAlive is the unix nano of the last clean heartbeat probe: a fresh
	// one vouches for the tunnel so callers skip the round trip.
	lastAlive atomic.Int64
	closeOnce sync.Once

	// settings is the server's own settings.json, the Agent scope for every
	// project on this host.
	settingsMu  sync.RWMutex
	settings    map[string]any
	settingsErr error
}

// remoteConnState is what the full-page connection view shows for a host that
// has no backend yet: connecting, or the last bootstrap error.
type remoteConnState struct {
	queued     bool
	connecting bool
	err        string
	// step and frac drive the footer's connect progress bar while an
	// installed host reconnects behind the normal workspace.
	step string
	frac float64
	// askPassword raises the connection view's password field: the server
	// refused every method but password. pwDraft is what that field holds.
	askPassword bool
	pwDraft     string
}

// remoteMaps creates the host maps on first use: a restored remote project
// kicks a connect on the first frame, before any bootstrap ran.
func (a *App) remoteMaps() {
	if a.remotes == nil {
		a.remotes = map[string]*remoteBackend{}
	}
	if a.remoteBoots == nil {
		a.remoteBoots = map[string]*remoteBoot{}
	}
	if a.remoteStates == nil {
		a.remoteStates = map[string]*remoteConnState{}
	}
}

// remoteProgress records one bootstrap step for the footer bar.
func (a *App) remoteProgress(host string, frac float64, step string) {
	a.remotesMu.Lock()
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	st.frac = frac
	st.step = step
	a.remotesMu.Unlock()
	if a.win != nil {
		a.win.Invalidate()
	}
}

// remoteProgressFor reports the live step of a reconnecting host.
func (a *App) remoteProgressFor(host string) (float64, string, bool) {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	st := a.remoteStates[host]
	if host == "" || st == nil || !st.connecting || a.remotes[host] != nil {
		return 0, "", false
	}
	return st.frac, st.step, true
}

// remoteInstalled reports whether a bootstrap ever shipped the daemon to this
// host: such hosts reconnect behind the workspace instead of a loading page.
func (a *App) remoteInstalled(host string) bool {
	_, ok := a.remoteCache.Get("boot", host)
	return ok
}

// remoteUIKey captures the connection state the workspace renders once at
// mount: the full-page gate, footer progress and log tail. Returning "" for a
// local or connected project keeps the poll to a few map lookups.
func (a *App) remoteUIKey() string {
	if a.mode() == workspace.Projects || a.mode() == workspace.Channels {
		return ""
	}
	project, ok := a.project(a.activeProject)
	if !ok || project.Remote == "" || a.remoteBackendFor(project.Remote) != nil {
		return ""
	}
	host := project.Remote
	// ponytail: polls the boot cache every frame while a remote project is
	// active; replace with a signal bumped by cache writes if profiling cares.
	installed := a.remoteInstalled(host)
	connecting, failure := a.remoteConnection(host)
	frac, step, busy := a.remoteProgressFor(host)
	if !busy {
		frac, step = 0, ""
	}
	key := fmt.Sprintf("%s|%t|%t|%s|%g|%s|%t", host, installed, connecting, failure, frac, step, a.remotePasswordPrompt(host))
	if !installed || failure != "" {
		key += fmt.Sprintf("|%d", len(remoteLogTail(host)))
	}
	return key
}

func (a *App) remoteBackendFor(host string) *remoteBackend {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	return a.remotes[host]
}

// remoteConnection reports the bootstrap state for the full-page view.
func (a *App) remoteConnection(host string) (bool, string) {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	if a.remotes[host] != nil {
		return false, ""
	}
	if st := a.remoteStates[host]; st != nil {
		return st.connecting, st.err
	}
	return false, ""
}

var errMachineDisabled = errors.New("machine is disabled")

// kickRemoteConnect starts one bootstrap off the render thread.
func (a *App) kickRemoteConnect(host string) {
	if a.isMachineDisabled(host) {
		return
	}
	a.remotesMu.Lock()
	a.remoteMaps()
	if a.remotes[host] != nil || a.remoteBoots[host] != nil {
		a.remotesMu.Unlock()
		return
	}
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	if st.askPassword && sshPasswordFor(host) == "" {
		a.remotesMu.Unlock()
		return
	}
	if st.connecting {
		a.remotesMu.Unlock()
		return
	}
	st.connecting = true
	a.remotesMu.Unlock()
	a.wakeAgentPulse()
	go func() { _, _ = a.ensureRemoteBackend(host) }()
}

// retryRemoteConnect clears the last failure and tries the host again.
func (a *App) retryRemoteConnect(host string) {
	a.remotesMu.Lock()
	if st := a.remoteStates[host]; st != nil {
		st.err = ""
		st.connecting = false
	}
	a.remotesMu.Unlock()
	a.kickRemoteConnect(host)
}

// ensureRemoteBackend starts the server daemon if needed, forwards its
// WebSocket over SSH and dials the two clients. The server binary must already
// be installed; the error carries the one-time command.
func (a *App) ensureRemoteBackend(host string) (*remoteBackend, error) {
	a.remotesMu.Lock()
	if a.isMachineDisabled(host) {
		if st := a.remoteStates[host]; st != nil {
			st.connecting = false
		}
		a.remotesMu.Unlock()
		return nil, errMachineDisabled
	}
	if b := a.remotes[host]; b != nil {
		a.remotesMu.Unlock()
		// A daemon that outlived its replacement on disk keeps serving old
		// code; retire it now, then bootstrap the new binary.
		if !b.staleChecked && a.retireStaleRemote(host, b) {
			return a.ensureRemoteBackend(host)
		}
		if b.alive() {
			return b, nil
		}
		// A sleep-killed tunnel: drop the corpse and bootstrap a fresh one
		// instead of handing every caller a closed pipe.
		a.logRemote(host, "tunnel dead, reconnecting")
		a.dropRemoteBackend(host, b)
		return a.ensureRemoteBackend(host)
	}
	if boot, ok := a.remoteBoots[host]; ok {
		a.remotesMu.Unlock()
		<-boot.done
		return boot.b, boot.err
	}
	a.remoteMaps()
	st := a.remoteStates[host]
	if st == nil {
		st = &remoteConnState{}
		a.remoteStates[host] = st
	}
	if st.askPassword && sshPasswordFor(host) == "" {
		a.remotesMu.Unlock()
		return nil, errSSHPasswordPending
	}
	boot := &remoteBoot{done: make(chan struct{})}
	a.remoteBoots[host] = boot
	st.connecting = true
	st.queued = false
	st.frac, st.step = 0, ""
	st.err = ""
	a.remotesMu.Unlock()
	a.wakeAgentPulse()
	preloadSSHPassword(host)

	// The ssh round trips run without the lock: a render asking for the
	// backend mid-boot gets nil instead of freezing behind the handshake.
	a.logRemote(host, "bootstrap start")
	b, err := a.bootstrapRemote(host)
	if err != nil {
		tail := a.remoteDaemonLogTail(host)
		if tail != "" {
			a.logRemote(host, "bootstrap failed: %v\ndaemon.log tail:\n%s", err, tail)
			err = fmt.Errorf("%w\n%s", err, truncateTail(tail, 900))
		} else {
			a.logRemote(host, "bootstrap failed: %v", err)
		}
	} else {
		a.logRemote(host, "bootstrap ok")
		a.loadRemoteSettings(host, b)
	}
	a.noteRemoteAuthFailure(host, err)

	disabled := a.isMachineDisabled(host)
	if disabled && b != nil {
		b.closePipes()
		b = nil
	}

	a.remotesMu.Lock()
	delete(a.remoteBoots, host)
	st.connecting = false
	if disabled {
		boot.b = nil
		boot.err = errMachineDisabled
		close(boot.done)
		a.remotesMu.Unlock()
		if a.win != nil {
			a.win.Invalidate()
		}
		return nil, errMachineDisabled
	}
	boot.b = b
	boot.err = err
	if err != nil {
		st.err = err.Error()
	} else {
		st.err = ""
		st.askPassword = false
		b.lastAlive.Store(time.Now().UnixNano())
		a.remotes[host] = b
		go a.sweepStaleAgentSessions(b.agent)
	}
	close(boot.done)
	a.remotesMu.Unlock()
	if a.win != nil {
		a.win.Invalidate()
	}
	if err == nil {
		a.remoteCache.Put("boot", host, "1")
		a.runs.UseRemoteDaemon(host, b.transport)
		// Shared mounts come up with the remote connection: master and daemon
		// are proven live here, so the mount never races the SSH handshake.
		for _, p := range a.projectList {
			if p.Remote == host && p.Shared {
				go a.mountProjectVFS(p)
			}
		}
		if a.retireStaleRemote(host, b) {
			return a.ensureRemoteBackend(host)
		}
		if a.win != nil {
			a.post(func() { a.refreshQuota(host, false) })
		}
	}
	return b, err
}

// remoteBoot is one in-flight bootstrap; waiters read its result after done.
type remoteBoot struct {
	done chan struct{}
	b    *remoteBackend
	err  error
}

func (a *App) bootstrapRemote(host string) (*remoteBackend, error) {
	budget := a.remoteConnectTimeout()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	// The typed name goes to ssh unchanged, and the backend keeps it too, so
	// projects, hosts and the picker stay stable across a config edit.
	target := host
	step := time.Now()
	if err := ensureSSHMaster(ctx, target, budget); err != nil {
		return nil, err
	}
	a.logRemote(host, "ssh master ready in %s", time.Since(step).Round(time.Millisecond))
	arch, aerr := remoteHostArch(ctx, target)
	if aerr != nil {
		return nil, fmt.Errorf("%s%v", t("读取服务器架构失败：", "reading the server architecture failed: "), aerr)
	}
	a.logRemote(host, "server arch %s", arch)
	a.remoteProgress(host, 0.15, t("SSH 通道已建立", "SSH channel ready"))
	a.remoteProgress(host, 0.3, t("检查远程组件", "Checking remote component"))
	installed := false
	out, err := sshOutputRetry(ctx, target, `test -x "$HOME/.codebay/codebay-go" && echo OK`)
	if err != nil || strings.TrimSpace(out) != "OK" {
		if ierr := a.installRemoteDaemon(target, arch); ierr != nil {
			return nil, ierr
		}
		installed = true
	} else if synced, serr := a.syncRemoteDaemonFor(ctx, target, arch); serr != nil {
		return nil, serr
	} else {
		installed = synced
	}
	// Shipping the daemon can take most of the connect budget; the steps that
	// start and reach it deserve a full window of their own.
	if installed {
		cancel()
		ctx, cancel = context.WithTimeout(context.Background(), budget)
		defer cancel()
	}

	a.logRemote(host, "daemon check finished in %s (installed=%t)", time.Since(step).Round(time.Millisecond), installed)
	a.remoteProgress(host, 0.7, t("启动远程服务", "Starting remote service"))
	step = time.Now()
	// The main transport is an SSH port forward to the daemon's loopback
	// WebSocket listener: unlike an exec channel, ssh forwards bytes without
	// the bridge interpreting stdin as a script or piping stdout through a pty.
	uid, uerr := remoteUserID(ctx, target)
	if uerr != nil {
		a.logRemote(host, "cannot read the server uid: %v; falling back to persistent stdio", uerr)
		return a.remoteBackendOverStdio(host, 0, arch)
	}
	wsPort := remoteWSPort(uid)
	a.logRemote(host, "server uid %d, websocket port %d in %s", uid, wsPort, time.Since(step).Round(time.Millisecond))
	step = time.Now()
	if out, rerr := stopLegacyRemoteDaemon(ctx, target, wsPort); rerr != nil {
		a.logRemote(host, "legacy daemon check: %v", rerr)
	} else if restarted := strings.TrimPrefix(out, "RESTARTED:"); restarted != out {
		a.logRemote(host, "stopped a daemon without the websocket listener:%s", restarted)
	}
	a.logRemote(host, "legacy daemon check finished in %s", time.Since(step).Round(time.Millisecond))
	step = time.Now()
	// An isolated XDG home keeps this daemon apart from one the user runs.
	if _, err := sshOutputRetry(ctx, target, remoteStartScript(wsPort)); err != nil {
		a.logRemote(host, "start daemon: %v", err)
	}
	a.logRemote(host, "daemon start finished in %s", time.Since(step).Round(time.Millisecond))
	a.remoteProgress(host, 0.85, t("建立隧道", "Opening tunnel"))
	step = time.Now()
	token, terr := remoteRPCToken(ctx, target)
	if terr != nil {
		a.logRemote(host, "websocket token unavailable: %v; falling back to persistent stdio", terr)
		return a.remoteBackendOverStdio(host, wsPort, arch)
	}
	a.logRemote(host, "token read in %s", time.Since(step).Round(time.Millisecond))
	step = time.Now()
	fwd, ferr := startRemoteForward(ctx, target, wsPort, token)
	if ferr == nil {
		a.logRemote(host, "forward ready in %s", time.Since(step).Round(time.Millisecond))
		b, berr := a.remoteBackendOverForward(ctx, host, fwd, arch)
		if berr == nil {
			a.logRemote(host, "using websocket tunnel %s -> 127.0.0.1:%d", fwd.addr, wsPort)
			return b, nil
		}
		_ = fwd.Close()
		ferr = berr
	}
	a.logRemote(host, "websocket tunnel failed: %v; falling back to persistent stdio", ferr)
	b, serr := a.remoteBackendOverStdio(host, wsPort, arch)
	if serr != nil {
		return nil, fmt.Errorf("%s%v\n%s%v",
			t("WebSocket 隧道不可用：", "the WebSocket tunnel failed: "), ferr,
			t("stdio 通道也不可用：", "the persistent stdio channel also failed: "), serr)
	}
	return b, nil
}

// remoteBackendOverForward dials the daemon through the SSH port forward.
func (a *App) remoteBackendOverForward(ctx context.Context, host string, fwd *sshForward, arch string) (*remoteBackend, error) {
	probeCtx, cancel := context.WithTimeout(ctx, remoteLongProbeTimeout)
	probe, err := fwd.dial()
	if err == nil {
		pc, cerr := newDaemonClient(probeCtx, probe)
		cancel()
		if cerr == nil {
			pc.Close()
		} else {
			probe.Close()
			err = cerr
		}
	} else {
		cancel()
	}
	if err != nil {
		return nil, fmt.Errorf("%s%v", t("SSH 隧道连不上服务器的 daemon：", "the SSH tunnel cannot reach the server daemon: "), err)
	}
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		conn, err := fwd.dial()
		if err != nil {
			return nil, err
		}
		return newDaemonClient(ctx, conn)
	})
	agent, err := dialAgentClientWith(func() (*ipc.Client, error) {
		conn, err := fwd.dial()
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}, func(ev protocol.Event) {
		a.post(func() { a.applyAgentEvent(ev) })
	})
	if err != nil {
		transport.closeAll()
		return nil, err
	}
	return &remoteBackend{host: host, arch: arch, transport: transport, agent: agent, forward: fwd, wsPort: fwd.wsPort}, nil
}

// remoteBackendOverStdio keeps the old persistent exec channel as a fallback
// for bridges that forward exec but not ports.
func (a *App) remoteBackendOverStdio(host string, wsPort int, arch string) (*remoteBackend, error) {
	probe, err := newRemoteStdioConn(host)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), remoteLongProbeTimeout)
	pc, cerr := newDaemonClient(probeCtx, probe)
	cancel()
	if cerr != nil {
		_ = probe.Close()
		return nil, fmt.Errorf("%s%v", t("SSH 通道连不上服务器的 daemon：", "the SSH channel cannot reach the server daemon: "), connFailure(probe, cerr))
	}
	pc.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		conn, err := newRemoteStdioConn(host)
		if err != nil {
			return nil, err
		}
		return newDaemonClient(ctx, conn)
	})
	agent, err := dialAgentClientWith(func() (*ipc.Client, error) {
		conn, err := newRemoteStdioConn(host)
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}, func(ev protocol.Event) {
		a.post(func() { a.applyAgentEvent(ev) })
	})
	if err != nil {
		transport.closeAll()
		return nil, err
	}
	a.logRemote(host, "using persistent stdio channel")
	return &remoteBackend{host: host, arch: arch, transport: transport, agent: agent, wsPort: wsPort}, nil
}

// connFailure adds a stdio channel's ssh stderr to the dial error.
func connFailure(conn net.Conn, err error) error {
	if c, ok := conn.(*stdioConn); ok {
		if detail := c.Diagnose(); detail != "" {
			return fmt.Errorf("%w: %s", err, detail)
		}
	}
	return err
}

// remoteEnvPrefix isolates the remote daemon's state from any daemon the user
// runs on the same machine. It must not touch XDG_DATA_HOME: spawned agents
// inherit the environment, and overriding it would point them at a private
// provider store where the user's existing sessions do not exist.
const remoteEnvPrefix = `CODEBAY_DATA_DIR="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" `

// sshDaemonConn is one persistent exec-channel connection to the remote daemon.
func sshDaemonConn(host string) (net.Conn, error) {
	return newRemoteStdioConn(host)
}

type sshAddr struct{}

func (sshAddr) Network() string { return "ssh" }
func (sshAddr) String() string  { return "ssh" }

// closeRemotes ends the tunnels when the window quits; the server daemons keep
// their sessions, exactly like the local one.
func (a *App) closeRemotes() {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	// Unmount shared directories before the tunnels drop: the remote agent
	// exits on unmount, so nothing stays mounted against a dead socket.
	for _, id := range a.vfsProjectIDs() {
		a.unmountProjectVFS(id)
	}
	for host := range a.remotes {
		a.closeRemote(host)
	}
}

// closeRemote drops one host's tunnels and SSH master. A host another project
// still lists keeps its backend: callers check before retiring it.
func (a *App) closeRemote(host string) {
	a.remotesMu.Lock()
	b := a.remotes[host]
	if b == nil {
		a.remotesMu.Unlock()
		return
	}
	delete(a.remotes, host)
	delete(a.remoteStates, host)
	// ponytail: a boot already in flight for this host re-inserts its backend
	// when it finishes; nothing lists it, and closeRemotes reaps it at quit.
	delete(a.remoteBoots, host)
	a.remotesMu.Unlock()
	b.closePipes()
	_ = exec.Command("ssh", "-o", "ControlPath="+sshControlPath(host), "-O", "exit", host).Run()
}

// remoteHeartbeat is both the pulse period and how long a clean probe vouches
// for a tunnel without another round trip.
const remoteHeartbeat = 10 * time.Second

// alive reports whether the tunnel still answers: a fresh heartbeat skips the
// probe, an older one pays one ping so a sleep-killed pipe is noticed here
// instead of surfacing as a closed-connection error in every later call.
func (b *remoteBackend) alive() bool {
	if time.Since(time.Unix(0, b.lastAlive.Load())) < remoteHeartbeat {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var out any
	if err := b.transport.rpc(ctx, protocol.MethodPing, nil, &out); err != nil {
		return false
	}
	b.lastAlive.Store(time.Now().UnixNano())
	return true
}

// closePipes ends the backend's clients and tunnel, once: drop and retire can
// race on the same corpse.
func (b *remoteBackend) closePipes() {
	b.closeOnce.Do(func() {
		if b.agent != nil {
			b.agent.Close()
		}
		if b.transport != nil {
			b.transport.closeAll()
		}
		if b.forward != nil {
			_ = b.forward.Close()
		}
	})
}

// dropRemoteBackend unregisters a dead backend and closes its pipes; the next
// ensure bootstraps a replacement. Remote LSP sessions for this host rode the
// same SSH link, so drop dead ones too so open tabs recover automatically.
func (a *App) dropRemoteBackend(host string, b *remoteBackend) {
	a.remotesMu.Lock()
	if a.remotes[host] == b {
		delete(a.remotes, host)
	}
	a.remotesMu.Unlock()
	b.closePipes()
	a.post(func() { a.dropRemoteLSPWorkspaces(host) })
}

// reconnectRemote drops one host's dead tunnel and bootstraps it again.
func (a *App) reconnectRemote(host string) {
	b := a.remoteBackendFor(host)
	if b == nil {
		return
	}
	a.logRemote(host, "heartbeat: tunnel dead, reconnecting")
	a.dropRemoteBackend(host, b)
	_, _ = a.ensureRemoteBackend(host)
}

// watchRemotePulse probes every tunnel each tick so waking from sleep
// reconnects on its own, before the next click discovers the closed pipe.
func (a *App) watchRemotePulse() {
	tick := time.NewTicker(remoteHeartbeat)
	defer tick.Stop()
	for range tick.C {
		a.remotesMu.Lock()
		hosts := make([]string, 0, len(a.remotes))
		for h := range a.remotes {
			hosts = append(hosts, h)
		}
		a.remotesMu.Unlock()
		for _, h := range hosts {
			if a.isMachineDisabled(h) {
				continue
			}
			if b := a.remoteBackendFor(h); b != nil && !b.alive() {
				go a.reconnectRemote(h)
			}
		}
	}
}

// remoteStartScript starts the isolated daemon; a second start loses the lock
// and exits, so calling it on every bootstrap is safe.
func remoteStartScript(wsPort int) string {
	cmd := fmt.Sprintf(`CODEBAY_WS_ADDR=127.0.0.1:%d CODEBAY_DATA_DIR="$HOME/.codebay/data" XDG_RUNTIME_DIR="$HOME/.codebay/run" "$HOME/.codebay/codebay-go" --daemon >>"$HOME/.codebay/daemon.log" 2>&1`, wsPort)
	// Some servers kill detached children when the exec session ends, so
	// setsid+nohup dies with the bootstrap call that started it. A live tmux
	// server hosts the daemon in its own session instead; without a server
	// (starting one here would die the same way) fall back to setsid.
	// Guard against killing a healthy daemon started by another client.
	return fmt.Sprintf(`mkdir -p "$HOME/.codebay"; c='%s'; if tmux ls >/dev/null 2>&1; then pgrep -u "$(id -u)" -f "$HOME/.codebay/[c]odebay-go --daemon" >/dev/null 2>&1 || { tmux kill-session -t codebay-daemon 2>/dev/null; tmux new-session -d -s codebay-daemon "$c" 2>/dev/null; }; else setsid nohup sh -c "$c" </dev/null & fi; echo STARTED`, cmd)
}

// linuxArchFromUname maps uname -m output to the bundled linux artifact name.
func linuxArchFromUname(out string) string {
	if strings.Contains(out, "aarch64") || strings.Contains(out, "arm64") {
		return "arm64"
	}
	return "amd64"
}

// remoteHostArch reads the server architecture so the matching daemon rides along.
func remoteHostArch(ctx context.Context, host string) (string, error) {
	out, err := sshOutputRetry(ctx, host, "uname -m")
	if err != nil {
		return "", err
	}
	return linuxArchFromUname(out), nil
}

// remoteDaemonResourceName keeps the original amd64 filename for compatibility.
func remoteDaemonResourceName(arch string) string {
	if arch == "arm64" {
		return "codebay-linux-arm64"
	}
	return "codebay-linux"
}

// remoteDaemonSHA is the build stamp of the bundled daemon, for deciding
// whether the server runs an older one.
func remoteDaemonSHA(arch string) string {
	name := remoteDaemonResourceName(arch) + ".sha256"
	if exe, err := os.Executable(); err == nil {
		if raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "..", "Resources", name)); err == nil {
			return strings.TrimSpace(string(raw))
		}
	}
	for _, rel := range []string{"resources/" + name, "../../resources/" + name} {
		if raw, err := os.ReadFile(rel); err == nil {
			return strings.TrimSpace(string(raw))
		}
	}
	return ""
}

// syncRemoteDaemon ships the bundled daemon when the server's on-disk binary
// is older. Bootstrap calls it, and the explorer's refresh calls it again: an
// upload replaces the file, never the running process, which retires separately.
func (a *App) syncRemoteDaemon(ctx context.Context, host string) (bool, error) {
	arch, err := remoteHostArch(ctx, host)
	if err != nil {
		return false, err
	}
	return a.syncRemoteDaemonFor(ctx, host, arch)
}

func (a *App) syncRemoteDaemonFor(ctx context.Context, host, arch string) (bool, error) {
	local := remoteDaemonSHA(arch)
	if local == "" {
		return false, nil
	}
	remote, _ := sshOutputRetry(ctx, host, `sha256sum "$HOME/.codebay/codebay-go" 2>/dev/null | cut -d' ' -f1`)
	if strings.TrimSpace(remote) == local {
		return false, nil
	}
	if err := a.installRemoteDaemon(host, arch); err != nil {
		return false, err
	}
	// The upload replaced the file, not the process: retire the running one
	// now so the new binary serves this connection instead of the next idle one.
	if b := a.remoteBackendFor(host); b != nil {
		b.staleChecked = false
		a.restartRemoteDaemon(host)
	}
	a.post(func() {
		a.status = t("远程组件已更新，正在重启 daemon", "Remote component updated; restarting daemon")
	})
	return true, nil
}

// restartRemoteDaemon kills the running daemon and starts the bundled binary
// right away. Waiting for idle let an old daemon outlive its replacement for
// hours; live terminals and agent sessions die with it, and the window
// reconnects while history reopens from the adapter store.
func (a *App) restartRemoteDaemon(host string) {
	b := a.remoteBackendFor(host)
	if b == nil || b.wsPort <= 0 {
		return
	}
	restartCtx, restartCancel := context.WithTimeout(context.Background(), a.remoteConnectTimeout())
	defer restartCancel()
	out, _ := sshOutputRetry(restartCtx, host, remoteDaemonStopScript())
	if !strings.HasPrefix(out, "RESTARTED:") {
		// Nothing was retired: keep the live backend instead of reconnecting
		// into the same old daemon (which would loop the stale gate).
		return
	}
	// Close only after the stop landed: a CURRENT answer must leave the
	// registered backend usable, not a closed one every later ensure returns.
	b.closePipes()
	_, _ = sshOutputRetry(restartCtx, host, remoteStartScript(b.wsPort))
	a.remotesMu.Lock()
	delete(a.remotes, host)
	if st := a.remoteStates[host]; st != nil {
		st.connecting = false
		st.err = ""
	}
	a.remotesMu.Unlock()
	a.post(func() {
		a.status = t("远程 daemon 已重启到新版本", "Remote daemon restarted on the new version")
	})
}

// remoteRequiredMethods are the daemon methods this window build calls on a
// remote host. A running daemon missing one is an older binary that outlived
// its replacement on disk: the on-disk checksum alone cannot see it.
var remoteRequiredMethods = []string{
	protocol.MethodAgentStart,
	protocol.MethodAgentQueue,
	protocol.MethodAgentSteer,
	protocol.MethodAgentElicit,
	protocol.MethodAgentStderr,
	protocol.MethodAgentRevert,
	protocol.MethodAgentTurnDiff,
	channelmcp.Method,
	protocol.MethodAgentPendingPerm,
	protocol.MethodAgentsResolve,
	protocol.MethodFilesListDir,
	protocol.MethodFilesStat,
	protocol.MethodFilesRemove,
	protocol.MethodFilesRename,
	protocol.MethodFilesMkdir,
	protocol.MethodFilesCopy,
	protocol.MethodQuotaSnapshot,
}

// remoteDescribeStale reports whether a daemon must retire: its method list
// lacks a method this build needs, or its own binary is older than the bundled
// one — an upload replaces the file on disk but never the running process.
func remoteDescribeStale(methods []string, build, local string) bool {
	have := make(map[string]bool, len(methods))
	for _, m := range methods {
		have[m] = true
	}
	for _, m := range remoteRequiredMethods {
		if !have[m] {
			return true
		}
	}
	if local != "" && build != local {
		return true
	}
	return false
}

// retireStaleRemote retires a running daemon that cannot speak this build's
// methods, right away, and reports whether the caller must reconnect.
func (a *App) retireStaleRemote(host string, b *remoteBackend) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var d protocol.DescribeResult
	if err := b.transport.rpc(ctx, "describe", nil, &d); err != nil {
		return false
	}
	if !remoteDescribeStale(d.Methods, d.Build, remoteDaemonSHA(b.arch)) {
		b.staleChecked = true
		return false
	}
	a.restartRemoteDaemon(host)
	return a.remoteBackendFor(host) == nil
}

// remoteDaemonXZ locates the bundled linux daemon xz package: inside the app
// bundle first, then the repo tree for dev runs and probes.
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

// installRemoteDaemon ships the bundled linux daemon to the server on first
// connect. The binary goes as one scp file: the bridge keeps the channel open
// after the transfer and returns a non-zero status, so the remote checksum, not
// scp's exit code, decides whether the upload landed.
func (a *App) installRemoteDaemon(host, arch string) error {
	target := host
	pkg := remoteDaemonXZ(arch)
	if pkg == "" {
		return fmt.Errorf("%s", t("安装包里缺少 linux 组件，请先 make build", "the bundle carries no linux component; run make build first"))
	}
	data, err := os.ReadFile(pkg)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	const tmp = "/tmp/codebay-install.xz"

	if remote, err := remoteFileSHA(ctx, target, tmp); err == nil && remote == sum {
		a.logRemote(host, "remote component already uploaded")
	} else {
		a.post(func() {
			a.status = fmt.Sprintf(t("上传远程组件 %d KB", "Uploading remote component %d KB"), len(data)/1024)
		})
		a.remoteProgress(host, 0.45, t("上传远程组件", "Uploading remote component"))
		a.logRemote(host, "uploading remote component: %d bytes", len(data))
		var lastErr error
		for attempt := 0; attempt < 2; attempt++ {
			uploadCtx, uploadCancel := context.WithTimeout(ctx, 5*time.Minute)
			scpErr := scpRemoteFile(uploadCtx, target, pkg, tmp)
			uploadCancel()
			// A zero scp status is the strongest signal this bridge gives:
			// its ssh child may stay open and the checksum command may stall.
			// The xz -dc below still validates the whole payload byte for byte.
			if scpErr == nil {
				lastErr = nil
				break
			}
			if remote, hashErr := remoteFileSHA(ctx, target, tmp); hashErr == nil && remote == sum {
				lastErr = nil
				break
			}
			lastErr = scpErr
			a.logRemote(host, "remote component upload attempt %d failed: %v", attempt+1, lastErr)
			time.Sleep(time.Second)
		}
		if lastErr != nil {
			return fmt.Errorf("%s%v", t("传输远程组件失败：", "shipping the remote component failed: "), lastErr)
		}
		a.logRemote(host, "remote component uploaded in %d bytes", len(data))
	}
	a.post(func() { a.status = t("安装远程组件…", "Installing remote component...") })
	a.remoteProgress(host, 0.6, t("安装远程组件", "Installing remote component"))
	// Write beside then rename: a running daemon holds its inode, and rename
	// replaces the directory entry without touching the live process. The
	// bridge often keeps the ssh channel open after the command ends, so wait
	// for its marker instead of for ssh to exit.
	installCtx, installCancel := context.WithTimeout(ctx, 2*time.Minute)
	out, err := sshOutputUntil(installCtx, target, `mkdir -p "$HOME/.codebay"; xz -dc /tmp/codebay-install.xz > "$HOME/.codebay/codebay-go.new" && chmod +x "$HOME/.codebay/codebay-go.new" && mv -f "$HOME/.codebay/codebay-go.new" "$HOME/.codebay/codebay-go" && rm -f /tmp/codebay-install.xz && echo INSTALLED`, "INSTALLED")
	installCancel()
	// Some servers wrap mv/rm with verbose wrappers: look for the marker line
	// instead of comparing the whole output.
	if err != nil || !strings.Contains(out, "INSTALLED") {
		return fmt.Errorf("%s%v (out=%q)", t("服务器安装远程组件失败：", "the server failed to install the remote component: "), err, out)
	}
	a.post(func() { a.status = t("远程组件已安装", "Remote component installed") })
	a.remoteCache.Put("boot", host, "1")
	return nil
}

// remoteFileSHA returns the remote sha256 of path, or "" when it is absent.
func remoteFileSHA(ctx context.Context, target, path string) (string, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	script := fmt.Sprintf("if [ -f %s ]; then sha256sum %s | cut -d' ' -f1; else echo MISSING; fi; echo CODEBAY_SHA_DONE", path, path)
	out, err := sshOutputUntil(checkCtx, target, script, "CODEBAY_SHA_DONE")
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

// scpBaseArgs is one transfer's own connection. ControlPath=none: a
// multiplexed scp hands the copy to the master and exits, which looks like a
// failure while the file is still in flight.
func scpBaseArgs(target string) []string {
	_, port := launch.SplitSSHPort(target)
	args := append(sshBatchMode(target),
		"-O", "-q",
		"-o", "StrictHostKeyChecking="+sshHostKeyPolicy(),
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(),
		"-o", "ControlPath=none",
	)
	if port != "" {
		args = append(args, "-P", port)
	}
	return args
}

// scpArgs copies one file to target. The remote operand crosses a shell on
// the far side, so it is quoted.
func scpArgs(target, local, remote string) []string {
	host, _ := launch.SplitSSHPort(target)
	return append(scpBaseArgs(target), local, host+":"+shellQuote(remote))
}

// scpFetchArgs copies one file down from target: the same transfer with the
// operands reversed.
func scpFetchArgs(target, remote, local string) []string {
	host, _ := launch.SplitSSHPort(target)
	return append(scpBaseArgs(target), host+":"+shellQuote(remote), local)
}

func scpRemoteFile(ctx context.Context, target, local, remote string) error {
	return scpTransfer(ctx, target, scpArgs(target, local, remote))
}

// scpFetchFile downloads one remote file to a local path.
func scpFetchFile(ctx context.Context, target, remote, local string) error {
	return scpTransfer(ctx, target, scpFetchArgs(target, remote, local))
}

func scpTransfer(ctx context.Context, target string, args []string) error {
	// Stderr goes to a file, not a pipe: the bridge can orphan scp's ssh child,
	// and a pipe held by that orphan would keep Run waiting after scp exited.
	f, err := os.CreateTemp("", "cb-scp-err-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.CommandContext(ctx, "scp", args...)
	sshAskpassEnv(cmd, target)
	setProcessGroup(cmd)
	cmd.Stderr = f
	runErr := cmd.Run()
	// A killed scp leaves its ssh child holding the bridge session open, and
	// that one stuck session stalls every other channel through the bridge;
	// kill the whole group so the next attempt starts on a healthy bridge.
	killProcessGroup(cmd)
	if runErr != nil {
		if raw, _ := os.ReadFile(f.Name()); len(raw) > 0 {
			return fmt.Errorf("scp: %w: %s", runErr, truncateTail(string(raw), 300))
		}
		return fmt.Errorf("scp: %w", runErr)
	}
	return nil
}

// remoteStagingPath is where a downloaded remote file lands on this Mac: a
// per-project mirror of the remote relative path, swept by age at startup.
func (a *App) remoteStagingPath(p projects.Project, rel string) string {
	return filepath.Join(paths.DataDir(), "remote-files", p.ID, filepath.FromSlash(rel))
}

// fetchRemoteToStaging copies one remote file down beside the app's data, so
// the clipboard, an external app or a save dialog can hold a real local file.
func (a *App) fetchRemoteToStaging(ctx context.Context, p projects.Project, rel string) (string, error) {
	local := a.remoteStagingPath(p, rel)
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		return "", err
	}
	if err := scpFetchFile(ctx, p.Remote, filepath.Join(p.Path, filepath.FromSlash(rel)), local); err != nil {
		return "", err
	}
	return local, nil
}

// sweepRemoteStaging drops downloaded copies older than a day: they exist to
// hand a file to the clipboard or an external app, not to archive it.
// shortcut: mtime-only sweep; a copy still referenced can be swept -- add
// reference counting if that ever bites.
func sweepRemoteStaging() {
	root := filepath.Join(paths.DataDir(), "remote-files")
	cutoff := time.Now().Add(-24 * time.Hour)
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, serr := d.Info(); serr == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(p)
		}
		return nil
	})
}

// sshArgs is the non-interactive ssh invocation for a destination that may
// carry a :port suffix. All execs multiplex over one ControlMaster connection:
// some bridges stall for tens of seconds per new connection, but carry a
// established one reliably.
func sshArgs(dest string) []string {
	// The destination stays as typed: ssh resolves ~/.ssh/config itself, so
	// User, IdentityFile and ProxyJump apply. Expanding an alias to its
	// HostName here would drop the Host block — ssh re-matches the bare
	// address, finds nothing, and logs in as the local user.
	args := append(sshBatchMode(dest),
		"-o", "StrictHostKeyChecking="+sshHostKeyPolicy(),
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(),
		"-o", "ServerAliveInterval=30",
		// Thin pipes: compress the whole channel in both directions — RPC
		// answers, terminal streams and install chunks alike — instead of
		// inventing a binary protocol beside the JSON one.
		"-o", "Compression=yes",
		// Client-only: the master is started separately with its stdio on
		// /dev/null, so it can never hold a call's output pipe.
		"-o", "ControlMaster=no",
		"-o", "ControlPath="+sshControlPath(dest),
	)
	h, port := launch.SplitSSHPort(dest)
	if port != "" {
		args = append(args, "-p", port)
	}
	return append(args, h)
}

// remoteConnectTimeout is how long one bootstrap gets before it gives up: the
// settings' remote.connectTimeoutSeconds, floored so a bridge's slow first
// connection is not cut off mid-handshake.
func (a *App) remoteConnectTimeout() time.Duration {
	seconds := settingsInt(a.settingsValues, defaultRemoteConnectSeconds, "remote", "connectTimeoutSeconds")
	return time.Duration(settingsClamp(float64(seconds), remoteConnectMin, remoteConnectMax)) * time.Second
}

const (
	defaultRemoteConnectSeconds = 60
	remoteConnectMin            = 5
	remoteConnectMax            = 600
	// The handshake probe is short: a bridge that cannot carry the channel
	// answers nothing, so waiting the full connect budget only delays the
	// fallback that works.
	remoteLongProbeTimeout = 4 * time.Second
)

// sshConnectTimeoutSeconds is the same budget for ssh's own TCP handshake.
func sshConnectTimeoutSeconds() string {
	return strconv.Itoa(defaultRemoteConnectSeconds)
}

// sshHostKeyPolicy is what ssh does with an unknown or changed host key.
// accept-new trusts a host the user just named but still refuses a changed
// key; yes never asks; ask leaves the whole decision to ssh and its
// /dev/tty, which a windowed app does not have — so it degrades to accept-new.
func sshHostKeyPolicy() string {
	switch settingsString(currentRemoteSettings, "hostKeyPolicy") {
	case "yes":
		return "yes"
	case "ask":
		return "ask"
	}
	return "accept-new"
}

// currentRemoteSettings is the live settings document the ssh argv builders
// read; the builders run deep inside goroutines without an App in reach.
var currentRemoteSettings map[string]any

// sshControlPathCache memoises the resolved socket per host: ssh -G is a
// subprocess we only want to pay once per host.
var sshControlPathCache sync.Map

// sshControlPath is the local socket for the master connection. Prefer the
// ControlPath the user's ssh config declares, so every ssh consumer — the app's
// execs and Mutagen, which reads the same config — rides one authenticated
// master instead of Mutagen trying (and failing) to password-auth on its own.
// Hosts with no configured ControlPath fall back to a short temp name.
func sshControlPath(host string) string {
	if v, ok := sshControlPathCache.Load(host); ok {
		return v.(string)
	}
	path := tempSSHControlPath(host)
	// Probe the real system ssh, not whatever "ssh" is first on PATH: tests stub
	// ssh with scripts, and a stub must not answer (or stall) the config probe.
	probe := "ssh"
	if _, err := os.Stat("/usr/bin/ssh"); err == nil {
		probe = "/usr/bin/ssh"
	}
	// Bound the probe: under load a slow ssh -G must not eat the caller's whole
	// connect budget; on timeout the temp socket name is the fallback.
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer probeCancel()
	if out, err := exec.CommandContext(probeCtx, probe, "-G", host).Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "controlpath ") {
				if cp := strings.TrimSpace(strings.TrimPrefix(line, "controlpath ")); cp != "" && cp != "none" {
					path = cp
				}
			}
		}
	}
	sshControlPathCache.Store(host, path)
	return path
}

// tempSSHControlPath is a short local socket name for hosts whose ssh config
// declares no ControlPath.
func tempSSHControlPath(host string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, host)
	return filepath.Join(os.TempDir(), "cb-ssh-"+safe)
}

// sshMasterMu serialises master setup: two windows opening at once must not
// race to bind the same control socket.
var sshMasterMu sync.Mutex

// sshMasterAlive probes an existing master without waiting on a dead one.
func sshMasterAlive(ctx context.Context, path, host string) bool {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	check := exec.CommandContext(probeCtx, "ssh", "-o", "ControlPath="+path, "-O", "check", host)
	check.Stdout, check.Stderr = nil, nil
	return check.Run() == nil
}

// ensureSSHMaster brings up the multiplexing master once; every later exec
// rides it instead of paying the bridge's per-connection setup. The master's
// stderr goes to a file so a refused or changed host key reaches the banner
// instead of vanishing into /dev/null.
func ensureSSHMaster(ctx context.Context, host string, budget time.Duration) error {
	sshMasterMu.Lock()
	defer sshMasterMu.Unlock()

	path := sshControlPath(host)
	h, port := launch.SplitSSHPort(host)
	// ssh -N -f does not replace an existing socket: it prints "disabling
	// multiplexing" and leaves an extra, unused master behind. Reuse the live
	// one, and clear a stale socket before starting a fresh master.
	if sshMasterAlive(ctx, path, h) {
		return nil
	}
	_ = os.Remove(path)
	args := append(sshBatchMode(host),
		"-o", "StrictHostKeyChecking="+sshHostKeyPolicy(),
		"-o", "ConnectTimeout="+sshConnectTimeoutSeconds(),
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
	sshAskpassEnv(cmd, host)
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
		return fmt.Errorf("%s%s", t("SSH 主连接建立失败", "the SSH master connection did not come up"), sshDiagnosticsHint(diagPath))
	}
	// ssh -f exits only after authentication: a non-zero status means the
	// master never started, so report it instead of polling until the budget.
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%s%s", t("SSH 主连接建立失败", "the SSH master connection did not come up"), sshDiagnosticsHint(diagPath))
	}
	wait := budget
	if wait <= 0 {
		wait = 25 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		if sshMasterAlive(ctx, path, h) {
			return nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("%s%s", t("SSH 主连接建立失败", "the SSH master connection did not come up"), sshDiagnosticsHint(diagPath))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// sshDiagnostics opens the file ssh's own words go to, so a failed master can
// quote them: a changed host key says so there and nowhere else.
func sshDiagnostics() (*os.File, string) {
	f, err := os.CreateTemp("", "cb-ssh-diag-")
	if err != nil {
		devnull, _ := os.OpenFile(os.DevNull, os.O_RDWR, 0)
		return devnull, ""
	}
	return f, f.Name()
}

// sshDiagnosticsHint is what ssh said, for a failure banner. Keep every line:
// the last one ("Permission denied (publickey,password).") names the offered
// auth methods, while the first is only the retry prompt.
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
	return "：" + strings.Join(lines, " ")
}

// sshOutputRetry bounds each exec attempt. Some bridges accept a command and
// then never close the channel; a single shared deadline would let one stalled
// command consume the whole bootstrap budget.
func sshOutputRetry(ctx context.Context, host, script string) (string, error) {
	var out string
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		out, err = sshOutput(attemptCtx, host, script)
		cancel()
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return out, err
		}
		time.Sleep(300 * time.Millisecond)
	}
	return out, err
}

// sshDoneMarker ends every exec script: the bridge delivers output but often
// never closes the channel, so completion must not wait for ssh to exit.
const sshDoneMarker = "CODEBAY_SSH_DONE"

func sshOutput(ctx context.Context, host, script string) (string, error) {
	out, err := sshOutputUntil(ctx, host, script+"\necho "+sshDoneMarker, sshDoneMarker)
	if i := strings.Index(out, sshDoneMarker); i >= 0 {
		out = out[:i]
	}
	return out, err
}

// sshOutputUntil returns as soon as marker appears in the command's stdout.
// Some SSH bridges keep the channel open after the remote shell has finished,
// so waiting for ssh to exit stalls every chunk of a large upload.
func sshOutputUntil(ctx context.Context, host, script, marker string) (string, error) {
	f, err := os.CreateTemp("", "cb-ssh-out-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cmd := exec.CommandContext(ctx, "ssh", append(sshArgs(host), script)...)
	sshAskpassEnv(cmd, host)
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

// fileService is the project browser's surface: the local implementation reads
// this machine, the remote one asks the server daemon over RPC.
type fileService interface {
	List(ctx context.Context, directory string) (files.Tree, error)
	ListDir(ctx context.Context, directory, path string) ([]files.Entry, error)
	Search(ctx context.Context, directory, query string, paths []string) (files.Matches, error)
	Read(ctx context.Context, directory, path string) (files.Text, error)
	ReadBase64(ctx context.Context, directory, path string) (string, error)
	Write(ctx context.Context, directory, path, text string) error
	Stat(ctx context.Context, directory, path string) (files.Info, error)
	Remove(ctx context.Context, directory, path string) error
	Rename(ctx context.Context, directory, from, to string) error
	Mkdir(ctx context.Context, directory, path string) error
	Copy(ctx context.Context, directory, from, to string) error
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

func (r remoteFiles) ListDir(ctx context.Context, dir, path string) ([]files.Entry, error) {
	var out []files.Entry
	err := r.d.rpc(ctx, protocol.MethodFilesListDir, map[string]any{"directory": dir, "path": path}, &out)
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

func (r remoteFiles) ReadBase64(ctx context.Context, dir, path string) (string, error) {
	var out files.Text
	err := r.d.rpc(ctx, protocol.MethodFilesRead, map[string]any{"directory": dir, "path": path, "base64": true}, &out)
	return out.Data, err
}

func (r remoteFiles) Stat(ctx context.Context, dir, path string) (files.Info, error) {
	var out files.Info
	err := r.d.rpc(ctx, protocol.MethodFilesStat, map[string]any{"directory": dir, "path": path}, &out)
	var pe *protocol.Error
	if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound {
		return files.Info{}, files.ErrNotFound
	}
	return out, err
}

func (r remoteFiles) Remove(ctx context.Context, dir, path string) error {
	return r.d.rpc(ctx, protocol.MethodFilesRemove, map[string]any{"directory": dir, "path": path}, nil)
}

func (r remoteFiles) Rename(ctx context.Context, dir, from, to string) error {
	return r.d.rpc(ctx, protocol.MethodFilesRename, map[string]any{"directory": dir, "from": from, "to": to}, nil)
}

func (r remoteFiles) Mkdir(ctx context.Context, dir, path string) error {
	return r.d.rpc(ctx, protocol.MethodFilesMkdir, map[string]any{"directory": dir, "path": path}, nil)
}

func (r remoteFiles) Copy(ctx context.Context, dir, from, to string) error {
	return r.d.rpc(ctx, protocol.MethodFilesCopy, map[string]any{"directory": dir, "from": from, "to": to}, nil)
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
