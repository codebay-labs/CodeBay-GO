package chatbridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newPairTestServer(t *testing.T, backend Backend, staticToken string) (*Server, *Pairing, *pairFakeClock, string) {
	t.Helper()
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	_, code := decodePairPayload(t, payload)
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Token:           staticToken,
		Pairing:         pairing,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return server, pairing, clock, code
}

func pairRequestWith(server *Server, method, target, body, authorization string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = tailRemote
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

func decodePairToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("pair status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("pair Cache-Control = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("pair content-type = %q", ct)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("pair response not JSON: %v", err)
	}
	if err := ValidateSessionToken(body.Token); err != nil {
		t.Fatalf("pair response token invalid: %v", err)
	}
	if strings.Contains(rec.Body.String(), "pair") || strings.Contains(rec.Body.String(), "codebay.chat.pair") {
		t.Fatal("pair response contains non-token fields")
	}
	return body.Token
}

func TestPairRouteAuthIsolationAndErrors(t *testing.T) {
	backend := newFakeBackend()
	server, pairing, _, code := newPairTestServer(t, backend, testToken)
	wrongCode := strings.Repeat("A", PairCodeLength-1) + "Q"

	// The pair code can only call POST /v1/pair, never group routes.
	rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+code, nil)
	msg := assertError(t, rec, http.StatusUnauthorized)
	if msg != "unauthorized" {
		t.Fatalf("unauthorized message = %q", msg)
	}
	if rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
	}
	rec = pairRequestWith(server, http.MethodPost, "/v1/messages", `{"group_id":"g1","topic_id":"t1","text":"hi"}`, "Bearer "+code, nil)
	assertError(t, rec, http.StatusUnauthorized)
	gets, creates, pages, sends := backend.counts()
	if gets != 0 || creates != 0 || pages != 0 || sends != 0 {
		t.Fatalf("pair code reached backend: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
	}

	// Invalid, missing, static, and malformed tokens share one generic 401.
	unauthorizedBodies := make(map[string]struct{})
	authCases := []struct {
		name string
		auth string
	}{
		{"missing", ""},
		{"wrong code", "Bearer " + wrongCode},
		{"legacy static token", "Bearer " + testToken},
		{"malformed bearer", "Basic " + code},
		{"short bearer", "Bearer short"},
		{"empty bearer", "Bearer "},
		{"two headers", "Bearer " + code},
	}
	for _, tc := range authCases {
		var rec *httptest.ResponseRecorder
		if tc.name == "two headers" {
			req := httptest.NewRequest(http.MethodPost, "/v1/pair", strings.NewReader(`{}`))
			req.RemoteAddr = tailRemote
			req.Header.Set("Content-Type", "application/json")
			req.Header.Add("Authorization", "Bearer "+code)
			req.Header.Add("Authorization", "Bearer "+code)
			rec = httptest.NewRecorder()
			server.ServeHTTP(rec, req)
		} else {
			rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, tc.auth, nil)
		}
		got := assertError(t, rec, http.StatusUnauthorized)
		if got != "unauthorized" {
			t.Fatalf("%s unauthorized message = %q", tc.name, got)
		}
		if strings.Contains(rec.Body.String(), code) || strings.Contains(rec.Body.String(), testToken) || strings.Contains(rec.Body.String(), wrongCode) {
			t.Fatalf("%s leaked credential in error body", tc.name)
		}
		unauthorizedBodies[rec.Body.String()] = struct{}{}
	}
	if len(unauthorizedBodies) != 1 {
		t.Fatalf("401 bodies differ: %d variants", len(unauthorizedBodies))
	}

	// Method, query, body, and content-type failures do not consume the code.
	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
		mutate func(*http.Request)
		want   int
	}{
		{"wrong method", http.MethodGet, "/v1/pair", "", nil, http.StatusMethodNotAllowed},
		{"query", http.MethodPost, "/v1/pair?x=1", `{}`, nil, http.StatusBadRequest},
		{"empty body", http.MethodPost, "/v1/pair", "", func(r *http.Request) {
			r.Header.Set("Content-Type", "application/json")
		}, http.StatusBadRequest},
		{"bad json", http.MethodPost, "/v1/pair", "not-json", nil, http.StatusBadRequest},
		{"unknown field", http.MethodPost, "/v1/pair", `{"x":1}`, nil, http.StatusBadRequest},
		{"trailing json", http.MethodPost, "/v1/pair", `{} {}`, nil, http.StatusBadRequest},
		{"wrong content type", http.MethodPost, "/v1/pair", `{}`, func(r *http.Request) {
			r.Header.Set("Content-Type", "text/plain")
		}, http.StatusUnsupportedMediaType},
		{"too large", http.MethodPost, "/v1/pair", strings.Repeat(" ", DefaultMaxBodyBytes+10), nil, http.StatusRequestEntityTooLarge},
	} {
		rec := pairRequestWith(server, tc.method, tc.target, tc.body, "Bearer "+code, tc.mutate)
		msg := assertError(t, rec, tc.want)
		if strings.Contains(rec.Body.String(), code) || strings.Contains(msg, code) {
			t.Fatalf("%s leaked code", tc.name)
		}
		if tc.want == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != "POST" {
			t.Fatalf("Allow = %q", rec.Header().Get("Allow"))
		}
	}
	if !pairing.CheckPairCode(code) {
		t.Fatal("failed pair request consumed the code")
	}
	if snap := pairing.Snapshot(); snap.State != PairStateActive {
		t.Fatalf("state after failed pair requests = %q", snap.State)
	}

	// A valid request consumes the code once and returns a session token.
	rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil)
	token := decodePairToken(t, rec)
	if token == code || token == testToken {
		t.Fatal("session token reused another credential")
	}
	if strings.Contains(rec.Body.String(), code) || strings.Contains(rec.Body.String(), testToken) {
		t.Fatal("pair response leaked code or static token")
	}
	rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil)
	msg = assertError(t, rec, http.StatusUnauthorized)
	if msg != "unauthorized" {
		t.Fatalf("used code message = %q", msg)
	}
	if _, ok := unauthorizedBodies[rec.Body.String()]; !ok {
		t.Fatal("used code 401 body differs from other invalid/expired codes")
	}

	// A session token works for group routes but cannot exchange for a code.
	rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+token, nil)
	assertError(t, rec, http.StatusUnauthorized)
	rec = pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("session groups status = %d; body=%s", rec.Code, rec.Body.String())
	}
	// A refreshed active pair code still cannot call group routes.
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, activeCode := decodePairPayload(t, payload)
	rec = pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+activeCode, nil)
	assertError(t, rec, http.StatusUnauthorized)

	// Legacy serve mode keeps its static token for group routes but has no pair route.
	legacy, err := NewServer(Config{Backend: backend, Tailscale: newFakeTailscale(), Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	if rec := pairRequestWith(legacy, http.MethodGet, "/v1/groups", "", "Bearer "+testToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("legacy groups status = %d", rec.Code)
	}
	rec = pairRequestWith(legacy, http.MethodPost, "/v1/pair", `{}`, "Bearer "+testToken, nil)
	assertError(t, rec, http.StatusUnauthorized)
	rec = pairRequestWith(legacy, http.MethodGet, "/v1/groups", "", "", nil)
	assertError(t, rec, http.StatusUnauthorized)
}

func TestPairRouteConcurrentSingleSuccess(t *testing.T) {
	backend := newFakeBackend()
	server, pairing, _, code := newPairTestServer(t, backend, "")
	const workers = 24
	type result struct {
		token string
		code  int
		body  string
	}
	results := make(chan result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil)
			var token string
			if rec.Code == http.StatusOK {
				var body struct {
					Token string `json:"token"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err == nil {
					token = body.Token
				}
			}
			results <- result{token: token, code: rec.Code, body: rec.Body.String()}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	var token string
	for res := range results {
		switch res.code {
		case http.StatusOK:
			successes++
			token = res.token
			if err := ValidateSessionToken(token); err != nil {
				t.Fatalf("concurrent success token invalid: %v", err)
			}
		case http.StatusUnauthorized:
			if !strings.Contains(res.body, `"unauthorized"`) {
				t.Fatalf("concurrent 401 body = %s", res.body)
			}
		default:
			t.Fatalf("concurrent pair status = %d body=%s", res.code, res.body)
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent pair successes = %d, want 1", successes)
	}
	if !pairing.ValidSession(token) {
		t.Fatal("issue token not valid after concurrent pair")
	}
	gets, creates, pages, sends := backend.counts()
	if gets != 0 || creates != 0 || pages != 0 || sends != 0 {
		t.Fatalf("pair route reached backend: %d/%d/%d/%d", gets, creates, pages, sends)
	}
}

func TestPairRouteExpiryRevokeRestartAndSessionAuth(t *testing.T) {
	backend := newFakeBackend()
	server, pairing, clock, code := newPairTestServer(t, backend, "")
	firstToken := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil))

	// Expiry is clock-driven; sessions remain usable until the process ends.
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, expiringCode := decodePairPayload(t, payload)
	clock.Advance(PairCodeTTL)
	rec := pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+expiringCode, nil)
	if msg := assertError(t, rec, http.StatusUnauthorized); msg != "unauthorized" {
		t.Fatalf("expired code message = %q", msg)
	}
	if snap := pairing.Snapshot(); snap.State != PairStateExpired {
		t.Fatalf("expired state = %q", snap.State)
	}
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+firstToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("session after code expiry status = %d", rec.Code)
	}

	payload, err = pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, secondCode := decodePairPayload(t, payload)
	secondToken := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+secondCode, nil))
	if secondToken == firstToken {
		t.Fatal("session tokens repeat")
	}
	payload, err = pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, revokedCode := decodePairPayload(t, payload)
	pairing.Revoke()
	rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+revokedCode, nil)
	if msg := assertError(t, rec, http.StatusUnauthorized); msg != "unauthorized" {
		t.Fatalf("revoked code message = %q", msg)
	}
	for _, token := range []string{firstToken, secondToken} {
		if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+token, nil); rec.Code != http.StatusOK {
			t.Fatalf("session after revoke status = %d", rec.Code)
		}
	}

	// A refreshed active code from the old process is invalid in a restarted one.
	payload, err = pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, oldProcessCode := decodePairPayload(t, payload)
	newClock := newPairFakeClock()
	restartedPairing := newTestPairing(t, newClock, 0)
	if _, err := restartedPairing.Refresh(); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Pairing:         restartedPairing,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{firstToken, secondToken} {
		rec := pairRequestWith(restarted, http.MethodGet, "/v1/groups", "", "Bearer "+token, nil)
		if msg := assertError(t, rec, http.StatusUnauthorized); msg != "unauthorized" {
			t.Fatalf("restarted server accepted old session: %q", msg)
		}
	}
	rec = pairRequestWith(restarted, http.MethodPost, "/v1/pair", `{}`, "Bearer "+oldProcessCode, nil)
	assertError(t, rec, http.StatusUnauthorized)
}

func TestNewServerPairingRequirements(t *testing.T) {
	backend := newFakeBackend()
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	if _, err := NewServer(Config{Backend: backend, Pairing: pairing}); err == nil {
		t.Fatal("NewServer accepted pairing without Tailscale client")
	}
	if _, err := NewServer(Config{Backend: backend, Tailscale: newFakeTailscale(), Token: "short", Pairing: pairing}); !errors.Is(err, ErrWeakToken) {
		t.Fatalf("weak static token with pairing err = %v", err)
	}
	if _, err := NewServer(Config{Backend: backend, Tailscale: newFakeTailscale(), Pairing: pairing}); err != nil {
		t.Fatalf("pairing server without static token: %v", err)
	}
}

func TestPairRouteTailscaleChecksAndErrorSanitization(t *testing.T) {
	backend := newFakeBackend()
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, code := decodePairPayload(t, payload)
	ts := newFakeTailscale()
	server, err := NewServer(Config{
		Backend:          backend,
		Tailscale:        ts,
		Pairing:          pairing,
		UpstreamTimeout:  2 * time.Second,
		TailscaleTimeout: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	ts.setError(errors.New("secret-node-name token=secret"))
	rec := pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil)
	if got := assertError(t, rec, http.StatusServiceUnavailable); got != "tailscale unavailable" {
		t.Fatalf("tailscale failure message = %q", got)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), code) {
		t.Fatalf("tailscale failure leaked details: %s", rec.Body.String())
	}
	if !pairing.CheckPairCode(code) {
		t.Fatal("tailscale failure consumed valid code")
	}
	ts.setError(nil)
	ts.setDelay(100 * time.Millisecond)
	rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil)
	if got := assertError(t, rec, http.StatusServiceUnavailable); got != "tailscale unavailable" {
		t.Fatalf("tailscale timeout message = %q", got)
	}
	ts.setDelay(0)
	if !pairing.CheckPairCode(code) {
		t.Fatal("tailscale timeout consumed valid code")
	}

	// Non-tailnet and non-node sources are rejected before auth or consumption.
	for _, remote := range []string{"192.168.1.5:1000", "100.64.0.99:1000", "127.0.0.1:1000"} {
		rec := pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, func(r *http.Request) {
			r.RemoteAddr = remote
		})
		assertError(t, rec, http.StatusForbidden)
	}
	ts.setStatus(TailscaleStatus{
		Running: true,
		SelfIPs: ts.status.SelfIPs,
		Peers: []TailscalePeer{{
			IPs:    ts.status.Peers[0].IPs,
			Online: false,
		}},
	})
	rec = pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil)
	assertError(t, rec, http.StatusForbidden)
	ts.setStatus(TailscaleStatus{
		Running: true,
		SelfIPs: ts.status.SelfIPs,
		Peers:   []TailscalePeer{{IPs: ts.status.Peers[0].IPs, Online: true}},
	})
	rec = pairRequestWith(server, http.MethodPost, "http://100.64.0.10/v1/pair", `{}`, "Bearer "+code, nil)
	assertError(t, rec, http.StatusBadRequest)
	if !pairing.CheckPairCode(code) {
		t.Fatal("rejected request consumed valid code")
	}

	// Successful pair followed by an upstream error stays generic.
	token := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil))
	backend.listErr = errors.New("secret-upstream token=secret")
	rec = pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+token, nil)
	if got := assertError(t, rec, http.StatusBadGateway); got != "upstream error" {
		t.Fatalf("upstream error message = %q", got)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("upstream error leaked details: %s", rec.Body.String())
	}
}

func TestPairRouteRequiresJSONObjectAndContentType(t *testing.T) {
	backend := newFakeBackend()
	server, pairing, _, code := newPairTestServer(t, backend, "")
	auth := "Bearer " + code

	rejected := []struct {
		name   string
		body   string
		mutate func(*http.Request)
		want   int
	}{
		{
			name: "null body",
			body: `null`,
			want: http.StatusBadRequest,
		},
		{
			name: "array body",
			body: `[]`,
			want: http.StatusBadRequest,
		},
		{
			name: "string body",
			body: `"{}"`,
			want: http.StatusBadRequest,
		},
		{
			name: "object with field",
			body: `{"x":1}`,
			want: http.StatusBadRequest,
		},
		{
			name: "missing content type",
			body: `{}`,
			mutate: func(r *http.Request) {
				r.Header.Del("Content-Type")
			},
			want: http.StatusUnsupportedMediaType,
		},
		{
			name: "empty content type",
			body: `{}`,
			mutate: func(r *http.Request) {
				r.Header.Set("Content-Type", "")
			},
			want: http.StatusUnsupportedMediaType,
		},
		{
			name: "text content type",
			body: `{}`,
			mutate: func(r *http.Request) {
				r.Header.Set("Content-Type", "text/plain")
			},
			want: http.StatusUnsupportedMediaType,
		},
		{
			name: "invalid content type parameter",
			body: `{}`,
			mutate: func(r *http.Request) {
				r.Header.Set("Content-Type", "application/json; charset=")
			},
			want: http.StatusUnsupportedMediaType,
		},
		{
			name: "duplicate content type",
			body: `{}`,
			mutate: func(r *http.Request) {
				r.Header.Add("Content-Type", "application/json")
			},
			want: http.StatusUnsupportedMediaType,
		},
	}
	for _, tc := range rejected {
		rec := pairRequestWith(server, http.MethodPost, "/v1/pair", tc.body, auth, tc.mutate)
		msg := assertError(t, rec, tc.want)
		if strings.Contains(rec.Body.String(), code) || strings.Contains(msg, code) {
			t.Fatalf("%s leaked code", tc.name)
		}
		if !pairing.CheckPairCode(code) {
			t.Fatalf("%s consumed the pair code", tc.name)
		}
		if snap := pairing.Snapshot(); snap.State != PairStateActive {
			t.Fatalf("%s changed state to %q", tc.name, snap.State)
		}
	}

	// Standard JSON charset parameters and insignificant whitespace still pass.
	rec := pairRequestWith(server, http.MethodPost, "/v1/pair", " \n{ } \t", auth, func(r *http.Request) {
		r.Header.Set("Content-Type", " Application/JSON ; charset=UTF-8 ")
	})
	token := decodePairToken(t, rec)
	if pairing.CheckPairCode(code) {
		t.Fatal("successful pair did not consume the code")
	}
	if token == code {
		t.Fatal("session token reused pair code")
	}
	gets, creates, pages, sends := backend.counts()
	if gets != 0 || creates != 0 || pages != 0 || sends != 0 {
		t.Fatalf("pair route reached backend: gets=%d creates=%d pages=%d sends=%d", gets, creates, pages, sends)
	}
}

func TestPairDeviceRevocation(t *testing.T) {
	server, p, clock, code := newPairTestServer(t, newFakeBackend(), "")
	issue := func(code string) string {
		return decodePairToken(t, pairRequestWith(server, "POST", "/v1/pair", "{}", "Bearer "+code, nil))
	}
	first := issue(code)
	device := p.Snapshot().Devices[0]
	if device.Peer != "100.64.0.10" || device.ID == "" || device.ID == first {
		t.Fatal("missing independent device identity")
	}
	clock.Advance(time.Minute)
	payload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, code = decodePairPayload(t, payload)
	second := issue(code)
	if !p.Unpair(device.ID) || p.Unpair(device.ID) || p.ValidSession(first) || !p.ValidSession(second) {
		t.Fatal("desktop revocation was not selective")
	}
	assertError(t, pairRequestWith(server, "POST", "/v1/unpair", "{}", "Bearer "+first, nil), 401)
	assertError(t, pairRequestWith(server, "POST", "/v1/unpair", `{"id":"other"}`, "Bearer "+second, nil), 400)
	if rec := pairRequestWith(server, "POST", "/v1/unpair", "{}", "Bearer "+second, nil); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	assertError(t, pairRequestWith(server, "GET", "/v1/groups", "", "Bearer "+second, nil), 401)
	if snap := p.Snapshot(); snap.PairedDevices != 0 || len(snap.Devices) != 0 || snap.State == PairStatePaired {
		t.Fatal("device still paired")
	}
}

func TestPairRouteRotatesPreviousTokenAndAcceptsLegacyBody(t *testing.T) {
	backend := newFakeBackend()
	server, pairing, _, code := newPairTestServer(t, backend, "")
	// An unknown but syntactically valid proof behaves like a new pairing.
	first := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair",
		`{"previous_token":"`+strings.Repeat("a", 64)+`"}`, "Bearer "+code, nil))
	if pairing.Snapshot().PairedDevices != 1 {
		t.Fatal("first pair did not issue a device")
	}
	deviceID := pairing.Snapshot().Devices[0].ID
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, nextCode := decodePairPayload(t, payload)
	rotated := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair",
		`{"previous_token":"`+first+`"}`, "Bearer "+nextCode, nil))
	if !pairing.ValidSession(first) || !pairing.ValidSession(rotated) || pairing.ValidSession(first) {
		t.Fatal("pair route did not keep old until pending promotion")
	}
	if devices := pairing.Snapshot().Devices; len(devices) != 1 || devices[0].ID != deviceID {
		t.Fatalf("devices after rotation = %+v", devices)
	}

	payload, err = pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, malformedCode := decodePairPayload(t, payload)
	rec := pairRequestWith(server, http.MethodPost, "/v1/pair", `{"previous_token":"bad"}`, "Bearer "+malformedCode, nil)
	assertError(t, rec, http.StatusBadRequest)
	if !pairing.CheckPairCode(malformedCode) {
		t.Fatal("malformed proof consumed the pair code")
	}
	legacy := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+malformedCode, nil))
	if !pairing.ValidSession(legacy) || pairing.Snapshot().PairedDevices != 2 {
		t.Fatal("legacy body without proof no longer creates a new device")
	}
}

func newPersistentPairTestServer(t *testing.T, backend Backend, cfg PairingConfig) (*Server, *Pairing, string) {
	t.Helper()
	pairing, err := NewPairing(cfg)
	if err != nil {
		t.Fatalf("NewPairing: %v", err)
	}
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	_, code := decodePairPayload(t, payload)
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Pairing:         pairing,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return server, pairing, code
}

func TestPairRoutePendingRotationLostResponseRestartAndPromotion(t *testing.T) {
	backend := newFakeBackend()
	clock := newPairFakeClock()
	path := filepath.Join(t.TempDir(), "devices.json")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", Now: clock.Now, TTL: PairCodeTTL, MaxSessions: 2}
	server, pairing, code := newPersistentPairTestServer(t, backend, cfg)
	first := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil))
	deviceID := pairing.Snapshot().Devices[0].ID

	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, nextCode := decodePairPayload(t, payload)
	// The server issues pending1 but the client loses the response and keeps first.
	pending1 := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair",
		`{"previous_token":"`+first+`"}`, "Bearer "+nextCode, nil))
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+first, nil); rec.Code != http.StatusOK {
		t.Fatalf("lost response invalidated old token: status=%d", rec.Code)
	}

	// Retry with the old proof replaces pending1 without adding a device slot.
	payload, err = pairing.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, retryCode := decodePairPayload(t, payload)
	pending2 := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair",
		`{"previous_token":"`+first+`"}`, "Bearer "+retryCode, nil))
	if pending1 == pending2 {
		t.Fatal("retry reused the superseded pending token")
	}
	if devices := pairing.Snapshot().Devices; len(devices) != 1 || devices[0].ID != deviceID {
		t.Fatalf("devices after retry = %+v", devices)
	}
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+pending1, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("superseded pending token status=%d, want 401", rec.Code)
	}

	// A desktop restart keeps the active and pending token. First authenticated
	// request with the saved pending token commits the rotation atomically.
	restored, err := RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("RestorePairing: %v", err)
	}
	restarted, err := NewServer(Config{
		Backend:         newFakeBackend(),
		Tailscale:       newFakeTailscale(),
		Pairing:         restored,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := pairRequestWith(restarted, http.MethodGet, "/v1/groups", "", "Bearer "+first, nil); rec.Code != http.StatusOK {
		t.Fatalf("old token rejected after restart before promotion: status=%d", rec.Code)
	}
	if rec := pairRequestWith(restarted, http.MethodGet, "/v1/groups", "", "Bearer "+pending2, nil); rec.Code != http.StatusOK {
		t.Fatalf("pending token rejected after restart: status=%d", rec.Code)
	}
	if rec := pairRequestWith(restarted, http.MethodGet, "/v1/groups", "", "Bearer "+first, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token accepted after promotion: status=%d", rec.Code)
	}
	if devices := restored.Snapshot().Devices; len(devices) != 1 || devices[0].ID != deviceID {
		t.Fatalf("devices after promotion = %+v", devices)
	}
	again, err := RestorePairing(cfg)
	if err != nil || again == nil {
		t.Fatalf("RestorePairing after promotion: %v", err)
	}
	if rec := pairRequestWith(restarted, http.MethodGet, "/v1/groups", "", "Bearer "+first, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token accepted after restart: status=%d", rec.Code)
	}
	restarted.pairing = again
	if rec := pairRequestWith(restarted, http.MethodGet, "/v1/groups", "", "Bearer "+pending2, nil); rec.Code != http.StatusOK {
		t.Fatalf("committed token rejected after restart: status=%d", rec.Code)
	}
}

func TestPairRoutePendingPromotionStoreFailureReturns500(t *testing.T) {
	clock := newPairFakeClock()
	path := filepath.Join(t.TempDir(), "devices.json")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", Now: clock.Now, TTL: PairCodeTTL, MaxSessions: 2}
	server, pairing, code := newPersistentPairTestServer(t, newFakeBackend(), cfg)
	first := decodePairToken(t, pairRequestWith(server, http.MethodPost, "/v1/pair", `{}`, "Bearer "+code, nil))
	pending, err := pairing.IssueSessionWithPrevious("100.64.0.10", first)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+pending, nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("promotion store failure status=%d, want 500", rec.Code)
	}
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+first, nil); rec.Code != http.StatusOK {
		t.Fatalf("old token rejected after promotion failure: status=%d", rec.Code)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+pending, nil); rec.Code != http.StatusOK {
		t.Fatalf("pending token rejected after recovery: status=%d", rec.Code)
	}
	if rec := pairRequestWith(server, http.MethodGet, "/v1/groups", "", "Bearer "+first, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token accepted after recovered promotion: status=%d", rec.Code)
	}
}
