package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func testDesktopCert(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "CodeBay Go"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(parsed.RawSubjectPublicKeyInfo)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:])
}

func certPool(t *testing.T, ts *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	return pool
}

func TestNewTunnelValidatesBaseURL(t *testing.T) {
	handler := http.NotFoundHandler()
	cert, _ := testDesktopCert(t)
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}
	valid := []string{
		"https://relay.example.com",
		"https://relay.example.com/",
		"https://relay.example.com:8443",
		"http://127.0.0.1:18787",
		"http://localhost:18787/",
	}
	for _, raw := range valid {
		if _, err := NewTunnel(TunnelConfig{
			URL: raw, Key: "shared-key", Target: "desktop-1234", Handler: handler, TLSConfig: tlsCfg,
		}); err != nil {
			t.Fatalf("NewTunnel(%q): %v", raw, err)
		}
	}
	if _, err := NewTunnel(TunnelConfig{
		URL: "https://relay.example.com", Key: "shared-key", Target: "desktop-1234", Handler: handler,
	}); err == nil {
		t.Fatal("NewTunnel accepted missing inner TLS certificate")
	}
	invalid := []string{
		"relay.example.com",
		"ftp://relay.example.com",
		"http://relay.example.com",
		"https://user@relay.example.com",
		"https://relay.example.com?x=1",
		"https://relay.example.com#frag",
		"https://relay.example.com/prefix",
		"https:///missing-host",
	}
	for _, raw := range invalid {
		if _, err := NewTunnel(TunnelConfig{
			URL: raw, Key: "shared-key", Target: "desktop-1234", Handler: handler, TLSConfig: tlsCfg,
		}); err == nil {
			t.Fatalf("NewTunnel(%q) succeeded, want error", raw)
		}
	}
	normalized, err := NormalizeBaseURL(" HTTPS://Relay.Example.com:8443/ ")
	if err != nil || normalized != "https://Relay.Example.com:8443" {
		t.Fatalf("NormalizeBaseURL = %q, %v", normalized, err)
	}
}

// wsNetConn adapts a phone WebSocket to a net.Conn carrying TLS records.
type wsNetConn struct {
	conn   *websocket.Conn
	read   []byte
	tamper atomic.Bool
}

func (c *wsNetConn) Read(p []byte) (int, error) {
	for len(c.read) == 0 {
		typ, data, err := c.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		if typ == websocket.BinaryMessage {
			c.read = data
		}
	}
	n := copy(p, c.read)
	c.read = c.read[n:]
	return n, nil
}

func (c *wsNetConn) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > MaxStreamFrameBytes {
			n = MaxStreamFrameBytes
		}
		chunk := append([]byte(nil), p[:n]...)
		if c.tamper.Load() && len(chunk) > 1 {
			chunk[len(chunk)/2] ^= 0xff
		}
		if err := c.conn.WriteMessage(websocket.BinaryMessage, chunk); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (c *wsNetConn) Close() error         { return c.conn.Close() }
func (c *wsNetConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *wsNetConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
func (c *wsNetConn) SetDeadline(t time.Time) error {
	_ = c.conn.SetReadDeadline(t)
	return c.conn.SetWriteDeadline(t)
}
func (c *wsNetConn) SetReadDeadline(t time.Time) error  { return c.conn.SetReadDeadline(t) }
func (c *wsNetConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }

func pinConfig(expected string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		MaxVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("certificate fingerprint mismatch")
			}
			sum := sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
			got := hex.EncodeToString(sum[:])
			if subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
				return errors.New("certificate fingerprint mismatch")
			}
			return nil
		},
	}
}

// captureLog records outer WebSocket payloads seen at the relay edge. The
// observer terminates outer TLS/WebSocket exactly like the relay does, so any
// plaintext visible here would also be visible to the relay.
type captureLog struct {
	mu       sync.Mutex
	upstream [][]byte
	down     [][]byte
}

func (l *captureLog) add(up bool, data []byte) {
	cp := append([]byte(nil), data...)
	l.mu.Lock()
	if up {
		l.upstream = append(l.upstream, cp)
	} else {
		l.down = append(l.down, cp)
	}
	l.mu.Unlock()
}

func (l *captureLog) frames() [][]byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([][]byte, 0, len(l.upstream)+len(l.down))
	out = append(out, l.upstream...)
	out = append(out, l.down...)
	return out
}

type wsObserver struct {
	relayURL string
	dialer   *websocket.Dialer
	log      *captureLog
}

func (o *wsObserver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	client, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	upstream, resp, err := o.dialer.Dial(o.relayURL, http.Header{})
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		_ = client.Close()
		return
	}
	done := make(chan struct{}, 2)
	pump := func(src, dst *websocket.Conn, up bool) {
		defer func() { done <- struct{}{} }()
		for {
			mt, data, err := src.ReadMessage()
			if err != nil {
				return
			}
			if mt != websocket.TextMessage && mt != websocket.BinaryMessage {
				continue
			}
			o.log.add(up, data)
			if err := dst.WriteMessage(mt, data); err != nil {
				return
			}
		}
	}
	go pump(client, upstream, true)
	go pump(upstream, client, false)
	<-done
	_ = client.Close()
	_ = upstream.Close()
	<-done
}

type phoneSession struct {
	ws   *wsNetConn
	tls  *tls.Conn
	conn *websocket.Conn
}

func dialPhoneSession(wsURL string, outerRoots *x509.CertPool, pin string) (*phoneSession, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: 5 * time.Second,
		TLSClientConfig:  &tls.Config{RootCAs: outerRoots},
	}
	conn, _, err := dialer.Dial(wsURL, http.Header{})
	if err != nil {
		return nil, err
	}
	ws := &wsNetConn{conn: conn}
	tlsConn := tls.Client(ws, pinConfig(pin))
	_ = tlsConn.SetDeadline(time.Now().Add(8 * time.Second))
	if err := tlsConn.Handshake(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &phoneSession{ws: ws, tls: tlsConn, conn: conn}, nil
}

func (p *phoneSession) close() { _ = p.conn.Close() }

func phoneHTTP(t *testing.T, wsURL string, roots *x509.CertPool, pin string, body []byte) (int, http.Header, []byte, error) {
	t.Helper()
	sess, err := dialPhoneSession(wsURL, roots, pin)
	if err != nil {
		return 0, nil, nil, err
	}
	defer sess.close()
	req, err := http.NewRequest(http.MethodPost, "https://desktop.local/v1/messages?x=1", bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Host = "desktop.local"
	req.Header.Set("Authorization", "Bearer TOP-SECRET-TOKEN-ABCDEF")
	req.Header.Set("Content-Type", "application/json")
	if err := req.Write(sess.tls); err != nil {
		return 0, nil, nil, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(sess.tls), req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, data, nil
}

func toWSS(raw string) string {
	return "wss://" + strings.TrimPrefix(raw, "https://")
}

func TestTunnelForwardsEncryptedRequestsThroughRelay(t *testing.T) {
	const key = "shared-key"
	const target = "desktop-1234"
	relayServer := NewServer(key)
	ts := httptest.NewTLSServer(relayServer)
	defer ts.Close()

	cert, fingerprint := testDesktopCert(t)
	var hits int32
	const requestMarker = "TOP-SECRET-PLAINTEXT-MARKER-1234567890"
	const responseMarker = "RESPONSE-SECRET-MARKER-0987654321"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/rpc" {
			u := websocket.Upgrader{}
			c, err := u.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(8 * time.Second))
			kind, data, err := c.ReadMessage()
			if err == nil {
				_ = c.WriteMessage(kind, data)
			}
			return
		}
		atomic.AddInt32(&hits, 1)
		if r.URL.IsAbs() || r.URL.Scheme != "" || r.URL.Host != "" {
			http.Error(w, "absolute request URI", http.StatusBadRequest)
			return
		}
		peer, ok := TrustedPeer(r.Context())
		if !ok {
			http.Error(w, "missing trusted peer", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(body)
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "start|"+r.Method+"|"+r.URL.RequestURI()+"|"+
			r.Header.Get("Authorization")+"|"+peer+"|"+hex.EncodeToString(sum[:])+"|"+responseMarker+"|")
		_, _ = w.Write(bytes.Repeat([]byte("z"), 140*1024))
	})

	events := make(chan bool, 16)
	tunnel, err := NewTunnel(TunnelConfig{
		URL: ts.URL, Key: key, Target: target, Handler: handler,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
		Dialer:    &websocket.Dialer{HandshakeTimeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: certPool(t, ts)}},
		OnChange:  func(connected bool, _ error) { events <- connected },
	})
	if err != nil {
		t.Fatalf("NewTunnel: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tunnel.Run(ctx)
	waitEvent := func(want bool, what string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case got := <-events:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	waitEvent(true, "tunnel connect")

	// The observer terminates outer TLS/WS and forwards frames unchanged, so
	// anything visible in the captured frames is metadata/data the relay sees.
	log := &captureLog{}
	observer := httptest.NewTLSServer(&wsObserver{
		relayURL: toWSS(ts.URL) + "/r/" + target + "/tunnel",
		dialer:   &websocket.Dialer{HandshakeTimeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: certPool(t, ts)}},
		log:      log,
	})
	defer observer.Close()
	phoneWS := toWSS(observer.URL) + "/r/" + target + "/tunnel"
	outerRoots := certPool(t, observer)

	body := append([]byte(requestMarker+"|"+strings.Repeat("a", 140*1024)+"|"), []byte("tail")...)
	sum := sha256.Sum256(body)
	status, header, data, err := phoneHTTP(t, phoneWS, outerRoots, fingerprint, body)
	if err != nil {
		t.Fatalf("encrypted phone request: %v", err)
	}
	if status != http.StatusCreated {
		t.Fatalf("status = %d body=%s", status, data[:min(len(data), 200)])
	}
	if header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", header.Get("Cache-Control"))
	}
	text := string(data)
	if !strings.HasPrefix(text, "start|POST|/v1/messages?x=1|Bearer TOP-SECRET-TOKEN-ABCDEF|") {
		t.Fatalf("unexpected response prefix: %q", text[:min(len(text), 120)])
	}
	if !strings.Contains(text, "|"+hex.EncodeToString(sum[:])+"|") || !strings.Contains(text, responseMarker) {
		t.Fatalf("response missing request digest or marker")
	}
	if len(data) < 140*1024 {
		t.Fatalf("response length = %d, want large bidirectional transfer", len(data))
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("handler hits = %d, want 1", hits)
	}

	frames := log.frames()
	if len(log.upstream) == 0 || len(log.down) == 0 {
		t.Fatalf("observer captured upstream=%d down=%d frames", len(log.upstream), len(log.down))
	}
	for _, frame := range frames {
		for _, secret := range []string{requestMarker, "TOP-SECRET-TOKEN-ABCDEF", "/v1/messages", responseMarker, "desktop.local"} {
			if bytes.Contains(frame, []byte(secret)) {
				t.Fatalf("relay-visible frame leaked plaintext %q", secret)
			}
		}
	}
	// Binary WebSocket frames carry TLS records only.
	for _, frame := range append(append([][]byte{}, log.upstream...), log.down...) {
		if len(frame) == 0 || len(frame) > MaxStreamFrameBytes {
			t.Fatalf("captured frame size = %d", len(frame))
		}
	}

	// A WebSocket upgraded inside the pinned tunnel must survive a fragmented reply.
	t.Run("nested websocket", func(t *testing.T) {
		phone, err := dialPhoneSession(toWSS(ts.URL)+"/r/"+target+"/tunnel", certPool(t, ts), fingerprint)
		if err != nil {
			t.Fatal(err)
		}
		defer phone.close()
		dialer := websocket.Dialer{NetDialContext: func(context.Context, string, string) (net.Conn, error) { return phone.tls, nil }, HandshakeTimeout: 5 * time.Second}
		inner, _, err := dialer.Dial("ws://localhost/v2/rpc", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer inner.Close()
		inner.SetReadDeadline(time.Now().Add(8 * time.Second))
		payload := bytes.Repeat([]byte("sample"), 64000)
		if err := inner.WriteMessage(websocket.TextMessage, payload); err != nil {
			t.Fatal(err)
		}
		_, out, err := inner.ReadMessage()
		if err != nil || !bytes.Equal(payload, out) {
			t.Fatalf("inner websocket: %v, %d bytes", err, len(out))
		}
	})
	// Wrong pin must reject the desktop certificate.
	_, _, _, err = phoneHTTP(t, phoneWS, outerRoots, strings.Repeat("0", 64), []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "certificate fingerprint mismatch") {
		t.Fatalf("wrong fingerprint error = %v", err)
	}

	// Tampering with inner TLS ciphertext must fail and never reach the handler.
	hitsBefore := atomic.LoadInt32(&hits)
	sess, err := dialPhoneSession(phoneWS, outerRoots, fingerprint)
	if err != nil {
		t.Fatalf("tamper session: %v", err)
	}
	sess.ws.tamper.Store(true)
	req, _ := http.NewRequest(http.MethodPost, "https://desktop.local/v1/messages", strings.NewReader("tampered"))
	req.Host = "desktop.local"
	_ = req.Write(sess.tls)
	if _, err := http.ReadResponse(bufio.NewReader(sess.tls), req); err == nil {
		t.Fatal("tampered ciphertext unexpectedly received a response")
	}
	sess.close()
	if atomic.LoadInt32(&hits) != hitsBefore {
		t.Fatal("tampered request reached the desktop handler")
	}

	// Legacy plaintext protocol and HTTP bypass are rejected.
	health, err := ts.Client().Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", health.StatusCode)
	}
	legacy, err := ts.Client().Get(ts.URL + "/r/" + target + "/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	legacyBody, _ := io.ReadAll(legacy.Body)
	legacy.Body.Close()
	if legacy.StatusCode != http.StatusUpgradeRequired || !strings.Contains(string(legacyBody), "end-to-end encrypted") {
		t.Fatalf("legacy HTTP status=%d body=%q", legacy.StatusCode, legacyBody)
	}
	offline, err := ts.Client().Get(ts.URL + "/r/missing-1234/tunnel")
	if err != nil {
		t.Fatal(err)
	}
	offline.Body.Close()
	if offline.StatusCode != http.StatusBadGateway {
		t.Fatalf("offline tunnel status = %d", offline.StatusCode)
	}

	oldDialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second, TLSClientConfig: &tls.Config{RootCAs: certPool(t, ts)}}
	oldConn, _, err := oldDialer.Dial(toWSS(ts.URL)+"/ws", http.Header{})
	if err != nil {
		t.Fatalf("legacy ws dial: %v", err)
	}
	reg, _ := marshalFrame(Frame{Type: "register", Key: key, Target: target, Name: "old", Protocol: 1})
	if err := oldConn.WriteMessage(websocket.TextMessage, reg); err != nil {
		t.Fatal(err)
	}
	_ = oldConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, raw, err := oldConn.ReadMessage()
	oldConn.Close()
	if err != nil {
		t.Fatalf("legacy register response: %v", err)
	}
	var legacyErr Frame
	if err := jsonUnmarshal(raw, &legacyErr); err != nil || legacyErr.Type != "error" || legacyErr.Error != "upgrade_required" {
		t.Fatalf("legacy register response = %s", raw)
	}

	// Reconnect after the relay drops the desktop connection.
	fake, _, err := oldDialer.Dial(toWSS(ts.URL)+"/ws", http.Header{})
	if err != nil {
		t.Fatalf("fake desktop dial: %v", err)
	}
	reg2, _ := marshalFrame(Frame{Type: "register", Key: key, Target: target, Name: "replacement", Protocol: TunnelProtocolVersion})
	if err := fake.WriteMessage(websocket.TextMessage, reg2); err != nil {
		t.Fatal(err)
	}
	_ = fake.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, _, err := fake.ReadMessage(); err != nil {
		t.Fatalf("fake desktop registration: %v", err)
	}
	waitEvent(false, "tunnel disconnect")
	waitEvent(true, "tunnel reconnect")
	defer fake.Close()

	afterBody := []byte("after-reconnect")
	afterSum := sha256.Sum256(afterBody)
	status, _, data, err = phoneHTTP(t, phoneWS, outerRoots, fingerprint, afterBody)
	if err != nil {
		t.Fatalf("request after reconnect: %v", err)
	}
	if status != http.StatusCreated || !strings.Contains(string(data), "|"+hex.EncodeToString(afterSum[:])+"|") {
		t.Fatalf("after reconnect status=%d", status)
	}
}

func TestRelayBurstDoesNotDropPendingResponse(t *testing.T) {
	dc := &desktopConn{}
	ps := &phoneStream{dc: dc, out: make(chan []byte, 1), done: make(chan struct{})}
	ps.once.Do(func() {}) // No live socket in this queue test.
	s := NewServer("shared-key")
	s.streams[1] = ps
	ps.out <- []byte("first")
	go func() { time.Sleep(20 * time.Millisecond); <-ps.out }()
	s.dispatchBinary(dc, encodeStreamFrame(1, []byte("last")))
	select {
	case data := <-ps.out:
		if string(data) != "last" {
			t.Fatal("lost response")
		}
	case <-time.After(time.Second):
		t.Fatal("response stalled")
	}
}

func TestTunnelBurstDoesNotDropPendingRequest(t *testing.T) {
	sc := &tunnelStream{
		in: make(chan []byte, 1), closed: make(chan struct{}),
		remove: func(uint64) {}, sendClose: func(uint64) {},
	}
	sc.in <- []byte("first")
	first := make(chan []byte, 1)
	go func() {
		time.Sleep(20 * time.Millisecond)
		first <- <-sc.in
	}()
	sc.deliver([]byte("last"))
	if got := <-first; string(got) != "first" {
		t.Fatalf("first request frame = %q", got)
	}
	select {
	case <-sc.closed:
		t.Fatal("brief backpressure closed the desktop stream")
	case got := <-sc.in:
		if string(got) != "last" {
			t.Fatalf("last request frame = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("request frame lost")
	}
}
