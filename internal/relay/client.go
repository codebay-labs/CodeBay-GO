package relay

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

var (
	ErrUnauthorized    = errors.New("relay rejected registration: unauthorized")
	ErrUpgradeRequired = errors.New("relay requires upgrade")
)

// TunnelConfig configures the desktop outbound relay tunnel.
type TunnelConfig struct {
	URL     string // Relay base URL, e.g. https://relay.example.com
	Key     string
	Target  string // Stable computer ID exposed in /r/<target>/.
	Name    string
	Handler http.Handler
	// TLSConfig terminates the inner TLS 1.3 session for each phone stream.
	// Certificates is required; MinVersion/MaxVersion are forced to TLS 1.3.
	TLSConfig *tls.Config
	// Dialer optionally overrides the outer relay WebSocket dialer (for custom
	// trust roots); the default verifies the relay TLS certificate normally.
	Dialer   *websocket.Dialer
	OnChange func(connected bool, err error)
}

// Tunnel maintains an outbound WebSocket to a relay server and serves phone
// connections from the local chatbridge handler without opening inbound ports.
// Each phone request is an opaque byte stream terminated by TLS 1.3 locally.
type Tunnel struct {
	cfg       TunnelConfig
	connected atomic.Bool
}

// Connected reports whether the last registration with the relay succeeded.
func (t *Tunnel) Connected() bool { return t.connected.Load() }

// NewTunnel validates cfg and returns a tunnel.
func NewTunnel(cfg TunnelConfig) (*Tunnel, error) {
	u, err := NormalizeBaseURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	if cfg.Key == "" || !validID(cfg.Target) || cfg.Handler == nil {
		return nil, fmt.Errorf("relay: url, key, target and handler are required")
	}
	if cfg.TLSConfig == nil || len(cfg.TLSConfig.Certificates) == 0 {
		return nil, fmt.Errorf("relay: tls certificate is required")
	}
	tlsCfg := cfg.TLSConfig.Clone()
	tlsCfg.MinVersion = tls.VersionTLS13
	tlsCfg.MaxVersion = tls.VersionTLS13
	cfg.TLSConfig = tlsCfg
	cfg.URL = u
	return &Tunnel{cfg: cfg}, nil
}

// NormalizeBaseURL validates a relay origin and removes trailing slashes.
// Credentials, query strings, fragments and paths are rejected so callers can
// safely append "/ws" or "/r/<id>" without ambiguity.
func NormalizeBaseURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", fmt.Errorf("relay: url is required")
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return "", fmt.Errorf("relay: url must be an https origin without query or path")
	}
	if !strings.EqualFold(parsed.Scheme, "https") && !strings.EqualFold(parsed.Scheme, "http") {
		return "", fmt.Errorf("relay: url must start with https://")
	}
	if !isLoopbackHost(parsed.Hostname()) && !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("relay: insecure relay url")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Path = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func wsBaseURL(base string) string {
	if strings.HasPrefix(base, "https://") {
		return "wss://" + strings.TrimPrefix(base, "https://")
	}
	return "ws://" + strings.TrimPrefix(base, "http://")
}

func (t *Tunnel) wsURL() string {
	return wsBaseURL(t.cfg.URL) + "/ws"
}

// Run keeps the tunnel connected until ctx is canceled. It reports connection
// state changes through OnChange.
func (t *Tunnel) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			t.notify(false, nil)
			return
		}
		err := t.runOnce(ctx)
		if t.connected.Swap(false) {
			backoff = time.Second
		}
		t.notify(false, err)
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (t *Tunnel) notify(connected bool, err error) {
	if t.cfg.OnChange != nil {
		t.cfg.OnChange(connected, err)
	}
}

func (t *Tunnel) runOnce(ctx context.Context) error {
	dialer := t.cfg.Dialer
	if dialer == nil {
		dialer = &websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	}
	conn, _, err := dialer.DialContext(ctx, t.wsURL(), http.Header{})
	if err != nil {
		return fmt.Errorf("relay connection failed")
	}
	conn.SetReadLimit(MaxStreamFrameBytes + 8 + 1024)
	// Control frames keep idle proxies alive and bound silent half-open connections.
	const pingInterval = 15 * time.Second
	renew := func(string) error { return conn.SetReadDeadline(time.Now().Add(3 * pingInterval)) }
	conn.SetPongHandler(renew)
	_ = renew("")
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					_ = conn.Close()
					return
				}
			case <-ctx.Done():
				_ = conn.Close()
				return
			case <-stopWatch:
				return
			}
		}
	}()

	var writeMu sync.Mutex
	writeMessage := func(kind int, raw []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(kind, raw)
	}
	sendFrame := func(f Frame) error {
		raw, err := marshalFrame(f)
		if err != nil {
			return err
		}
		return writeMessage(websocket.TextMessage, raw)
	}
	sendBinary := func(frame []byte) error {
		return writeMessage(websocket.BinaryMessage, frame)
	}
	if err := sendFrame(Frame{Type: "register", Key: t.cfg.Key, Target: t.cfg.Target, Name: t.cfg.Name, Protocol: TunnelProtocolVersion}); err != nil {
		_ = conn.Close()
		return fmt.Errorf("relay register failed")
	}

	listener := newStreamListener()
	srv := &http.Server{
		Handler:           t.cfg.Handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ErrorLog:          log.New(io.Discard, "", 0),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if p, ok := c.(interface{ TrustedPeer() string }); ok {
				ctx = WithTrustedPeer(ctx, p.TrustedPeer())
			}
			if secure, ok := c.(interface{ ConnectionState() tls.ConnectionState }); ok {
				ctx = context.WithValue(ctx, tlsStateKey{}, secure.ConnectionState)
			}
			return ctx
		},
	}
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(listener)
	}()

	var streamsMu sync.Mutex
	streams := make(map[uint64]*tunnelStream)
	defer func() {
		listener.Close()
		streamsMu.Lock()
		remaining := make([]*tunnelStream, 0, len(streams))
		for _, sc := range streams {
			remaining = append(remaining, sc)
		}
		streams = make(map[uint64]*tunnelStream)
		streamsMu.Unlock()
		for _, sc := range remaining {
			sc.abort()
		}
		_ = srv.Close()
		_ = conn.Close()
		<-serveDone
	}()
	removeStream := func(id uint64) {
		streamsMu.Lock()
		delete(streams, id)
		streamsMu.Unlock()
	}

	registered := false
	for {
		typ, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("relay disconnected")
		}
		if typ == websocket.BinaryMessage {
			id, payload, ok := decodeStreamFrame(raw)
			if !ok || len(payload) > MaxStreamFrameBytes {
				continue
			}
			streamsMu.Lock()
			sc := streams[id]
			streamsMu.Unlock()
			if sc != nil {
				sc.deliver(payload)
			}
			continue
		}
		if typ != websocket.TextMessage {
			continue
		}
		var f Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			continue
		}
		switch f.Type {
		case "registered":
			if f.Protocol != TunnelProtocolVersion {
				return ErrUpgradeRequired
			}
			if !registered {
				registered = true
				t.connected.Store(true)
				t.notify(true, nil)
			}
		case "error":
			if f.Error == "upgrade_required" {
				return ErrUpgradeRequired
			}
			if f.Error == "unauthorized" {
				return ErrUnauthorized
			}
			return fmt.Errorf("relay rejected registration")
		case "open":
			if !registered || f.Stream == 0 {
				continue
			}
			streamsMu.Lock()
			if _, exists := streams[f.Stream]; exists {
				streamsMu.Unlock()
				continue
			}
			sc := &tunnelStream{
				id:         f.Stream,
				remote:     f.Remote,
				in:         make(chan []byte, 32),
				closed:     make(chan struct{}),
				sendBinary: sendBinary,
				sendClose: func(id uint64) {
					_ = sendFrame(Frame{Type: "close", Stream: id})
				},
				remove: removeStream,
			}
			streams[f.Stream] = sc
			streamsMu.Unlock()
			wrapped := &peerTLSConn{Conn: tls.Server(sc, t.cfg.TLSConfig), peer: f.Remote}
			if !listener.push(wrapped) {
				removeStream(f.Stream)
				sc.abort()
			}
		case "close":
			streamsMu.Lock()
			sc := streams[f.Stream]
			delete(streams, f.Stream)
			streamsMu.Unlock()
			if sc != nil {
				sc.closeRemote()
			}
		}
	}
}

// tunnelStream adapts one relayed phone stream to a net.Conn carrying the inner
// TLS 1.3 session.
type tunnelStream struct {
	id         uint64
	remote     string
	in         chan []byte
	closed     chan struct{}
	left       []byte
	once       sync.Once
	sendBinary func([]byte) error
	sendClose  func(uint64)
	remove     func(uint64)

	deadlineMu    sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time
}

func (s *tunnelStream) deliver(payload []byte) {
	select {
	case s.in <- payload:
	case <-s.closed:
	default:
		// TLS and nested WebSocket readers can briefly lag a burst of frames.
		// Apply the same bounded backpressure as relay-to-phone delivery;
		// closing immediately here truncates an otherwise healthy request.
		timer := time.NewTimer(streamBurstTimeout)
		defer timer.Stop()
		select {
		case s.in <- payload:
		case <-s.closed:
		case <-timer.C:
			s.closeLocal()
		}
	}
}

func (s *tunnelStream) closeLocal() {
	s.once.Do(func() {
		s.remove(s.id)
		s.sendClose(s.id)
		close(s.closed)
	})
}

func (s *tunnelStream) closeRemote() {
	s.once.Do(func() {
		close(s.closed)
	})
}

func (s *tunnelStream) abort() {
	s.once.Do(func() {
		close(s.closed)
	})
}

func (s *tunnelStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if len(s.left) > 0 {
			n := copy(p, s.left)
			s.left = s.left[n:]
			return n, nil
		}
		var timer *time.Timer
		var timeout <-chan time.Time
		s.deadlineMu.Lock()
		deadline := s.readDeadline
		s.deadlineMu.Unlock()
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(d)
			timeout = timer.C
		}
		select {
		case chunk := <-s.in:
			if timer != nil {
				timer.Stop()
			}
			s.left = chunk
		case <-s.closed:
			if timer != nil {
				timer.Stop()
			}
			return 0, io.EOF
		case <-timeout:
			return 0, os.ErrDeadlineExceeded
		}
	}
}

func (s *tunnelStream) Write(p []byte) (int, error) {
	select {
	case <-s.closed:
		return 0, io.ErrClosedPipe
	default:
	}
	written := 0
	for len(p) > 0 {
		s.deadlineMu.Lock()
		deadline := s.writeDeadline
		s.deadlineMu.Unlock()
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return written, os.ErrDeadlineExceeded
		}
		n := len(p)
		if n > MaxStreamFrameBytes {
			n = MaxStreamFrameBytes
		}
		if err := s.sendBinary(encodeStreamFrame(s.id, p[:n])); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

func (s *tunnelStream) Close() error {
	s.closeLocal()
	return nil
}

func (s *tunnelStream) LocalAddr() net.Addr {
	return streamAddr{network: "tcp", address: "relay.local:443"}
}

func (s *tunnelStream) RemoteAddr() net.Addr {
	host := s.remote
	if host == "" {
		host = "unknown"
	}
	return streamAddr{network: "tcp", address: net.JoinHostPort(host, "0")}
}

func (s *tunnelStream) SetDeadline(t time.Time) error {
	_ = s.SetReadDeadline(t)
	return s.SetWriteDeadline(t)
}

func (s *tunnelStream) SetReadDeadline(t time.Time) error {
	s.deadlineMu.Lock()
	s.readDeadline = t
	s.deadlineMu.Unlock()
	return nil
}

func (s *tunnelStream) SetWriteDeadline(t time.Time) error {
	s.deadlineMu.Lock()
	s.writeDeadline = t
	s.deadlineMu.Unlock()
	return nil
}

type streamAddr struct {
	network string
	address string
}

func (a streamAddr) Network() string { return a.network }
func (a streamAddr) String() string  { return a.address }

type peerTLSConn struct {
	*tls.Conn
	peer string
}

func (c *peerTLSConn) TrustedPeer() string { return c.peer }

type streamListener struct {
	ch     chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newStreamListener() *streamListener {
	return &streamListener{ch: make(chan net.Conn, 32), closed: make(chan struct{})}
}

func (l *streamListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.ch:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *streamListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *streamListener) Addr() net.Addr {
	return streamAddr{network: "tcp", address: "relay.local:443"}
}

func (l *streamListener) push(conn net.Conn) bool {
	select {
	case l.ch <- conn:
		return true
	case <-l.closed:
		return false
	default:
		return false
	}
}

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }

var _ net.Conn = (*tunnelStream)(nil)

// InnerTLSState returns the authenticated state of an opaque relay stream.
// The wrapper adds transport metadata so net/http cannot set Request.TLS itself.
type tlsStateKey struct{}

func InnerTLSState(ctx context.Context) *tls.ConnectionState {
	if get, ok := ctx.Value(tlsStateKey{}).(func() tls.ConnectionState); ok {
		value := get()
		if value.HandshakeComplete {
			return &value
		}
	}
	return nil
}
