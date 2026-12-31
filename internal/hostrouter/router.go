// Package hostrouter owns every SSH host link managed by the local daemon.
// It keeps per-host attempt state, password challenges, connection logs,
// stdio IPC links to the remote daemon, local tunnel sockets and the channel
// domain operations that run on remote hosts.
package hostrouter

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// ErrPasswordRequired is returned by the connection transport when SSH needs
// an interactive password before the remote daemon can be reached.
var ErrPasswordRequired = errors.New("ssh password required")

// Options configures a daemon-hosted host router.
type Options struct {
	Settings *settings.Store
	// OnEvent receives passive channel events forwarded from remote daemons.
	OnEvent func(kind string, payload any)
	// OnTool handles channel MCP tool calls executed on a remote host.
	OnTool func(remote string, ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result
	// OnInputChanged is called when pending approvals/elicitations change.
	OnInputChanged func(topicID string)
	// OnHostEvent receives host.* events (status, progress, auth, log) and
	// host-scoped remote events re-emitted locally with the host attached.
	OnHostEvent func(kind string, payload any)
	// DialHost opens the call/events IPC clients for a host. It is primarily a
	// test seam; nil selects the SSH stdio transport.
	DialHost func(ctx context.Context, host string) (func() (*ipc.Client, error), func(), error)
	// OpenStdioConn opens one plain byte stream to the remote daemon for tunnel
	// forwarding. Nil selects the SSH stdio transport.
	OpenStdioConn func(ctx context.Context, host string) (net.Conn, error)
	// AuthProbe verifies an SSH password before it is accepted. Nil uses SSH.
	AuthProbe func(ctx context.Context, host, password string) error
	// RememberPassword persists a verified password (for example in the macOS
	// Keychain). Nil uses the platform keychain implementation.
	RememberPassword func(host, password string) error
	// KnownHosts returns additional configured hosts (settings, projects,
	// channels). It must not call back into the router.
	KnownHosts func() []string
	// TunnelSocket overrides the local tunnel socket path. Nil uses
	// paths.HostTunnelSocket.
	TunnelSocket func(host string) string
	// PulseInterval controls heartbeat and failed-host retry cadence. Zero uses
	// 15s; a negative value disables heartbeat and automatic reconnection.
	PulseInterval time.Duration
	// ReconnectDelay is the pause before reconnecting a dropped link.
	ReconnectDelay time.Duration
	// ConnectTimeout bounds one connection attempt. Zero reads the remote
	// connect timeout setting (60s default).
	ConnectTimeout time.Duration
	// LogCapacity is the per-host ring buffer size. Zero uses 500 lines.
	LogCapacity int
}

// HostStatus is the legacy status shape consumed by agent options and quota
// coordination. HostStatus in protocol carries the richer hosts.* state.
type HostStatus struct {
	Host         string `json:"host"`
	Connected    bool   `json:"connected"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Error        string `json:"error,omitempty"`
}

type connectFlight struct {
	attempt uint64
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	link    *hostLink
	err     error
}

type passwordChallenge struct {
	id      string
	attempt uint64
}

type hostState struct {
	state     protocol.HostConnectionState
	attempt   uint64
	progress  protocol.HostProgress
	installed bool
	arch      string
	home      string
	version   string
	err       *protocol.HostError
	auth      protocol.HostAuth
	declined  bool
	stopped   bool
	// autoRetryDisabled suppresses pulse retries for permanent SSH failures
	// such as host key verification failures until an explicit connect/retry.
	autoRetryDisabled bool
	link              *hostLink
	flight            *connectFlight
	challenge         *passwordChallenge
	tunnel            *hostTunnel
	verifying         bool
	verifyCancel      context.CancelFunc
	retryCount        int
	nextRetry         time.Time
	logs              []string
}

type pendingLog struct {
	host    string
	attempt uint64
	lines   []string
}

// Router is the single owner of remote SSH hosts inside the daemon.
type Router struct {
	opts     Options
	askpass  *askpassBroker
	sshMutex sync.Mutex

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once

	mu              sync.Mutex
	closed          bool
	configuredHosts map[string]struct{}
	knownHosts      map[string]struct{}
	disabledHosts   map[string]bool
	hosts           map[string]*hostState
	routers         map[string]*channelmcp.Router
	sessions        map[string]*remoteSession
	pendingLogs     []pendingLog
	challengeSeq    uint64

	startOnce sync.Once
}

// New creates a Router. Background loops start lazily on the first host
// operation or explicit Start call.
func New(opts Options) *Router {
	if opts.PulseInterval == 0 {
		opts.PulseInterval = 15 * time.Second
	}
	if opts.ReconnectDelay == 0 {
		opts.ReconnectDelay = 1500 * time.Millisecond
	}
	if opts.LogCapacity <= 0 {
		opts.LogCapacity = 500
	}
	disabled := map[string]bool{}
	for _, h := range disabledHostsFromSettings(opts.Settings) {
		if valid, err := ValidateHost(h); err == nil {
			disabled[valid] = true
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Router{
		opts:            opts,
		askpass:         newAskpassBroker(),
		ctx:             ctx,
		cancel:          cancel,
		configuredHosts: map[string]struct{}{},
		knownHosts:      map[string]struct{}{},
		disabledHosts:   disabled,
		hosts:           map[string]*hostState{},
		routers:         map[string]*channelmcp.Router{},
		sessions:        map[string]*remoteSession{},
	}
	if opts.KnownHosts != nil {
		for _, raw := range opts.KnownHosts() {
			if h, err := ValidateHost(raw); err == nil {
				r.configuredHosts[h] = struct{}{}
			}
		}
	}
	return r
}

func disabledHostsFromSettings(store *settings.Store) []string {
	if store == nil {
		return nil
	}
	doc, err := store.Load()
	if err != nil {
		return nil
	}
	return settingHostList(doc.Values, SettingDisabledMachineHosts)
}

// Start runs the heartbeat and log flushing loops. It is safe to call more
// than once; Router also starts them on demand.
func (r *Router) Start() {
	r.startLoops()
}

func (r *Router) startLoops() {
	r.startOnce.Do(func() {
		r.wg.Add(1)
		go r.logLoop()
		if r.opts.PulseInterval > 0 {
			r.wg.Add(1)
			go r.pulseLoop()
		}
	})
}

// SyncKnownHosts replaces the configured (not-yet-activated) known host set.
func (r *Router) SyncKnownHosts(hosts []string) {
	next := map[string]struct{}{}
	for _, raw := range hosts {
		if h, err := ValidateHost(raw); err == nil {
			next[h] = struct{}{}
		}
	}
	r.mu.Lock()
	r.configuredHosts = next
	r.mu.Unlock()
}

// AddKnownHost registers one validated host as configured so CallHost and the
// hosts.* RPCs accept it.
func (r *Router) AddKnownHost(host string) error {
	h, err := ValidateHost(host)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.configuredHosts[h] = struct{}{}
	r.mu.Unlock()
	return nil
}

// SyncDisabledHosts updates the disabled host set. Newly disabled hosts lose
// their links and tunnels, pending challenges and retry state.
func (r *Router) SyncDisabledHosts(hosts []string) {
	next := map[string]bool{}
	for _, raw := range hosts {
		if h, err := ValidateHost(raw); err == nil {
			next[h] = true
		}
	}
	type change struct {
		host   string
		status protocol.HostStatus
		closed *hostAuthEvent
	}
	var changes []change
	var links []*hostLink
	var tunnels []*hostTunnel
	var flights []*connectFlight

	r.mu.Lock()
	prev := r.disabledHosts
	r.disabledHosts = next
	affected := map[string]bool{}
	for h := range next {
		affected[h] = true
	}
	for h := range prev {
		if !next[h] {
			affected[h] = true
		}
	}
	for h := range affected {
		st := r.hosts[h]
		if st == nil {
			continue
		}
		if next[h] {
			delete(r.knownHosts, h)
			if st.auth.Pending {
				ev := &hostAuthEvent{Host: h, Attempt: st.attempt, ChallengeID: st.auth.ChallengeID, Kind: st.auth.Kind, Reason: "cancelled"}
				st.auth = protocol.HostAuth{Attempt: st.attempt, Declined: true}
				st.declined = true
				changes = append(changes, change{host: h, closed: ev})
			}
			if st.flight != nil {
				flights = append(flights, st.flight)
				st.flight = nil
			}
			if st.link != nil {
				links = append(links, st.link)
				st.link = nil
			}
			if st.tunnel != nil {
				tunnels = append(tunnels, st.tunnel)
				st.tunnel = nil
			}
			st.attempt++
			st.challenge = nil
			st.state = protocol.HostStateDisabled
			st.err = disabledError(h)
			st.progress = protocol.HostProgress{}
			st.autoRetryDisabled = false
			st.retryCount = 0
			st.nextRetry = time.Time{}
			st.logs = nil
			changes = append(changes, change{host: h, status: r.statusLocked(h, st, false)})
			continue
		}
		// Re-enabled: keep it idle until an explicit connect.
		if st.state == protocol.HostStateDisabled {
			st.state = protocol.HostStateDisconnected
			st.err = nil
			st.auth = protocol.HostAuth{}
			st.declined = false
			changes = append(changes, change{host: h, status: r.statusLocked(h, st, false)})
		}
	}
	r.mu.Unlock()

	for _, f := range flights {
		f.cancel()
	}
	for _, t := range tunnels {
		t.Close()
	}
	for _, l := range links {
		l.Close()
	}
	for _, c := range changes {
		if c.closed != nil {
			r.emitHostEvent(protocol.EventHostAuthClosed, c.closed)
		}
		if c.status.Host != "" {
			r.emitHostEvent(protocol.EventHostStatus, c.status)
		}
	}
}

// Close shuts down every link, tunnel, challenge, log loop and heartbeat.
func (r *Router) Close() {
	r.once.Do(func() {
		r.cancel()
		r.mu.Lock()
		r.closed = true
		var flights []*connectFlight
		var links []*hostLink
		var tunnels []*hostTunnel
		for _, st := range r.hosts {
			if st.flight != nil {
				flights = append(flights, st.flight)
			}
			if st.verifyCancel != nil {
				st.verifyCancel()
				st.verifyCancel = nil
			}
			if st.link != nil {
				links = append(links, st.link)
				st.link = nil
			}
			if st.tunnel != nil {
				tunnels = append(tunnels, st.tunnel)
				st.tunnel = nil
			}
			st.challenge = nil
			st.auth = protocol.HostAuth{}
		}
		r.mu.Unlock()
		for _, f := range flights {
			f.cancel()
		}
		for _, t := range tunnels {
			t.Close()
		}
		for _, l := range links {
			l.Close()
		}
		r.askpass.closeAll()
		r.wg.Wait()
	})
}

// isDisabledLocked reports whether host is currently disabled.
func (r *Router) isDisabledLocked(host string) bool {
	return r.disabledHosts[host]
}

func (r *Router) isKnownLocked(host string) bool {
	if _, ok := r.configuredHosts[host]; ok {
		return true
	}
	if _, ok := r.knownHosts[host]; ok {
		return true
	}
	if r.disabledHosts[host] {
		return true
	}
	_, ok := r.hosts[host]
	return ok
}

func (r *Router) providerHosts() []string {
	if r.opts.KnownHosts == nil {
		return nil
	}
	var out []string
	for _, raw := range r.opts.KnownHosts() {
		if h, err := ValidateHost(raw); err == nil {
			out = append(out, h)
		}
	}
	return out
}

// resolveHost validates the target and requires it to be in the known set.
func (r *Router) resolveHost(host string) (string, error) {
	h, err := ValidateHost(host)
	if err != nil {
		return "", &protocol.Error{Code: protocol.CodeInvalidParams, Message: err.Error()}
	}
	r.mu.Lock()
	known := r.isKnownLocked(h)
	r.mu.Unlock()
	if !known {
		for _, candidate := range r.providerHosts() {
			if candidate == h {
				known = true
				r.mu.Lock()
				r.configuredHosts[h] = struct{}{}
				r.mu.Unlock()
				break
			}
		}
	}
	if !known {
		return "", &protocol.Error{
			Code:    protocol.CodeHostUnavailable,
			Message: fmt.Sprintf("host %q is not configured", h),
			Data:    map[string]any{"reason": "not_configured"},
		}
	}
	return h, nil
}

func (r *Router) stateLocked(host string) *hostState {
	st := r.hosts[host]
	if st == nil {
		st = &hostState{state: protocol.HostStateDisconnected}
		r.hosts[host] = st
	}
	return st
}

// setHostHome records the login home directory of a connected host. It is
// cached so attachment paths and later probes avoid another SSH round trip.
func (r *Router) setHostHome(host, home string) {
	if home == "" {
		return
	}
	r.mu.Lock()
	r.stateLocked(host).home = home
	r.mu.Unlock()
}

func (r *Router) routerLocked(host string) *channelmcp.Router {
	router := r.routers[host]
	if router == nil {
		router = &channelmcp.Router{}
		r.routers[host] = router
	}
	return router
}

func disabledError(host string) *protocol.HostError {
	return &protocol.HostError{
		Code:    protocol.CodeHostUnavailable,
		Message: fmt.Sprintf("remote host %s is disabled", host),
		Reason:  "disabled",
	}
}

func (r *Router) tunnelPath(host string) string {
	var path string
	if r.opts.TunnelSocket != nil {
		path = r.opts.TunnelSocket(host)
	} else {
		path = paths.HostTunnelSocket(host)
	}
	// Unix domain socket paths are limited to roughly 104 bytes. Fall back to
	// the short system temp directory when the runtime path is too deep.
	if len(path) > 100 {
		sum := shortHash(host)
		path = joinTemp("cb-h-" + sum + ".sock")
	}
	return path
}

// statusLocked builds the full status for host. providerKnown lets List report
// hosts discovered from the live configured inventory.
func (r *Router) statusLocked(host string, st *hostState, providerKnown bool) protocol.HostStatus {
	out := protocol.HostStatus{
		Host:     host,
		Known:    r.isKnownLocked(host) || providerKnown,
		Disabled: r.disabledHosts[host],
		State:    protocol.HostStateDisconnected,
	}
	if out.Disabled {
		out.State = protocol.HostStateDisabled
		out.Error = disabledError(host)
		out.Auth = protocol.HostAuth{}
		if st == nil || st.state != protocol.HostStateDisabled {
			return out
		}
	}
	if st == nil {
		return out
	}
	out.Attempt = st.attempt
	if st.link != nil && !st.link.dead.Load() && !out.Disabled {
		out.State = protocol.HostStateConnected
		out.Connected = true
		out.Reconnecting = false
		out.Connecting = false
		out.Progress = protocol.HostProgress{Frac: 1, Step: "ready"}
		out.Tunnel = tunnelPathOf(st.tunnel)
		out.Auth = protocol.HostAuth{}
		out.Error = nil
		out.Installed = st.installed
		out.Arch = st.arch
		out.Home = st.home
		out.Version = st.version
		return out
	}
	out.State = st.state
	if out.State == "" {
		out.State = protocol.HostStateDisconnected
	}
	out.Connecting = out.State == protocol.HostStateConnecting
	out.Reconnecting = out.State == protocol.HostStateReconnecting
	out.Progress = st.progress
	out.Installed = st.installed
	out.Arch = st.arch
	out.Home = st.home
	out.Version = st.version
	out.Tunnel = tunnelPathOf(st.tunnel)
	out.Auth = st.auth
	if out.Auth.Declined || st.declined {
		out.Auth.Declined = true
	}
	if st.err != nil {
		errCopy := *st.err
		out.Error = &errCopy
	}
	if out.Disabled {
		out.State = protocol.HostStateDisabled
		out.Error = disabledError(host)
	}
	return out
}

func tunnelPathOf(t *hostTunnel) string {
	if t == nil {
		return ""
	}
	return t.path
}

// Status returns the legacy map used by agent options and quota coordination.
func (r *Router) Status() any {
	r.mu.Lock()
	defer r.mu.Unlock()
	hosts := map[string]struct{}{}
	for h := range r.knownHosts {
		hosts[h] = struct{}{}
	}
	for h := range r.hosts {
		hosts[h] = struct{}{}
	}
	out := make(map[string]HostStatus, len(hosts))
	for h := range hosts {
		if r.disabledHosts[h] {
			continue
		}
		st := r.hosts[h]
		if st == nil {
			continue
		}
		if st.link != nil && !st.link.dead.Load() {
			out[h] = HostStatus{Host: h, Connected: true}
			continue
		}
		reconnecting := st.state == protocol.HostStateConnecting || st.state == protocol.HostStateReconnecting
		errMsg := ""
		if st.err != nil && !(reconnecting && st.err.Reason == "disconnected") {
			errMsg = st.err.Message
		}
		if st.state == protocol.HostStateDisconnected && st.err == nil {
			errMsg = ""
		}
		out[h] = HostStatus{Host: h, Connected: false, Reconnecting: reconnecting, Error: errMsg}
	}
	return out
}

// List returns every known or active host with its current status.
func (r *Router) List() []protocol.HostStatus {
	provider := r.providerHosts()
	r.mu.Lock()
	set := map[string]bool{}
	for h := range r.configuredHosts {
		set[h] = true
	}
	for h := range r.knownHosts {
		set[h] = true
	}
	for h := range r.disabledHosts {
		set[h] = true
	}
	for h := range r.hosts {
		set[h] = true
	}
	for _, h := range provider {
		set[h] = true
	}
	names := make([]string, 0, len(set))
	for h := range set {
		names = append(names, h)
	}
	sort.Strings(names)
	out := make([]protocol.HostStatus, 0, len(names))
	for _, h := range names {
		providerKnown := false
		for _, ph := range provider {
			if ph == h {
				providerKnown = true
				break
			}
		}
		out = append(out, r.statusLocked(h, r.hosts[h], providerKnown))
	}
	r.mu.Unlock()
	return out
}

// StatusOf returns the status of one known host.
func (r *Router) StatusOf(host string) (protocol.HostStatus, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostStatus{}, err
	}
	r.mu.Lock()
	st := r.hosts[h]
	providerKnown := true
	out := r.statusLocked(h, st, providerKnown)
	r.mu.Unlock()
	return out, nil
}

// Log returns the tail of the connection log buffer for one host.
func (r *Router) Log(host string, tail int) (protocol.HostsLogResult, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return protocol.HostsLogResult{}, err
	}
	if tail <= 0 {
		tail = 200
	}
	if tail > r.opts.LogCapacity {
		tail = r.opts.LogCapacity
	}
	r.mu.Lock()
	var lines []string
	if st := r.hosts[h]; st != nil && len(st.logs) > 0 {
		src := st.logs
		if len(src) > tail {
			src = src[len(src)-tail:]
		}
		lines = append(lines, src...)
	}
	r.mu.Unlock()
	return protocol.HostsLogResult{Host: h, Lines: lines, Text: strings.Join(lines, "\n")}, nil
}

// emitHostEvent invokes the host event callback. Callers must not hold r.mu.
func (r *Router) emitHostEvent(kind string, payload any) {
	if r.opts.OnHostEvent != nil {
		r.opts.OnHostEvent(kind, payload)
	}
}

type hostAuthEvent struct {
	Host        string `json:"host"`
	Attempt     uint64 `json:"attempt"`
	ChallengeID string `json:"challenge_id,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type hostProgressEvent struct {
	Host    string  `json:"host"`
	Attempt uint64  `json:"attempt"`
	Frac    float64 `json:"frac"`
	Step    string  `json:"step,omitempty"`
}

type hostLogEvent struct {
	Host    string   `json:"host"`
	Attempt uint64   `json:"attempt"`
	Lines   []string `json:"lines"`
}

// appendLog records one log line for the current attempt of host. Lines from
// stale attempts are dropped. Batches are emitted as host.log events.
func (r *Router) appendLog(host string, attempt uint64, format string, args ...any) {
	if attempt == 0 {
		return
	}
	line := time.Now().Format("15:04:05") + " " + fmt.Sprintf(format, args...)
	var emit []hostLogEvent
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	st := r.hosts[host]
	if st == nil || st.attempt != attempt {
		r.mu.Unlock()
		return
	}
	st.logs = append(st.logs, line)
	if len(st.logs) > r.opts.LogCapacity {
		st.logs = append(st.logs[:0], st.logs[len(st.logs)-r.opts.LogCapacity:]...)
	}
	// Coalesce consecutive lines for the same host and attempt.
	if n := len(r.pendingLogs); n > 0 && r.pendingLogs[n-1].host == host && r.pendingLogs[n-1].attempt == attempt {
		r.pendingLogs[n-1].lines = append(r.pendingLogs[n-1].lines, line)
	} else {
		r.pendingLogs = append(r.pendingLogs, pendingLog{host: host, attempt: attempt, lines: []string{line}})
	}
	if total := len(r.pendingLogs); total >= logBatchThreshold {
		emit = r.drainLogsLocked()
	}
	r.mu.Unlock()
	for _, ev := range emit {
		r.emitHostEvent(protocol.EventHostLog, ev)
	}
}

const logBatchThreshold = 20

func (r *Router) drainLogsLocked() []hostLogEvent {
	if len(r.pendingLogs) == 0 {
		return nil
	}
	out := make([]hostLogEvent, 0, len(r.pendingLogs))
	for _, p := range r.pendingLogs {
		out = append(out, hostLogEvent{Host: p.host, Attempt: p.attempt, Lines: p.lines})
	}
	r.pendingLogs = nil
	return out
}

func (r *Router) logLoop() {
	defer r.wg.Done()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			r.mu.Lock()
			events := r.drainLogsLocked()
			r.mu.Unlock()
			for _, ev := range events {
				r.emitHostEvent(protocol.EventHostLog, ev)
			}
			return
		case <-ticker.C:
			r.mu.Lock()
			events := r.drainLogsLocked()
			r.mu.Unlock()
			for _, ev := range events {
				r.emitHostEvent(protocol.EventHostLog, ev)
			}
		}
	}
}

// reportProgress updates the progress of the current attempt and emits
// host.progress. Stale attempts are ignored.
func (r *Router) reportProgress(host string, attempt uint64, frac float64, step string) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	r.mu.Lock()
	st := r.hosts[host]
	if r.closed || st == nil || st.attempt != attempt || st.flight == nil {
		r.mu.Unlock()
		return
	}
	if frac < st.progress.Frac {
		r.mu.Unlock()
		return
	}
	st.progress = protocol.HostProgress{Frac: frac, Step: step}
	r.mu.Unlock()
	r.emitHostEvent(protocol.EventHostProgress, hostProgressEvent{Host: host, Attempt: attempt, Frac: frac, Step: step})
}

// hostUnavailableError builds the standard host_unavailable protocol error.
func hostUnavailableError(reason, message string) *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeHostUnavailable,
		Message: message,
		Data:    map[string]any{"reason": reason},
	}
}

// unavailableReasonLocked explains why host has no usable link.
func (r *Router) unavailableReasonLocked(host string, st *hostState) (string, string) {
	if r.disabledHosts[host] || (st != nil && st.state == protocol.HostStateDisabled) {
		return "disabled", fmt.Sprintf("remote host %s is disabled", host)
	}
	if st == nil {
		if r.isKnownLocked(host) {
			return "disconnected", fmt.Sprintf("remote host %s is not connected", host)
		}
		return "not_configured", fmt.Sprintf("host %q is not configured", host)
	}
	if st.declined || st.auth.Declined {
		return "auth_cancelled", fmt.Sprintf("ssh authentication for %s was cancelled", host)
	}
	if st.auth.Pending {
		return "auth_required", fmt.Sprintf("ssh password required for %s", host)
	}
	switch st.state {
	case protocol.HostStateConnecting, protocol.HostStateReconnecting:
		reason := "disconnected"
		return reason, fmt.Sprintf("remote host %s is reconnecting", host)
	case protocol.HostStateFailed:
		if st.err != nil && st.err.Reason != "" {
			return st.err.Reason, st.err.Message
		}
		return "connect_failed", fmt.Sprintf("remote host %s is unavailable", host)
	}
	if st.err != nil && st.err.Reason != "" {
		return st.err.Reason, st.err.Message
	}
	return "disconnected", fmt.Sprintf("remote host %s is not connected", host)
}

// CallHost forwards one RPC to the remote daemon on host and returns its raw
// JSON result. It never opens a new SSH connection: callers must connect first
// (or rely on internal prewarming) and receive host_unavailable otherwise.
func (r *Router) CallHost(ctx context.Context, host, method string, params json.RawMessage) (json.RawMessage, error) {
	h, err := r.resolveHost(host)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(method) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "method is required")
	}
	r.mu.Lock()
	st := r.hosts[h]
	link := (*hostLink)(nil)
	var deadLink *hostLink
	if st != nil && st.link != nil {
		if st.link.dead.Load() {
			deadLink = st.link
		} else {
			link = st.link
		}
	}
	reason, message := r.unavailableReasonLocked(h, st)
	r.mu.Unlock()
	if deadLink != nil {
		// The link's event loop may not have reported the drop yet; clean it
		// up now so status, reconnection and later calls observe the failure.
		r.onLinkDead(h, deadLink)
	}
	if link == nil {
		return nil, hostUnavailableError(reason, message)
	}
	raw, callErr := callHostRaw(ctx, link, method, params)
	if callErr != nil {
		var pe *protocol.Error
		if errors.As(callErr, &pe) {
			return nil, pe
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Transport failure: drop the link and report the host as disconnected.
		r.onLinkDead(h, link)
		return nil, hostUnavailableError("disconnected", fmt.Sprintf("remote host %s connection lost: %v", h, callErr))
	}
	return raw, nil
}

// callHostRaw runs one raw RPC over link and preserves protocol errors and
// result bytes exactly. It honors ctx cancellation while waiting for the reply.
func callHostRaw(ctx context.Context, link *hostLink, method string, params json.RawMessage) (json.RawMessage, error) {
	type outcome struct {
		raw json.RawMessage
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		key := rpc.IdempotencyKeyFromContext(ctx)
		if key != "" {
			// Remote tunnel callers share the local IPC identity. Namespace
			// their keys by the original caller to avoid cross-device replay.
			caller, _ := protocol.CallerFromContext(ctx)
			if caller != nil {
				key = fmt.Sprintf("host-route:%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s", caller.Kind, caller.DeviceID, key))))
			}
		}
		raw, err := link.callRawWithKey(method, params, key)
		done <- outcome{raw: raw, err: err}
	}()
	select {
	case res := <-done:
		return res.raw, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// tunnelSocketOf returns the configured tunnel path for host. Exposed for
// diagnostics and tests.
func (r *Router) tunnelSocketOf(host string) string {
	return r.tunnelPath(host)
}
