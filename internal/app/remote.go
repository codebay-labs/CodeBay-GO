package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// remoteBackend is one server's daemon reached through the local daemon's
// HostRouter tunnel: the same binary as the local daemon, so every workspace
// RPC (files, git, terminals, agents, history) works on the server unchanged.
type remoteBackend struct {
	host      string
	arch      string
	transport *daemonTransport
	agent     *agentClient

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
// has no backend yet: connecting, password challenge or the last bootstrap
// error. It mirrors the daemon HostRouter's HostStatus for the UI.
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
	// challengeID and attempt identify the daemon password challenge this
	// state mirrors; answers and late callbacks are matched against them.
	challengeID string
	attempt     uint64
	// pwErr is the last submit error shown under the password field;
	// pwSubmitting disables duplicate submits while the daemon verifies.
	pwErr        string
	pwSubmitting bool
	// declined records that the user cancelled the daemon password challenge.
	// Automatic kicks stay quiet until an explicit retry clears it: the
	// daemon will not re-prompt on its own after a decline.
	declined bool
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

// remoteInstalled reports whether a bootstrap ever connected this host: such
// hosts reconnect behind the workspace instead of a loading page.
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

// kickRemoteConnect starts one bootstrap off the render thread. It stays quiet
// while a password challenge is pending or was declined: only an explicit
// retry (retryRemoteConnect / connectMachine) may ask the daemon again.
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
	if st.askPassword || st.declined {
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

// retryRemoteConnect clears the last failure and password decline, then asks
// the daemon to connect this host again.
func (a *App) retryRemoteConnect(host string) {
	a.remotesMu.Lock()
	a.remoteMaps()
	if st := a.remoteStates[host]; st != nil {
		st.err = ""
		st.connecting = false
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.queued = false
		st.frac, st.step = 0, ""
	}
	delete(a.pwModalAsked, host)
	if a.pwModalHost == host {
		a.pwModalHost = ""
	}
	a.remotesMu.Unlock()
	a.kickRemoteConnect(host)
}

// ensureRemoteBackend makes sure the local daemon's HostRouter has a live link
// to host and returns the tunnel-backed backend. The daemon owns SSH, daemon
// install/sync, retries and progress; this side only mirrors state and dials
// the local tunnel socket for the workspace clients.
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
		if b.alive() {
			return b, nil
		}
		// A sleep-killed tunnel: drop the corpse and dial a fresh one instead
		// of handing every caller a closed pipe.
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
	if st.askPassword {
		a.remotesMu.Unlock()
		return nil, errSSHPasswordPending
	}
	if st.declined {
		a.remotesMu.Unlock()
		return nil, errors.New(hostErrorReasonText("auth_cancelled", ""))
	}
	boot := &remoteBoot{done: make(chan struct{})}
	a.remoteBoots[host] = boot
	st.connecting = true
	st.queued = false
	st.frac, st.step = 0, ""
	st.err = ""
	a.remotesMu.Unlock()
	a.wakeAgentPulse()

	// The hosts.connect round trip can wait for SSH, daemon install and a
	// remote restart; it runs without the lock so the render thread gets nil
	// instead of freezing behind the handshake.
	a.logRemote(host, "connect start")
	b, err := a.bootstrapRemote(host)
	if err != nil {
		if errors.Is(err, errSSHPasswordPending) {
			a.logRemote(host, "waiting for SSH password")
		} else {
			a.logRemote(host, "connect failed: %v", err)
			if tail := a.remoteDaemonLogTail(host); tail != "" {
				a.logRemote(host, "daemon log tail:\n%s", tail)
			}
		}
	} else {
		a.logRemote(host, "connect ok")
		a.loadRemoteSettings(host, b)
	}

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
		a.invalidateMainWindow()
		return nil, errMachineDisabled
	}
	boot.b = b
	boot.err = err
	if err != nil {
		if errors.Is(err, errSSHPasswordPending) {
			// Keep the pending challenge mirrored by the host events.
			st.askPassword = true
			st.err = err.Error()
		} else {
			st.err = err.Error()
		}
	} else {
		st.err = ""
		st.askPassword = false
		st.challengeID = ""
		st.pwErr = ""
		st.pwSubmitting = false
		st.declined = false
		st.frac, st.step = 1, ""
		b.lastAlive.Store(time.Now().UnixNano())
		a.remotes[host] = b
		go a.sweepStaleAgentSessions(b.agent)
	}
	close(boot.done)
	a.remotesMu.Unlock()
	a.invalidateMainWindow()
	if err == nil {
		a.remoteCache.Put("boot", host, "1")
		a.runs.UseRemoteDaemon(host, b.transport)
		// Shared mounts come up with the remote connection: the daemon link is
		// proven live here, so the mount never races the SSH handshake.
		for _, p := range a.projectList {
			if p.Remote == host && p.Shared {
				go a.mountProjectVFS(p)
			}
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

// bootstrapRemote asks the daemon to bring the host link up and dials the
// local tunnel socket once the daemon reports it connected.
func (a *App) bootstrapRemote(host string) (*remoteBackend, error) {
	status, err := a.connectHostStatus(host)
	if err != nil {
		return nil, errors.New(a.hostConnectErrorText(err))
	}
	if status.Disabled || status.State == protocol.HostStateDisabled {
		return nil, errMachineDisabled
	}
	if status.Auth.Pending || (status.Error != nil && status.Error.Reason == "auth_required") {
		a.mirrorHostStatus(host, status)
		return nil, errSSHPasswordPending
	}
	if status.Auth.Declined || (status.Error != nil && status.Error.Reason == "auth_cancelled") {
		a.mirrorHostStatus(host, status)
		return nil, errors.New(a.hostStatusErrorText(status))
	}
	if !status.Connected {
		a.mirrorHostStatus(host, status)
		return nil, errors.New(a.hostStatusErrorText(status))
	}
	a.mirrorHostStatus(host, status)
	return a.dialTunnelBackend(host, status)
}

// connectHostStatus reads the daemon's current view of host and, when it is
// not already connected or waiting for a password, asks it to connect. The app
// timeout outlasts the daemon's own connect budget so a slow first install is
// not cut off by the app.
func (a *App) connectHostStatus(host string) (protocol.HostStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteHostConnectTimeout)
	defer cancel()
	var status protocol.HostStatus
	if err := a.daemonCall(ctx, protocol.MethodHostsStatus, protocol.HostsHostParams{Host: host}, &status); err == nil {
		if status.Connected || status.Auth.Pending || status.Auth.Declined || status.Disabled || status.State == protocol.HostStateDisabled {
			return status, nil
		}
	} else if protocolErrorReason(err) == "not_configured" {
		return status, err
	}
	var out protocol.HostStatus
	if err := a.daemonCall(ctx, protocol.MethodHostsConnect, protocol.HostsConnectParams{Host: host}, &out); err != nil {
		if protocolErrorReason(err) == "auth_required" {
			if st, serr := a.fetchHostStatus(host); serr == nil && (st.Auth.Pending || (st.Error != nil && st.Error.Reason == "auth_required")) {
				return st, nil
			}
			return protocol.HostStatus{
				Host:  host,
				State: protocol.HostStateFailed,
				Error: &protocol.HostError{Code: protocol.CodeHostUnavailable, Reason: "auth_required", Message: err.Error()},
				Auth:  protocol.HostAuth{Pending: true},
			}, nil
		}
		return status, err
	}
	return out, nil
}

// fetchHostStatus reads one host's status with a short timeout.
func (a *App) fetchHostStatus(host string) (protocol.HostStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var st protocol.HostStatus
	err := a.daemonCall(ctx, protocol.MethodHostsStatus, protocol.HostsHostParams{Host: host}, &st)
	return st, err
}

// dialTunnelBackend builds the workspace clients on top of the daemon's local
// tunnel socket. Every tunnel connection is byte-forwarded to a remote
// `--daemon-stdio` link, so the existing local client code works unchanged.
func (a *App) dialTunnelBackend(host string, status protocol.HostStatus) (*remoteBackend, error) {
	sock := status.Tunnel
	if sock == "" {
		sock = paths.HostTunnelSocket(host)
	}
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		conn, err := dialHostTunnel(ctx, sock)
		if err != nil {
			return nil, err
		}
		return newDaemonClient(ctx, conn)
	})
	agent, err := dialAgentClientWith(func() (*ipc.Client, error) {
		conn, err := dialHostTunnel(context.Background(), sock)
		if err != nil {
			return nil, err
		}
		return ipc.NewClient(conn), nil
	}, func(ev protocol.Event) {
		a.post(func() { a.applyAgentEvent(ev) })
	})
	if err != nil {
		transport.closeAll()
		return nil, fmt.Errorf("%s%v", t("连接服务器 daemon 失败：", "cannot reach the server daemon: "), err)
	}
	a.logRemote(host, "tunnel connected (arch %s)", status.Arch)
	return &remoteBackend{host: host, arch: status.Arch, transport: transport, agent: agent}, nil
}

func dialHostTunnel(ctx context.Context, sock string) (net.Conn, error) {
	d := net.Dialer{}
	return d.DialContext(ctx, "unix", sock)
}

// closeRemotes ends the tunnels when the window quits; the server daemons keep
// their sessions, exactly like the local one.
func (a *App) closeRemotes() {
	// Unmount shared directories before the tunnels drop: the remote agent
	// exits on unmount, so nothing stays mounted against a dead socket.
	for _, id := range a.vfsProjectIDs() {
		a.unmountProjectVFS(id)
	}
	a.remotesMu.Lock()
	hosts := make([]string, 0, len(a.remotes))
	for host := range a.remotes {
		hosts = append(hosts, host)
	}
	a.remotesMu.Unlock()
	for _, host := range hosts {
		a.closeRemote(host)
	}
}

// closeRemote drops one host's backend and local connection state. The daemon
// link itself stays up: other projects may still list the host, and the
// HostRouter owns the SSH link lifetime.
func (a *App) closeRemote(host string) {
	a.remotesMu.Lock()
	b := a.remotes[host]
	delete(a.remotes, host)
	delete(a.remoteStates, host)
	if a.pwModalHost == host {
		a.pwModalHost = ""
	}
	delete(a.pwModalAsked, host)
	delete(a.remoteBoots, host)
	a.remotesMu.Unlock()
	if b != nil {
		b.closePipes()
	}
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
	})
}

// dropRemoteBackend unregisters a dead backend and closes its pipes; the next
// ensure dials a replacement. Remote LSP sessions for this host rode the same
// tunnel, so drop dead ones too so open tabs recover automatically.
func (a *App) dropRemoteBackend(host string, b *remoteBackend) {
	a.remotesMu.Lock()
	if a.remotes[host] == b {
		delete(a.remotes, host)
	}
	a.remotesMu.Unlock()
	b.closePipes()
	a.post(func() { a.dropRemoteLSPWorkspaces(host) })
}

// reconnectRemote drops one host's dead tunnel and dials it again.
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
// reconnects on its own, before the next click discovers the closed pipe. It
// also resyncs the daemon's host list to pick up links opened elsewhere.
func (a *App) watchRemotePulse() {
	tick := time.NewTicker(remoteHeartbeat)
	defer tick.Stop()
	for range tick.C {
		a.syncHostStates()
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

// remoteHostConnectTimeout bounds the app's hosts.connect round trip. The
// daemon has its own connect budget; this context has to outlast it. It is
// deliberately much longer than the 10s local RPC timeout: a first connect may
// wait for SSH, install the remote daemon and restart it.
const remoteHostConnectTimeout = 4 * time.Minute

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
)

// filesFor resolves a project's file service. An unknown project fails closed:
// the desktop has no project root to read on its own.
func (a *App) filesFor(projectID string) fileService {
	if p, ok := a.project(projectID); ok {
		return a.filesForProject(p)
	}
	return unavailableFiles{err: fmt.Errorf("%s: %w", projectID, errProjectUnavailable)}
}

// filesForProject returns the RPC-backed file service for one project. Local
// and remote projects share the adapter; only the host field differs.
func (a *App) filesForProject(p projects.Project) fileService {
	return daemonFiles{a: a, host: p.Remote}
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
