package contextengine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestControlPlaneAndTLSResponseFraming(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	var hit atomic.Int32
	modelLooking := anthropicBody("fixture", testModel, fourLargeBatches())
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-only" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("provider auth changed or CONNECT auth leaked")
		}
		switch r.URL.Path {
		case "/backend-api/wham/accounts/check":
			if r.URL.RawQuery != "example=1" {
				t.Error("lost query")
			}
			if r.Method == http.MethodPost {
				b, _ := io.ReadAll(r.Body)
				if !bytes.Equal(b, modelLooking) {
					t.Error("control POST body changed")
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush() // no Content-Length
			_, _ = io.WriteString(w, `{"accounts":[]}`)
		case "/redirect":
			w.Header().Set("Location", "https://other.example/route")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "/no-content":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("unexpected model request reached upstream")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer mock.Close()
	e.httpClientOnce.Do(func() {
		e.httpClientVal = mock.Client()
		e.httpClientVal.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "one", Agent: "codex", Model: testModel, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.BindURL(mock.URL, "openai"); err != nil {
		t.Fatal(err)
	}
	origin, root, _, ok := rt.MITMTarget()
	if !ok {
		t.Fatal("MITM unavailable")
	}
	u, _ := url.Parse(origin)
	cert, _ := os.ReadFile(root)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cert) {
		t.Fatal("CA unavailable")
	}
	transport := &http.Transport{Proxy: http.ProxyURL(u), TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		var body io.Reader
		if method == http.MethodPost {
			body = bytes.NewReader(modelLooking)
		}
		req, _ := http.NewRequestWithContext(ctx, method, mock.URL+"/backend-api/wham/accounts/check?example=1", body)
		req.Header.Set("Authorization", "Bearer synthetic-only")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || string(raw) != `{"accounts":[]}` || len(resp.TransferEncoding) != 1 || resp.TransferEncoding[0] != "chunked" {
			t.Fatalf("status=%d TE=%v body=%q err=%v", resp.StatusCode, resp.TransferEncoding, raw, err)
		}
	}
	for _, tc := range []struct {
		path   string
		status int
	}{{"/redirect", 307}, {"/no-content", 204}} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, mock.URL+tc.path, nil)
		req.Header.Set("Authorization", "Bearer synthetic-only")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != tc.status {
			t.Fatalf("status=%d err=%v", resp.StatusCode, err)
		}
		if tc.status == 307 && resp.Header.Get("Location") != "https://other.example/route" {
			t.Error("redirect changed")
		}
	}
	if hit.Load() != 4 || e.store.countContents("one") != 0 {
		t.Fatal("control requests mutated model plan or redirects were followed")
	}
	rt.mu.Lock()
	turn := rt.turn
	state := rt.status
	rt.mu.Unlock()
	if turn != 0 || state.At != 0 {
		t.Fatalf("control plane affected model state: %d", turn)
	}

	// An authenticated CONNECT from a different route cannot reach this
	// route's explicit provider, and missing Basic credentials are rejected.
	other, _ := e.OpenRoute(ctx, RouteOptions{SessionID: "two", Agent: "codex", Model: testModel})
	hostport := mock.Listener.Addr().String()
	for _, tc := range []struct{ token, want string }{{"", "407"}, {other.token, "403"}} {
		conn, _, status := proxyConnect(t, u.Host, hostport, "codebay-ctx", tc.token)
		conn.Close()
		if !strings.Contains(status, tc.want) {
			t.Fatalf("unexpected CONNECT status %s", status)
		}
	}
	conn, _, status := proxyConnect(t, u.Host, hostport, "codebay-ctx", rt.token)
	if !strings.Contains(status, "200") {
		t.Fatal(status)
	}
	tlsConn := tls.Client(conn, &tls.Config{RootCAs: roots, ServerName: "127.0.0.1"})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(tlsConn, "GET /backend-api/codex/responses HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", hostport)
	resp, err := http.ReadResponse(bufio.NewReader(tlsConn), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	tlsConn.Close()
	if resp.StatusCode != 426 || hit.Load() != 4 {
		t.Fatalf("unsupported WS was forwarded or failed ambiguously: %d", resp.StatusCode)
	}

	// Revocation of an already-open, authenticated CONNECT also closes it.
	conn, _, status = proxyConnect(t, u.Host, hostport, "codebay-ctx", rt.token)
	if !strings.Contains(status, "200") {
		t.Fatal(status)
	}
	tlsConn = tls.Client(conn, &tls.Config{RootCAs: roots, ServerName: "127.0.0.1"})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatal(err)
	}
	e.CloseRoute("one")
	_ = tlsConn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := tlsConn.Read(make([]byte, 1)); err == nil {
		t.Fatal("revoked route's active connection remained open")
	}
	tlsConn.Close()
}

func TestPublicEgressRejectsPrivateAndPinsDNS(t *testing.T) {
	ctx := context.Background()
	for _, addr := range []string{"0.1.2.3", "127.0.0.1", "10.0.1.1", "172.16.0.1", "192.168.0.1", "169.254.169.254", "100.64.0.1", "::1", "fc00::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1"} {
		if isPublicIP(netip.MustParseAddr(addr)) {
			t.Errorf("private address passed: %s", addr)
		}
	}
	var called string
	dial := func(_ context.Context, _ string, addr string) (net.Conn, error) {
		called = addr
		return nil, errors.New("fixture")
	}
	lookup := func(_ context.Context, _ string, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.1.2.3"), netip.MustParseAddr("10.0.0.1")}, nil
	}
	if _, err := dialCheckedPublic(ctx, "tcp", "model.example:443", lookup, dial); err == nil || called != "" {
		t.Fatal("mixed private DNS resolution reached dial")
	}
	lookup = func(_ context.Context, _ string, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	_, _ = dialCheckedPublic(ctx, "tcp", "model.example:443", lookup, dial)
	if called != "8.8.8.8:443" {
		t.Fatalf("resolved IP not pinned: %s", called)
	}
}

func TestCodexOAuthBlindTunnelRestrictedAndRevoked(t *testing.T) {
	e := newTestEngine(t, "", 0)
	var destination atomic.Value
	e.publicDial = func(_ context.Context, _ string, addr string) (net.Conn, error) {
		destination.Store(addr)
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
		return a, nil
	}
	rt, _ := e.OpenRoute(context.Background(), RouteOptions{SessionID: "auth", Agent: "codex"})
	origin, _, _, ok := rt.MITMTarget()
	if !ok {
		t.Fatal("MITM unavailable")
	}
	u, _ := url.Parse(origin)
	conn, _, status := proxyConnect(t, u.Host, "auth.openai.com:443", "codebay-ctx", rt.token)
	if !strings.Contains(status, "200") {
		t.Fatal(status)
	}
	msg := []byte("opaque TLS record fixture")
	if _, err := conn.Write(msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("not a blind tunnel: %v", err)
	}
	if destination.Load() != "auth.openai.com:443" {
		t.Fatal("unexpected egress destination")
	}
	e.CloseRoute("auth")
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("revoked tunnel remained open")
	}
	conn.Close()
}

func TestCodexBudgetBelongsToWireModel(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt, _ := e.OpenRoute(context.Background(), RouteOptions{SessionID: "budget", Agent: "codex", Model: `"gpt-6.3-astra"`, Window: 258400, MaxOutput: 4000, Tools: true})
	req := func(model string) *prepareResult {
		return rt.prepare(responsesBody("fixture", model, nil, 0), "openai", "/v1/responses", model, "fixture")
	}
	if r := req("gpt-6.3-astra"); r.Window != 258400 {
		t.Fatalf("initial window=%d", r.Window)
	}
	if r := req("gpt-6.2-astra"); r.Window != 0 || r.Reason != "unknown model window; observe only" {
		t.Fatalf("different model borrowed previous window: %+v", r)
	}
	if err := e.UpdateRoute("budget", RouteUpdate{ProviderID: "initial-provider"}); err != nil {
		t.Fatal(err)
	}
	if r := req("gpt-6.3-astra"); r.Window != 258400 {
		t.Fatalf("first session bind lost initial catalog: %d", r.Window)
	}
	if err := e.UpdateRoute("budget", RouteUpdate{Model: "gpt-6.2-astra"}); err != nil {
		t.Fatal(err)
	}
	if r := req("gpt-6.2-astra"); r.Window != 0 {
		t.Fatal("switch reused stale window")
	}
	if err := e.UpdateRoute("budget", RouteUpdate{Model: "gpt-6.2-astra", Window: 100000}); err != nil {
		t.Fatal(err)
	}
	if r := req("gpt-6.2-astra"); r.Window != 100000 {
		t.Fatalf("live window=%d", r.Window)
	}
	if err := e.UpdateRoute("budget", RouteUpdate{ProviderID: "replacement-provider"}); err != nil {
		t.Fatal(err)
	}
	if r := req("gpt-6.2-astra"); r.Window != 0 {
		t.Fatal("replacement provider reused stale window")
	}
}

func TestMITMTruncatedResponseRemainsTruncated(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		writer := newRawResponseWriter(server, http.MethodGet)
		_, _ = writer.Write([]byte("partial"))
		writer.finish(false)
	}()
	resp, err := http.ReadResponse(bufio.NewReader(client), &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "partial" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated response falsely completed: %q, %v", body, err)
	}
	<-done
}

func TestExplicitProviderPrivateIPScopedToOneRoute(t *testing.T) {
	e := newTestEngine(t, "", 0)
	first, _ := e.OpenRoute(context.Background(), RouteOptions{SessionID: "one", Agent: "codex"})
	second, _ := e.OpenRoute(context.Background(), RouteOptions{SessionID: "two", Agent: "codex"})
	if _, err := first.BindURL("https://192.168.1.1:8443", "openai"); err != nil {
		t.Fatal(err)
	}
	if !first.mitmHostAllowed("192.168.1.1:8443") || first.mitmPublicOnly("192.168.1.1:8443") {
		t.Fatal("explicit private IP unavailable")
	}
	if second.mitmHostAllowed("192.168.1.1:8443") || !second.mitmPublicOnly("192.168.1.1:8443") || !first.mitmPublicOnly("192.168.1.1:443") {
		t.Fatal("private binding escaped route/port")
	}
	if _, err := first.BindURL("https://169.254.169.254", "openai"); err != nil {
		t.Fatal(err)
	}
	if !first.mitmPublicOnly("169.254.169.254:443") {
		t.Fatal("link-local destination escaped public checks")
	}
}
