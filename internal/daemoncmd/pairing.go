package daemoncmd

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/lock"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

const defaultPairingPort = 8787

// pairingSnapshot is the RPC view of the local pairing service. Payload and
// its expiry are only present while a code is active and are never persisted.
type pairingSnapshot struct {
	Devices          []chatbridge.PairedDevice `json:"devices,omitempty"`
	State            string                    `json:"state"`
	Running          bool                      `json:"running"`
	Endpoint         string                    `json:"endpoint"`
	Payload          string                    `json:"payload,omitempty"`
	Code             string                    `json:"code,omitempty"`
	ExpiresAt        string                    `json:"expires_at,omitempty"`
	RemainingMS      int64                     `json:"remaining_ms,omitempty"`
	PairedDevices    int                       `json:"paired_devices"`
	LanEnabled       bool                      `json:"lan_enabled"`
	LanRunning       bool                      `json:"lan_running"`
	LanPort          int                       `json:"lan_port,omitempty"`
	LanPasswordSet   bool                      `json:"lan_password_set"`
	LanError         string                    `json:"lan_error,omitempty"`
	RelayURL         string                    `json:"relay_url,omitempty"`
	RelayID          string                    `json:"relay_id,omitempty"`
	RelayFingerprint string                    `json:"relay_fingerprint,omitempty"`
	RelayConnected   bool                      `json:"relay_connected"`
	RelayError       string                    `json:"relay_error,omitempty"`
}

// pairingDeps are the side effects a pairing controller needs. Tests inject a
// fake Tailscale status, clock, and listener to stay off the real tailnet.
type pairingDeps struct {
	sessionFile      string
	enabled          bool
	listen           func(network, address string) (net.Listener, error)
	tailscale        chatbridge.TailscaleClient
	backend          chatbridge.Backend
	now              func() time.Time
	rand             io.Reader
	ttl              time.Duration
	maxSessions      int
	upstreamTimeout  time.Duration
	tailscaleTimeout time.Duration
	// lanAddrs optionally overrides LAN address discovery for deterministic
	// multi-route QR payload tests.
	lanAddrs func() []string
	// relayRootCAs optionally verifies a test relay TLS server.
	relayRootCAs *x509.CertPool
}

// pairingRun is one bound listener instance. Cleanup is keyed by this pointer
// so a late Serve exit can never revoke a newer instance reusing the endpoint.
type pairingRun struct {
	pairing  *chatbridge.Pairing
	listener net.Listener
	server   *http.Server
	handler  http.Handler
	done     chan struct{}
}

// pairingController owns the single Tailscale HTTP pairing listener of the
// local daemon. The listener is created on demand and revoked on stop.
type pairingController struct {
	sessionFile      string
	owner            *lock.Handle
	resume           *time.Timer
	enabled          bool
	listen           func(network, address string) (net.Listener, error)
	tailscale        chatbridge.TailscaleClient
	backend          chatbridge.Backend
	now              func() time.Time
	rand             io.Reader
	ttl              time.Duration
	maxSessions      int
	upstreamTimeout  time.Duration
	tailscaleTimeout time.Duration
	lanAddrs         func() []string

	mu       sync.Mutex
	tlsMu    sync.Mutex
	closed   bool
	running  bool
	port     int
	endpoint string
	pairing  *chatbridge.Pairing
	run      *pairingRun
	// awaitInitialCode is true when a requested code could not be issued yet
	// because no route was reachable (e.g. relay still connecting).
	awaitInitialCode bool

	// LAN/mDNS and relay extensions (see pairing_ext.go).
	extLoaded        bool
	lanEnabled       bool
	lanPort          int
	lanAuth          *chatbridge.LANAuth
	lanConfigured    bool
	lanSave          lanConfigFile
	relaySave        relayConfigFile
	relay            relayConfigFile
	relayGen         int
	relayCancel      context.CancelFunc
	relayConnected   bool
	relayFingerprint string
	relayErr         string
	lanRun           *lanRun
	lanRunAuth       *chatbridge.LANAuth
	lanActive        bool
	lanFingerprint   string
	lanErr           string
	mdnsCancel       context.CancelFunc
	direct           *chatbridge.DirectDirectory
	relayRootCAs     *x509.CertPool

	// scopeRevoked is the daemon hook fired after a device's scopes change or
	// the device is unpaired. It must run outside the pairing lock.
	scopeRevoked func(deviceID string, newScopeRev uint64)
}

func newPairingController(deps pairingDeps) *pairingController {
	listen := deps.listen
	if listen == nil {
		listen = net.Listen
	}
	c := &pairingController{
		sessionFile:      deps.sessionFile,
		enabled:          deps.enabled,
		listen:           listen,
		tailscale:        deps.tailscale,
		backend:          deps.backend,
		now:              deps.now,
		rand:             deps.rand,
		ttl:              deps.ttl,
		maxSessions:      deps.maxSessions,
		upstreamTimeout:  deps.upstreamTimeout,
		tailscaleTimeout: deps.tailscaleTimeout,
		lanAddrs:         deps.lanAddrs,
		relayRootCAs:     deps.relayRootCAs,
		direct:           chatbridge.NewDirectDirectory(),
	}
	c.loadExtensionsLocked()
	return c
}

func pairingUnavailableError() error {
	return protocol.Errorf(protocol.CodeInvalidRequest, "pairing is only available on the local daemon")
}

func pairingNotRunningError() error {
	return protocol.Errorf(protocol.CodeInvalidRequest, "pairing is not running")
}

func pairingInternalError(reason string) error {
	return protocol.Errorf(protocol.CodeInternal, "pairing service unavailable: %s", reason)
}

func (c *pairingController) config(endpoint string) chatbridge.PairingConfig {
	return chatbridge.PairingConfig{
		SessionFile: c.sessionFile, Endpoint: endpoint, Now: c.now, Rand: c.rand,
		TTL: c.ttl, MaxSessions: c.maxSessions, Standalone: endpoint == "",
	}
}

// Builds using different IPC sockets can share a data directory. Only one
// controller may authorize devices or replace the session file at a time.
func (c *pairingController) loadLocked() error {
	c.loadExtensionsLocked()
	if c.sessionFile == "" || c.owner != nil {
		return nil
	}
	owner, err := lock.AcquireNamed(filepath.Dir(c.sessionFile), "phone-pairing.lock")
	if err != nil {
		return pairingInternalError("storage busy")
	}
	p, err := chatbridge.RestorePairing(c.config(""))
	if err != nil {
		owner.Release()
		return pairingInternalError("storage")
	}
	c.owner = owner
	if p != nil {
		c.pairing = p
		c.bindScopeRevokedLocked(p)
		c.endpoint, c.port = "", defaultPairingPort
		if raw := p.Snapshot().Endpoint; raw != "" {
			if addr, err := chatbridge.ValidateListenAddr(raw); err == nil {
				c.endpoint, c.port = addr.String(), int(addr.Port())
			}
		}
	}
	return nil
}

// bindScopeRevokedLocked wires the daemon revocation hook into a pairing store.
func (c *pairingController) bindScopeRevokedLocked(p *chatbridge.Pairing) {
	if p != nil {
		p.SetScopeRevokedHandler(c.scopeRevoked)
	}
}

// installScopeRevokedHandler registers the hook for current and future stores.
func (c *pairingController) installScopeRevokedHandler(fn func(deviceID string, newScopeRev uint64)) {
	c.mu.Lock()
	c.scopeRevoked = fn
	if c.pairing != nil {
		c.pairing.SetScopeRevokedHandler(fn)
	}
	c.mu.Unlock()
}

// deviceByID returns the live paired device record, loading storage lazily so
// authorization does not depend on whether the pairing panel was opened.
func (c *pairingController) deviceByID(id string) (chatbridge.PairedDevice, bool) {
	if id == "" {
		return chatbridge.PairedDevice{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return chatbridge.PairedDevice{}, false
	}
	if c.pairing == nil {
		if err := c.loadLocked(); err != nil {
			return chatbridge.PairedDevice{}, false
		}
	}
	if c.pairing == nil {
		return chatbridge.PairedDevice{}, false
	}
	return c.pairing.DeviceByID(id)
}

// deviceScopes returns the device records plus the scope catalog for the
// local-only scope-management panel.
func (c *pairingController) deviceScopes() ([]chatbridge.PairedDevice, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, pairingNotRunningError()
	}
	if err := c.loadLocked(); err != nil {
		return nil, err
	}
	if c.pairing == nil {
		return nil, nil
	}
	devices := c.pairing.Snapshot().Devices
	if devices == nil {
		devices = []chatbridge.PairedDevice{}
	}
	return devices, nil
}

// setDeviceScopes persists new scopes for one device and triggers revocation.
func (c *pairingController) setDeviceScopes(id string, scopes []string) (chatbridge.PairedDevice, error) {
	return c.setDeviceScopesAt(id, scopes, 0)
}
func (c *pairingController) setDeviceScopesAt(id string, scopes []string, expected uint64) (chatbridge.PairedDevice, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return chatbridge.PairedDevice{}, pairingNotRunningError()
	}
	if err := c.loadLocked(); err != nil {
		c.mu.Unlock()
		return chatbridge.PairedDevice{}, err
	}
	p := c.pairing
	c.mu.Unlock()
	if p == nil {
		return chatbridge.PairedDevice{}, protocol.Errorf(protocol.CodeInvalidParams, "no paired device %q", id)
	}
	// The revocation callback runs synchronously from SetDeviceScopes; invoke
	// it without holding c.mu so callbacks cannot invert the lock order.
	device, err := p.SetDeviceScopesAt(id, scopes, expected)
	if err != nil {
		if _, ok := err.(*protocol.Error); ok {
			return chatbridge.PairedDevice{}, err
		}
		if strings.Contains(err.Error(), "cannot be granted") {
			return chatbridge.PairedDevice{}, protocol.Errorf(protocol.CodeForbiddenScope, "%s", err.Error())
		}
		if strings.Contains(err.Error(), "not found") || strings.Contains(err.Error(), "required") {
			return chatbridge.PairedDevice{}, protocol.Errorf(protocol.CodeInvalidParams, "%s", err.Error())
		}
		return chatbridge.PairedDevice{}, pairingInternalError("storage")
	}
	return device, nil
}

// Resume never generates a QR code or changes the saved endpoint. Retry
// when the local network is still starting, until an explicit stop.
func (c *pairingController) Resume() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || !c.enabled || c.running || c.resume != nil || c.backend == nil {
		return
	}
	if c.pairing == nil {
		if c.sessionFile == "" {
			return
		}
		if _, err := os.Lstat(c.sessionFile); os.IsNotExist(err) {
			return
		}
		if err := c.loadLocked(); err != nil {
			return
		}
	}
	if c.pairing != nil && c.pairing.Snapshot().PairedDevices > 0 {
		if c.endpoint == "" {
			// Standalone LAN/relay pairing does not need Tailscale to resume.
			if c.canStandaloneLocked() {
				_, _ = c.bindLocked(c.port, "", false)
			}
			return
		}
		if c.tailscale == nil {
			if c.canStandaloneLocked() {
				_, _ = c.bindLocked(c.port, "", false)
			}
			return
		}
		c.resumeLocked(0)
	}
}

func (c *pairingController) resumeLocked(delay time.Duration) {
	var timer *time.Timer
	port := c.port
	timer = time.AfterFunc(delay, func() {
		// Network discovery must not block quit or offline device management.
		endpoint, err := c.localEndpoint(port)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.resume != timer {
			return
		}
		c.resume = nil
		if c.closed || c.running || c.pairing == nil || c.pairing.Snapshot().PairedDevices == 0 {
			return
		}
		if err == nil && endpoint == c.endpoint {
			_, _ = c.bindLocked(port, endpoint, false)
		}
		if !c.running {
			c.resumeLocked(15 * time.Second)
		}
	})
	c.resume = timer
}

// Start binds the Tailscale listener and returns an active pairing code. The
// same port with an active code is idempotent; a different port replaces the
// listener (and drops sessions for the old endpoint).
func (c *pairingController) Start(port int) (pairingSnapshot, error) {
	return c.start(port, false)
}

func (c *pairingController) start(port int, lanFirst bool) (pairingSnapshot, error) {
	if port < 1 || port > 65535 {
		return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "port must be between 1 and 65535")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return pairingSnapshot{}, pairingInternalError("stopped")
	}
	if !c.enabled || c.backend == nil {
		return pairingSnapshot{}, pairingUnavailableError()
	}

	if err := c.loadLocked(); err != nil {
		return pairingSnapshot{}, err
	}
	// Enable QR-only LAN on first interactive setup. Respect an explicit opt-out.
	if lanFirst && c.sessionFile != "" {
		if _, err := os.Stat(c.lanConfigPath()); os.IsNotExist(err) {
			if err := c.saveLANLocked(true, 0, nil); err != nil {
				return pairingSnapshot{}, err
			}
			if c.running {
				c.startLANLocked(false)
			}
		}
	}
	if c.tailscale == nil && !c.canStandaloneLocked() {
		return pairingSnapshot{}, pairingUnavailableError()
	}
	endpoint := ""
	var tsErr error
	if c.tailscale != nil {
		endpoint, tsErr = c.localEndpoint(port)
	}
	if tsErr != nil && !c.canStandaloneLocked() {
		return pairingSnapshot{}, tsErr
	}
	if tsErr != nil || endpoint == "" {
		endpoint = ""
	}
	return c.bindLocked(port, endpoint, true)
}

// canStandaloneLocked reports whether a usable LAN or relay path is configured,
// allowing pairing to run without a Tailscale endpoint.
func (c *pairingController) canStandaloneLocked() bool {
	return c.lanEnabled || (c.relay.URL != "" && c.relay.Key != "")
}

func (c *pairingController) localEndpoint(port int) (string, error) {
	ctx := context.Background()
	if c.tailscaleTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.tailscaleTimeout)
		defer cancel()
	}
	status, err := c.tailscale.Status(ctx)
	if err != nil {
		return "", pairingInternalError("tailscale")
	}
	ip, err := chatbridge.LocalTailscaleIPv4(status)
	if err != nil {
		return "", pairingInternalError("tailscale")
	}
	return netip.AddrPortFrom(ip, uint16(port)).String(), nil
}

func (c *pairingController) bindLocked(port int, endpoint string, issueCode bool) (pairingSnapshot, error) {
	var err error
	c.cleanupExitedLocked()

	if c.running && c.port == port && c.endpoint == endpoint {
		if issueCode && c.lanEnabled && c.lanRun == nil {
			c.startLANLocked(false)
		}
		c.syncRoutesLocked(issueCode)
		if issueCode {
			if snap := c.pairing.Snapshot(); snap.State != chatbridge.PairStateActive && c.hasPairingRouteLocked() {
				if _, err := c.pairing.Refresh(); err != nil {
					return pairingSnapshot{}, pairingInternalError("code unavailable")
				}
			}
			c.awaitInitialCode = c.pairing.Snapshot().State != chatbridge.PairStateActive
		} else {
			c.awaitInitialCode = false
		}
		return c.snapshotLocked(), nil
	}
	if c.running {
		c.stopLocked()
	}

	next := c.pairing
	// Changing between two explicit Tailscale endpoints starts a fresh pairing
	// identity. Switching to a standalone (LAN/relay) view keeps existing
	// device authorizations, since those are route-independent.
	dropOld := false
	if next == nil || (c.endpoint != "" && endpoint != "" && c.endpoint != endpoint) {
		dropOld = next != nil
		next, err = chatbridge.NewPairing(c.config(endpoint))
		if err != nil {
			return pairingSnapshot{}, pairingInternalError("endpoint")
		}
	}

	var ln net.Listener
	var srv *chatbridge.Server
	if endpoint != "" {
		ln, err = c.listen("tcp4", endpoint)
		if err != nil {
			return pairingSnapshot{}, pairingInternalError("listener")
		}
		srv, err = chatbridge.NewServer(chatbridge.Config{
			Backend:          c.backend,
			Tailscale:        c.tailscale,
			Pairing:          next,
			UpstreamTimeout:  c.upstreamTimeout,
			TailscaleTimeout: c.tailscaleTimeout,
			Direct:           c.direct,
		})
		if err != nil {
			_ = ln.Close()
			return pairingSnapshot{}, pairingInternalError("server")
		}
	}
	if dropOld && c.pairing != nil {
		if err := c.pairing.Retire(true); err != nil {
			if ln != nil {
				_ = ln.Close()
			}
			next.Revoke()
			return pairingSnapshot{}, pairingInternalError("storage")
		}
	}
	var run *pairingRun
	if endpoint != "" {
		httpSrv := newPairingHTTPServer(srv, c.upstreamTimeout)
		// Hijacked WebSockets outlive http.Server.Close unless their base context is canceled.
		routeCtx, stopRoute := context.WithCancel(context.Background())
		httpSrv.BaseContext = func(net.Listener) context.Context { return routeCtx }
		done := make(chan struct{})
		run = &pairingRun{
			pairing:  next,
			listener: ln,
			server:   httpSrv,
			handler:  srv,
			done:     done,
		}
		go func() {
			_ = httpSrv.Serve(ln)
			stopRoute()
			close(done)
			c.serveExited(run)
		}()
	}
	c.pairing = next
	c.bindScopeRevokedLocked(next)
	c.port = port
	c.endpoint = endpoint
	c.running = true
	c.run = run
	c.startLANLocked(false)
	c.startRelayLocked()
	c.syncRoutesLocked(issueCode)
	c.awaitInitialCode = false
	if issueCode {
		if snap := next.Snapshot(); snap.State != chatbridge.PairStateActive && c.hasPairingRouteLocked() {
			if _, err := next.Refresh(); err != nil {
				c.stopLocked()
				return pairingSnapshot{}, pairingInternalError("code unavailable")
			}
		}
		c.awaitInitialCode = next.Snapshot().State != chatbridge.PairStateActive
	}
	return c.snapshotLocked(), nil
}

// Refresh replaces the active code; only a running listener can refresh.
func (c *pairingController) Refresh() (pairingSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return pairingSnapshot{}, pairingUnavailableError()
	}
	c.cleanupExitedLocked()
	if c.closed || !c.running || c.pairing == nil {
		return pairingSnapshot{}, pairingNotRunningError()
	}
	// The user may have installed or connected Tailscale while the panel
	// was already serving LAN or relay invitations.
	if c.endpoint == "" && c.tailscale != nil {
		if endpoint, err := c.localEndpoint(c.port); err == nil {
			return c.bindLocked(c.port, endpoint, true)
		}
	}
	if c.lanEnabled && c.lanRun == nil {
		c.startLANLocked(false)
	}
	c.syncRoutesLocked(false)
	if !c.hasPairingRouteLocked() {
		c.awaitInitialCode = true
		return pairingSnapshot{}, pairingInternalError("no pairing routes available")
	}
	if _, err := c.pairing.Refresh(); err != nil {
		return pairingSnapshot{}, pairingInternalError("code unavailable")
	}
	c.awaitInitialCode = false
	return c.snapshotLocked(), nil
}

// ClosePanel revokes before checking the count, so a concurrent redemption
// either completed and keeps its listener or cannot use the closed code.
func (c *pairingController) ClosePanel() pairingSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupExitedLocked()
	if c.pairing != nil {
		c.pairing.Revoke()
		if c.pairing.Snapshot().PairedDevices > 0 {
			c.awaitInitialCode = false
			return c.snapshotLocked()
		}
	}
	return c.stopAndReleaseLocked()
}

// Stop closes the listener without revoking paired devices.
func (c *pairingController) Stop() pairingSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stopAndReleaseLocked()
}

func (c *pairingController) stopAndReleaseLocked() pairingSnapshot {
	c.stopLocked()
	snap := c.snapshotLocked()
	if c.owner != nil {
		c.releaseLocked()
	}
	return snap
}

func (c *pairingController) stopLocked() {
	if c.resume != nil {
		c.resume.Stop()
		c.resume = nil
	}
	c.stopRelayLocked()
	c.stopLANLocked()
	if c.pairing != nil {
		c.pairing.Revoke()
	}
	if c.run != nil {
		_ = c.run.server.Close()
		_ = c.run.listener.Close()
		<-c.run.done
	}
	c.running = false
	c.run = nil
	c.awaitInitialCode = false
}

// cleanupExitedLocked reconciles a listener whose Serve loop already returned.
// It never waits on done, so a controller method cannot deadlock with its own
// Serve goroutine.
func (c *pairingController) cleanupExitedLocked() {
	run := c.run
	if run == nil {
		return
	}
	select {
	case <-run.done:
		c.cleanupRunLocked(run)
	default:
	}
}

// cleanupRunLocked revokes the dead instance's unused code and clears only the
// controller state that still points at that instance.
func (c *pairingController) cleanupRunLocked(run *pairingRun) {
	c.stopRelayLocked()
	c.stopLANLocked()
	if run.pairing != nil {
		run.pairing.Revoke()
	}
	_ = run.server.Close()
	_ = run.listener.Close()
	c.running = false
	c.run = nil
	c.awaitInitialCode = false
}

// serveExited runs after Serve returns in the listener goroutine. A stale run
// must be a no-op: stop or start may already have installed a new run.
func (c *pairingController) serveExited(run *pairingRun) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.run != run {
		return
	}
	c.cleanupRunLocked(run)
}

// Snapshot reports the current state without side effects visible to callers.
func (c *pairingController) Snapshot() pairingSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cleanupExitedLocked()
	return c.snapshotLocked()
}

func (c *pairingController) snapshotLocked() pairingSnapshot {
	out := pairingSnapshot{State: string(chatbridge.PairStateEmpty), Running: c.running}
	p := c.pairing
	// Read-only snapshots need not take writer ownership after Stop.
	if p == nil && c.enabled && !c.closed && c.sessionFile != "" {
		p, _ = chatbridge.RestorePairing(c.config(""))
	}
	if p != nil {
		snap := p.Snapshot()
		out.PairedDevices = snap.PairedDevices
		out.Devices = snap.Devices
		if c.running {
			out.State = string(snap.State)
			out.Endpoint = c.endpoint
			if snap.State == chatbridge.PairStateActive {
				out.Payload = snap.Payload
				out.Code = snap.Code
				out.ExpiresAt = snap.ExpiresAt.UTC().Format(time.RFC3339Nano)
				rem := snap.Remaining
				if rem > 0 {
					out.RemainingMS = int64((rem + time.Millisecond - 1) / time.Millisecond)
				}
			}
		}
	}
	if !c.running {
		out.Endpoint = ""
	}
	c.snapshotExtensionsLocked(&out)
	return out
}

// Shutdown is the daemon exit path: revoke the unused code, close the
// listener, and drop every in-memory session token.
func (c *pairingController) Shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	c.releaseLocked()
	c.closed = true
}

func (c *pairingController) releaseLocked() {
	if c.pairing != nil {
		_ = c.pairing.Retire(false)
	}
	if c.owner != nil {
		c.owner.Release()
		c.owner = nil
	}
	c.pairing = nil
	c.port = 0
	c.endpoint = ""
}

func newPairingHTTPServer(handler http.Handler, upstreamTimeout time.Duration) *http.Server {
	if upstreamTimeout <= 0 {
		upstreamTimeout = chatbridge.DefaultUpstreamTimeout
	}
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      upstreamTimeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

// registerPairingRPCs exposes the minimal local pairing lifecycle RPCs. Remote
// and standalone daemons register them too, but reject start/refresh/stop and
// return an empty snapshot.
func (h *handler) registerPairingRPCs() {
	h.rpc.RegisterWithMeta(protocol.MethodChatPairResume, rpc.LocalOnlyMeta(true, false), func(context.Context, json.RawMessage) (any, error) {
		if h.pairing == nil || !h.pairing.available() {
			return nil, pairingUnavailableError()
		}
		h.pairing.Resume()
		return struct{}{}, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairStart, rpc.LocalOnlyMeta(true, false), func(_ context.Context, raw json.RawMessage) (any, error) {
		port := defaultPairingPort
		var lanFirst bool
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
			var p struct {
				Port     *int `json:"port"`
				LANFirst bool `json:"lan_first"`
			}
			if err := json.Unmarshal(trimmed, &p); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "port must be an integer between 1 and 65535")
			}
			lanFirst = p.LANFirst
			if p.Port != nil {
				port = *p.Port
			}
		}
		if port < 1 || port > 65535 {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "port must be between 1 and 65535")
		}
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		return h.pairing.start(port, lanFirst)
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairSnapshot, rpc.LocalOnlyMeta(false, true), func(context.Context, json.RawMessage) (any, error) {
		if h.pairing == nil {
			return pairingSnapshot{State: string(chatbridge.PairStateEmpty)}, nil
		}
		return h.pairing.Snapshot(), nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairRefresh, rpc.LocalOnlyMeta(true, false), func(context.Context, json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		return h.pairing.Refresh()
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairUnpair, rpc.LocalOnlyMeta(true, false), func(_ context.Context, raw json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		var req struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &req) != nil || req.ID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "missing device id")
		}
		c := h.pairing
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, pairingNotRunningError()
		}
		if err := c.loadLocked(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		p := c.pairing
		c.mu.Unlock()
		if p != nil {
			// Unpair notifies the revocation callback; call it outside c.mu.
			if _, err := p.UnpairDevice(req.ID); err != nil {
				return nil, pairingInternalError("storage")
			}
		}
		c.mu.Lock()
		snap := c.snapshotLocked()
		c.mu.Unlock()
		return snap, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairLAN, rpc.LocalOnlyMeta(true, false), func(_ context.Context, raw json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		enabled, password, port, err := parseLANRPC(raw)
		if err != nil {
			if err.Error() == "invalid lan port" {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "port must be between 1 and 65535")
			}
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid lan options")
		}
		return h.pairing.configureLAN(enabled, password, port)
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairRelay, rpc.LocalOnlyMeta(true, false), func(_ context.Context, raw json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		var req struct {
			URL string `json:"url"`
			Key string `json:"key"`
		}
		if len(raw) == 0 || json.Unmarshal(raw, &req) != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid relay options")
		}
		return h.pairing.configureRelay(req.URL, req.Key)
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairStop, rpc.LocalOnlyMeta(true, false), func(_ context.Context, raw json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		var p struct {
			KeepPaired bool `json:"keep_paired"`
		}
		if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid stop options")
		}
		if p.KeepPaired {
			return h.pairing.ClosePanel(), nil
		}
		return h.pairing.Stop(), nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairScopesGet, rpc.LocalOnlyMeta(false, true), func(_ context.Context, raw json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		var req struct {
			DeviceID string `json:"device_id"`
		}
		if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params")
			}
		}
		devices, err := h.pairing.deviceScopes()
		if err != nil {
			return nil, err
		}
		out := map[string]any{
			"devices":           devices,
			"default_scopes":    protocol.DefaultMobileScopes(),
			"assignable_scopes": protocol.AllMobileScopes(),
		}
		if req.DeviceID != "" {
			for _, device := range devices {
				if device.ID == req.DeviceID {
					out["device_id"] = device.ID
					out["scopes"] = device.Scopes
					out["scope_rev"] = device.ScopeRev
					return out, nil
				}
			}
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "no paired device %q", req.DeviceID)
		}
		return out, nil
	})
	h.rpc.RegisterWithMeta(protocol.MethodChatPairScopesSet, rpc.LocalOnlyMeta(true, false), func(_ context.Context, raw json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		var req struct {
			DeviceID string   `json:"device_id"`
			Scopes   []string `json:"scopes"`
			Expected uint64   `json:"expected_rev"`
		}
		if err := json.Unmarshal(raw, &req); err != nil || req.DeviceID == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "device_id is required")
		}
		device, err := h.pairing.setDeviceScopesAt(req.DeviceID, req.Scopes, req.Expected)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"device_id": device.ID,
			"scopes":    device.Scopes,
			"scope_rev": device.ScopeRev,
		}, nil
	})
}

var pairingRPCMethods = map[string]struct{}{
	protocol.MethodChatPairResume:    {},
	protocol.MethodChatPairStart:     {},
	protocol.MethodChatPairSnapshot:  {},
	protocol.MethodChatPairRefresh:   {},
	protocol.MethodChatPairStop:      {},
	protocol.MethodChatPairUnpair:    {},
	protocol.MethodChatPairLAN:       {},
	protocol.MethodChatPairRelay:     {},
	protocol.MethodChatPairScopesGet: {},
	protocol.MethodChatPairScopesSet: {},
}

func pairingTransportError() error {
	return protocol.Errorf(protocol.CodeInvalidRequest, "pairing is only available over the local IPC socket")
}

// pairingRPCGuard rejects the pairing RPCs on transports that share the
// local handler but are reachable through an optional TCP or WebSocket
// listener. Every other frame and method is passed through unchanged.
type pairingRPCGuard struct {
	next ipc.Handler
}

func (g pairingRPCGuard) Handle(from string, f ipc.Frame) ([]ipc.Frame, error) {
	if f.Type == ipc.TypeRPC {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(f.Payload, &req); err == nil {
			if _, ok := pairingRPCMethods[req.Method]; ok || strings.HasPrefix(req.Method, "mesh.") {
				payload := protocol.EncodeResponse(req.ID, nil, pairingTransportError())
				return []ipc.Frame{{Type: ipc.TypeRPC, Payload: payload}}, nil
			}
		}
	}
	return g.next.Handle(from, f)
}

// pairingRPCGuardConnector preserves Open so the optional listeners keep their
// connection lifecycle callbacks (subscriptions and broadcasts) intact.
type pairingRPCGuardConnector struct {
	pairingRPCGuard
	open func(ipc.Conn) func()
}

func (g pairingRPCGuardConnector) Open(c ipc.Conn) func() {
	if marker, ok := g.next.(interface{ MarkOptionalConn(string) }); ok {
		marker.MarkOptionalConn(c.ID)
	}
	return g.open(c)
}

// restrictPairingRPCs wraps a local daemon handler for the optional loopback
// TCP and WebSocket listeners. The Unix IPC listener keeps the unwrapped
// handler, so only the local IPC socket can manage pairing or read its QR code.
func restrictPairingRPCs(h ipc.Handler) ipc.Handler {
	guard := pairingRPCGuard{next: h}
	if connector, ok := h.(ipc.Connector); ok {
		return pairingRPCGuardConnector{pairingRPCGuard: guard, open: connector.Open}
	}
	return guard
}

func (c *pairingController) available() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled && !c.closed
}
