package chatbridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/relay"
)

func directTestServer(t *testing.T, direct *DirectDirectory, pairing *Pairing) *Server {
	t.Helper()
	cfg := Config{
		Backend:         newFakeBackend(),
		Tailscale:       newFakeTailscale(),
		Pairing:         pairing,
		UpstreamTimeout: 2 * time.Second,
		AllowLAN:        true,
		Direct:          direct,
	}
	if pairing == nil {
		cfg.Token = testToken
	} else {
		auth, err := NewLANAuth("correct-horse-lan")
		if err != nil {
			t.Fatalf("NewLANAuth: %v", err)
		}
		cfg.LANAuth = auth
	}
	server, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return server
}

func directRequest(server *Server, method, target, authorization, remote string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = remote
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

func TestDirectRouteDisabledWhenDirectoryNil(t *testing.T) {
	server := directTestServer(t, nil, nil)
	rec := directRequest(server, http.MethodGet, "/v1/direct", "Bearer "+testToken, tailRemote, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if msg := assertError(t, rec, http.StatusNotFound); msg != "not found" {
		t.Fatalf("message = %q", msg)
	}
	rec = directRequest(server, http.MethodGet, "/v1/direct", "", tailRemote, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized old route status = %d", rec.Code)
	}
}

func TestDirectRouteAuthMethodQueryAndPayload(t *testing.T) {
	dir := NewDirectDirectory()
	fp := strings.Repeat("ab", 32)
	dir.Set(DirectInfo{ID: "relay123", Direct: true, TLSPort: 8788, TLSFingerprint: fp})
	server := directTestServer(t, dir, nil)

	rec := directRequest(server, http.MethodGet, "/v1/direct", "", tailRemote, nil)
	if msg := assertError(t, rec, http.StatusUnauthorized); msg != "unauthorized" {
		t.Fatalf("unauthorized message = %q", msg)
	}
	if rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
	}
	rec = directRequest(server, http.MethodPost, "/v1/direct", "Bearer "+testToken, tailRemote, nil)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET" {
		t.Fatalf("method status = %d allow=%q", rec.Code, rec.Header().Get("Allow"))
	}
	rec = directRequest(server, http.MethodGet, "/v1/direct?x=1", "Bearer "+testToken, tailRemote, nil)
	if msg := assertError(t, rec, http.StatusBadRequest); msg != "unexpected query" {
		t.Fatalf("query message = %q", msg)
	}

	rec = directRequest(server, http.MethodGet, "/v1/direct", "Bearer "+testToken, tailRemote, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if strings.Contains(rec.Body.String(), testToken) || strings.Contains(rec.Body.String(), "secret") {
		t.Fatal("direct response leaked a secret")
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(raw) != 5 {
		t.Fatalf("field count = %d (%v), want 5", len(raw), raw)
	}
	if raw["v"] != float64(1) || raw["id"] != "relay123" || raw["direct"] != true ||
		raw["tls_port"] != float64(8788) || raw["tls_fingerprint"] != fp {
		t.Fatalf("direct payload = %v", raw)
	}

	dir.Set(DirectInfo{ID: "relay123", Direct: false, TLSPort: 8788, TLSFingerprint: fp})
	rec = directRequest(server, http.MethodGet, "/v1/direct", "Bearer "+testToken, tailRemote, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("off status = %d; body=%s", rec.Code, rec.Body.String())
	}
	raw = map[string]any{}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode off: %v", err)
	}
	if len(raw) != 3 || raw["v"] != float64(1) || raw["id"] != "relay123" || raw["direct"] != false {
		t.Fatalf("direct off payload = %v", raw)
	}
}

func TestDirectRouteAcrossAuthenticatedTransports(t *testing.T) {
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	_, code := decodePairPayload(t, payload)
	token, ok, err := pairing.ConsumePairCode(code)
	if err != nil || !ok {
		t.Fatalf("ConsumePairCode ok=%v err=%v", ok, err)
	}
	dir := NewDirectDirectory()
	dir.Set(DirectInfo{ID: "relay-abc", Direct: true, TLSPort: 9000, TLSFingerprint: strings.Repeat("cd", 32)})
	server := directTestServer(t, dir, pairing)

	transports := []struct {
		name   string
		remote string
		mutate func(*http.Request)
	}{
		{"tailscale", tailRemote, nil},
		{"lan", "192.168.1.50:54321", nil},
		{"relay", "203.0.113.9:4321", func(r *http.Request) {
			*r = *r.WithContext(relay.WithTrustedPeer(r.Context(), "100.64.0.10:5555"))
		}},
	}
	for _, tc := range transports {
		t.Run(tc.name, func(t *testing.T) {
			rec := directRequest(server, http.MethodGet, "/v1/direct", "Bearer "+token, tc.remote, tc.mutate)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
			}
			var info DirectInfo
			if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if info.V != 1 || info.ID != "relay-abc" || !info.Direct || info.TLSPort != 9000 {
				t.Fatalf("info = %+v", info)
			}
		})
	}
	// Missing auth on a LAN request is still rejected.
	rec := directRequest(server, http.MethodGet, "/v1/direct", "", "192.168.1.50:54321", nil)
	if msg := assertError(t, rec, http.StatusUnauthorized); msg != "unauthorized" {
		t.Fatalf("lan unauthorized message = %q", msg)
	}
	// LAN transport check still runs before auth.
	rec = directRequest(server, http.MethodGet, "/v1/direct", "", "203.0.113.9:4321", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("public peer status without relay trust = %d", rec.Code)
	}
}

func TestDirectDirectoryNormalizesInfo(t *testing.T) {
	dir := NewDirectDirectory()
	if got := dir.Get(); got.V != 1 || got.ID != "" || got.Direct {
		t.Fatalf("initial = %+v", got)
	}
	dir.Set(DirectInfo{ID: "id1", Direct: false, TLSPort: 8788, TLSFingerprint: "ff"})
	got := dir.Get()
	if got.V != 1 || got.ID != "id1" || got.Direct || got.TLSPort != 0 || got.TLSFingerprint != "" {
		t.Fatalf("normalized = %+v", got)
	}
	dir.Set(DirectInfo{ID: "id2", Direct: true, TLSPort: 9443, TLSFingerprint: "aa"})
	got = dir.Get()
	if got.V != 1 || got.ID != "id2" || !got.Direct || got.TLSPort != 9443 || got.TLSFingerprint != "aa" {
		t.Fatalf("active = %+v", got)
	}
	var nilDir *DirectDirectory
	nilDir.Set(DirectInfo{ID: "x"})
	if got := nilDir.Get(); got.V != 1 || got.ID != "" {
		t.Fatalf("nil dir get = %+v", got)
	}
}

func TestPairingSnapshotCarriesCodeOnlyWhileActive(t *testing.T) {
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	if snap := pairing.Snapshot(); snap.State != PairStateEmpty || snap.Code != "" || snap.Payload != "" {
		t.Fatalf("initial snapshot = %+v", snap)
	}
	payload, err := pairing.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	_, code := decodePairPayload(t, payload)
	snap := pairing.Snapshot()
	if snap.State != PairStateActive || snap.Code != code || snap.Payload == "" {
		t.Fatalf("active snapshot state=%s codeMatch=%v", snap.State, snap.Code == code)
	}
	clock.Advance(PairCodeTTL + time.Second)
	snap = pairing.Snapshot()
	if snap.State != PairStateExpired || snap.Code != "" || snap.Payload != "" {
		t.Fatalf("expired snapshot state=%s codeLen=%d", snap.State, len(snap.Code))
	}

	if _, err := pairing.Refresh(); err != nil {
		t.Fatalf("Refresh 2: %v", err)
	}
	pairing.Revoke()
	if snap := pairing.Snapshot(); snap.State != PairStateRevoked || snap.Code != "" || snap.Payload != "" {
		t.Fatalf("revoked snapshot state=%s codeLen=%d", snap.State, len(snap.Code))
	}

	payload, err = pairing.Refresh()
	if err != nil {
		t.Fatalf("Refresh 3: %v", err)
	}
	_, code = decodePairPayload(t, payload)
	token, ok, err := pairing.ConsumePairCode(code)
	if err != nil || !ok || token == "" {
		t.Fatalf("ConsumePairCode ok=%v err=%v", ok, err)
	}
	if snap := pairing.Snapshot(); snap.State != PairStatePaired || snap.Code != "" || snap.Payload != "" {
		t.Fatalf("paired snapshot state=%s codeLen=%d", snap.State, len(snap.Code))
	}
}
