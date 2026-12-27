package daemoncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const defaultPairingPort = 8787

// pairingSnapshot is the RPC view of the local pairing service. Payload and
// its expiry are only present while a code is active; nothing here is ever
// written to disk or logged.
type pairingSnapshot struct {
	Devices       []chatbridge.PairedDevice `json:"devices,omitempty"`
	State         string                    `json:"state"`
	Running       bool                      `json:"running"`
	Endpoint      string                    `json:"endpoint"`
	Payload       string                    `json:"payload,omitempty"`
	ExpiresAt     string                    `json:"expires_at,omitempty"`
	RemainingMS   int64                     `json:"remaining_ms,omitempty"`
	PairedDevices int                       `json:"paired_devices"`
}

// pairingDeps are the side effects a pairing controller needs. Tests inject a
// fake Tailscale status, clock, and listener to stay off the real tailnet.
type pairingDeps struct {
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
}

// pairingRun is one bound listener instance. Cleanup is keyed by this pointer
// so a late Serve exit can never revoke a newer instance reusing the endpoint.
type pairingRun struct {
	pairing  *chatbridge.Pairing
	listener net.Listener
	server   *http.Server
	done     chan struct{}
}

// pairingController owns the single Tailscale HTTP pairing listener of the
// local daemon. The listener is created on demand and revoked on stop.
type pairingController struct {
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

	mu       sync.Mutex
	closed   bool
	running  bool
	port     int
	endpoint string
	pairing  *chatbridge.Pairing
	run      *pairingRun
}

func newPairingController(deps pairingDeps) *pairingController {
	listen := deps.listen
	if listen == nil {
		listen = net.Listen
	}
	return &pairingController{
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
	}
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

// Start binds the Tailscale listener and returns an active pairing code. The
// same port with an active code is idempotent; a different port replaces the
// listener (and drops sessions for the old endpoint).
func (c *pairingController) Start(port int) (pairingSnapshot, error) {
	if port < 1 || port > 65535 {
		return pairingSnapshot{}, protocol.Errorf(protocol.CodeInvalidParams, "port must be between 1 and 65535")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return pairingSnapshot{}, pairingInternalError("stopped")
	}
	if !c.enabled || c.tailscale == nil || c.backend == nil {
		return pairingSnapshot{}, pairingUnavailableError()
	}

	ctx := context.Background()
	if c.tailscaleTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.tailscaleTimeout)
		defer cancel()
	}
	status, err := c.tailscale.Status(ctx)
	if err != nil {
		return pairingSnapshot{}, pairingInternalError("tailscale")
	}
	ip, err := chatbridge.LocalTailscaleIPv4(status)
	if err != nil {
		return pairingSnapshot{}, pairingInternalError("tailscale")
	}
	endpoint := netip.AddrPortFrom(ip, uint16(port)).String()
	c.cleanupExitedLocked()

	if c.running && c.port == port && c.endpoint == endpoint {
		snap := c.pairing.Snapshot()
		if snap.State != chatbridge.PairStateActive {
			if _, err := c.pairing.Refresh(); err != nil {
				return pairingSnapshot{}, pairingInternalError("code unavailable")
			}
		}
		return c.snapshotLocked(), nil
	}
	if c.running {
		c.stopLocked()
	}

	next := c.pairing
	if next == nil || c.endpoint != endpoint {
		next, err = chatbridge.NewPairing(chatbridge.PairingConfig{
			Endpoint:    endpoint,
			Now:         c.now,
			Rand:        c.rand,
			TTL:         c.ttl,
			MaxSessions: c.maxSessions,
		})
		if err != nil {
			return pairingSnapshot{}, pairingInternalError("endpoint")
		}
	}

	ln, err := c.listen("tcp4", endpoint)
	if err != nil {
		return pairingSnapshot{}, pairingInternalError("listener")
	}
	if _, err := next.Refresh(); err != nil {
		_ = ln.Close()
		next.Revoke()
		return pairingSnapshot{}, pairingInternalError("code unavailable")
	}
	srv, err := chatbridge.NewServer(chatbridge.Config{
		Backend:          c.backend,
		Tailscale:        c.tailscale,
		Pairing:          next,
		UpstreamTimeout:  c.upstreamTimeout,
		TailscaleTimeout: c.tailscaleTimeout,
	})
	if err != nil {
		_ = ln.Close()
		next.Revoke()
		return pairingSnapshot{}, pairingInternalError("server")
	}
	httpSrv := newPairingHTTPServer(srv, c.upstreamTimeout)
	done := make(chan struct{})
	run := &pairingRun{
		pairing:  next,
		listener: ln,
		server:   httpSrv,
		done:     done,
	}
	c.pairing = next
	c.port = port
	c.endpoint = endpoint
	c.running = true
	c.run = run
	go func() {
		_ = httpSrv.Serve(ln)
		close(done)
		c.serveExited(run)
	}()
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
	if _, err := c.pairing.Refresh(); err != nil {
		return pairingSnapshot{}, pairingInternalError("code unavailable")
	}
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
			return c.snapshotLocked()
		}
	}
	c.stopLocked()
	return c.snapshotLocked()
}

// Stop revokes any unused code, closes the listener, and keeps paired
// sessions in memory for an existing phone to reconnect on the same port.
func (c *pairingController) Stop() pairingSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	return c.snapshotLocked()
}

func (c *pairingController) stopLocked() {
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
	if run.pairing != nil {
		run.pairing.Revoke()
	}
	_ = run.server.Close()
	_ = run.listener.Close()
	c.running = false
	c.run = nil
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
	if c.pairing != nil {
		snap := c.pairing.Snapshot()
		out.PairedDevices = snap.PairedDevices
		out.Devices = snap.Devices
		if c.running {
			out.State = string(snap.State)
			out.Endpoint = snap.Endpoint
			if snap.State == chatbridge.PairStateActive {
				out.Payload = snap.Payload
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
	return out
}

// Shutdown is the daemon exit path: revoke the unused code, close the
// listener, and drop every in-memory session token.
func (c *pairingController) Shutdown() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked()
	if c.pairing != nil {
		c.pairing.Revoke()
	}
	c.pairing = nil
	c.port = 0
	c.endpoint = ""
	c.closed = true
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
	h.rpc.Register(protocol.MethodChatPairStart, func(_ context.Context, raw json.RawMessage) (any, error) {
		port := defaultPairingPort
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && string(trimmed) != "null" {
			var p struct {
				Port *int `json:"port"`
			}
			if err := json.Unmarshal(trimmed, &p); err != nil {
				return nil, protocol.Errorf(protocol.CodeInvalidParams, "port must be an integer between 1 and 65535")
			}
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
		return h.pairing.Start(port)
	})
	h.rpc.Register(protocol.MethodChatPairSnapshot, func(context.Context, json.RawMessage) (any, error) {
		if h.pairing == nil {
			return pairingSnapshot{State: string(chatbridge.PairStateEmpty)}, nil
		}
		return h.pairing.Snapshot(), nil
	})
	h.rpc.Register(protocol.MethodChatPairRefresh, func(context.Context, json.RawMessage) (any, error) {
		if h.pairing == nil {
			return nil, pairingUnavailableError()
		}
		return h.pairing.Refresh()
	})
	h.rpc.Register(protocol.MethodChatPairUnpair, func(_ context.Context, raw json.RawMessage) (any, error) {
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
		defer c.mu.Unlock()
		if c.pairing != nil {
			c.pairing.Unpair(req.ID)
		}
		return c.snapshotLocked(), nil
	})
	h.rpc.Register(protocol.MethodChatPairStop, func(_ context.Context, raw json.RawMessage) (any, error) {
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
}

var pairingRPCMethods = map[string]struct{}{
	protocol.MethodChatPairStart:    {},
	protocol.MethodChatPairSnapshot: {},
	protocol.MethodChatPairRefresh:  {},
	protocol.MethodChatPairStop:     {},
	protocol.MethodChatPairUnpair:   {},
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
			if _, ok := pairingRPCMethods[req.Method]; ok {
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
