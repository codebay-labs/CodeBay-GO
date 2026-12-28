package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// TunnelConfig configures the desktop outbound relay tunnel.
type TunnelConfig struct {
	URL      string // Relay base URL, e.g. https://relay.example.com
	Key      string
	Target   string // Stable computer ID exposed in /r/<target>/.
	Name     string
	Handler  http.Handler
	OnChange func(connected bool, err error)
}

// Tunnel maintains an outbound WebSocket to a relay server and serves relayed
// HTTP requests from the local chatbridge handler without opening inbound ports.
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

func (t *Tunnel) wsURL() string {
	base := t.cfg.URL
	if strings.HasPrefix(base, "https://") {
		base = "wss://" + strings.TrimPrefix(base, "https://")
	} else {
		base = "ws://" + strings.TrimPrefix(base, "http://")
	}
	return base + "/ws"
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
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	conn, _, err := dialer.DialContext(ctx, t.wsURL(), http.Header{})
	if err != nil {
		return fmt.Errorf("relay connection failed")
	}
	defer func() {
		t.connected.Store(false)
		_ = conn.Close()
	}()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	conn.SetReadLimit(MaxBodyBytes * 2)
	writeFrame := func(f Frame) error {
		raw, err := marshalFrame(f)
		if err != nil {
			return err
		}
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, raw)
	}
	if err := writeFrame(Frame{Type: "register", Key: t.cfg.Key, Target: t.cfg.Target, Name: t.cfg.Name, Protocol: 1}); err != nil {
		return fmt.Errorf("relay register failed")
	}
	var writeMu sync.Mutex
	send := func(f Frame) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeFrame(f)
	}
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return fmt.Errorf("relay disconnected")
		}
		var f Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			continue
		}
		switch f.Type {
		case "registered":
			t.connected.Store(true)
			t.notify(true, nil)
		case "error":
			return fmt.Errorf("relay rejected registration")
		case "request":
			go t.serveRequest(f, send)
		}
	}
}

func (t *Tunnel) serveRequest(f Frame, send func(Frame) error) {
	resp := Frame{Type: "response", ReqID: f.ReqID}
	body, err := base64.StdEncoding.DecodeString(f.Body)
	if err != nil || len(body) > MaxBodyBytes {
		resp.Status = http.StatusBadRequest
		resp.Error = "invalid body"
		_ = send(resp)
		return
	}
	if !strings.HasPrefix(f.Path, "/v1/") || strings.Contains(f.Path, "://") || strings.HasPrefix(f.Path, "//") {
		resp.Status = http.StatusBadRequest
		resp.Error = "invalid path"
		_ = send(resp)
		return
	}
	req := httptest.NewRequest(f.Method, f.Path, bytes.NewReader(body))
	req.Host = "relay.local"
	req = req.WithContext(WithTrustedPeer(req.Context(), f.Remote))
	for name, value := range f.Headers {
		req.Header.Set(name, value)
	}
	req.RemoteAddr = f.Remote + ":0"
	rec := httptest.NewRecorder()
	t.cfg.Handler.ServeHTTP(rec, req)
	result := rec.Result()
	defer result.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(result.Body, MaxBodyBytes))
	resp.Status = result.StatusCode
	resp.Headers = make(map[string]string)
	for _, name := range []string{"Content-Type", "Cache-Control", "WWW-Authenticate"} {
		if v := result.Header.Get(name); v != "" {
			resp.Headers[name] = v
		}
	}
	resp.Body = base64.StdEncoding.EncodeToString(payload)
	_ = send(resp)
}

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }
