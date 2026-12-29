package chatbridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/relay"
)

func decodeRoutesPayload(t *testing.T, payload string) struct {
	Type        string `json:"type"`
	Version     int    `json:"v"`
	Code        string `json:"code"`
	Fingerprint string `json:"fingerprint"`
	Routes      struct {
		Tailscale string   `json:"t"`
		Relay     string   `json:"r"`
		LAN       []string `json:"l"`
	} `json:"routes"`
} {
	t.Helper()
	var parsed struct {
		Type        string `json:"type"`
		Version     int    `json:"v"`
		Code        string `json:"code"`
		Fingerprint string `json:"fingerprint"`
		Routes      struct {
			Tailscale string   `json:"t"`
			Relay     string   `json:"r"`
			LAN       []string `json:"l"`
		} `json:"routes"`
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		t.Fatalf("decode v3 payload: %v; payload=%s", err, payload)
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		t.Fatal("payload has trailing JSON")
	}
	return parsed
}

func TestPairingRoutesPayloadKeepsCodeAndValidates(t *testing.T) {
	clock := newPairFakeClock()
	p, err := NewPairing(PairingConfig{Endpoint: "100.64.0.1:8787", Now: clock.Now, TTL: PairCodeTTL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Refresh(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.Snapshot().Payload, `"routes"`) {
		t.Fatal("tailscale-only pairing unexpectedly used multi-route payload")
	}
	fp := strings.Repeat("a", 64)
	routes := PairRoutes{
		Tailscale:   "100.64.0.1:8787",
		Relay:       "https://relay.example.com/r/desktop-1234",
		LAN:         []string{"192.168.1.50:19443", "192.168.1.20:19443", "192.168.1.20:19443"},
		Fingerprint: fp,
	}
	invalid := []PairRoutes{
		{Tailscale: "100.64.0.1:8787", LAN: []string{"192.168.1.20:19443"}},
		{Tailscale: "100.64.0.1:8787", Relay: "https://relay.example.com/r/desktop-1234"},
		{Tailscale: "100.64.0.1:8787", Fingerprint: fp},
		{Relay: "https://relay.example.com/r/desktop-1234", LAN: []string{"100.64.0.9:19443"}, Fingerprint: fp},
		{LAN: []string{"192.168.1.20:19443"}},
		{Relay: "https://relay.example.com/r/desktop-1234", Fingerprint: "bad"},
	}
	for i, tc := range invalid {
		if err := p.SetRoutes(tc); err == nil {
			t.Fatalf("invalid routes %d accepted: %+v", i, tc)
		}
	}
	tooLong := PairRoutes{
		Relay:       "https://" + strings.Repeat("a", 430) + ".example.com/r/desktop-1234",
		Fingerprint: fp,
	}
	if err := p.SetRoutes(tooLong); err == nil {
		t.Fatal("oversized route payload accepted")
	}
	if err := p.SetRoutes(routes); err != nil {
		t.Fatalf("SetRoutes: %v", err)
	}
	before := p.Snapshot()
	if before.Code == "" || before.Payload == "" {
		t.Fatal("routes update did not preserve active code")
	}
	qr := decodeRoutesPayload(t, before.Payload)
	if qr.Type != PairProtocolType || qr.Version != PairProtocolVersionRoutes || qr.Code != before.Code || qr.Fingerprint != fp {
		t.Fatalf("unexpected v3 payload header: %+v", qr)
	}
	if qr.Routes.Tailscale != "100.64.0.1:8787" || qr.Routes.Relay != routes.Relay || len(qr.Routes.LAN) != 2 || qr.Routes.LAN[0] != "192.168.1.20:19443" || qr.Routes.LAN[1] != "192.168.1.50:19443" {
		t.Fatalf("unexpected v3 routes: %+v", qr.Routes)
	}
	if !p.CheckPairCode(before.Code) {
		t.Fatal("route update consumed the active code")
	}

	// Updating the route set keeps the active code while rebuilding the payload.
	if err := p.SetRoutes(PairRoutes{
		Tailscale:   routes.Tailscale,
		Relay:       routes.Relay,
		LAN:         []string{"192.168.1.50:19443"},
		Fingerprint: fp,
	}); err != nil {
		t.Fatal(err)
	}
	after := p.Snapshot()
	if after.Code != before.Code || after.Payload == before.Payload || !p.CheckPairCode(before.Code) {
		t.Fatal("updating routes replaced the active code or failed to refresh payload")
	}

	// Probe-like invalid requests must leave the one-time code usable.
	server, err := NewServer(Config{
		Backend:          newFakeBackend(),
		Pairing:          p,
		AllowLAN:         true,
		LANAuth:          mustLANAuth(t),
		AllowNoTailscale: true,
		UpstreamTimeout:  2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer standalone: %v", err)
	}
	probe := func(method, target, body, authorization string, mutate func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = "192.168.30.5:4321"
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
	relayPeer := func(r *http.Request) {
		*r = *r.WithContext(relay.WithTrustedPeer(r.Context(), "203.0.113.5"))
	}
	if rec := probe(http.MethodGet, "/v1/direct", "", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("LAN probe status = %d, want 401", rec.Code)
	}
	if rec := probe(http.MethodGet, "/v1/direct", "", "", relayPeer); rec.Code != http.StatusUnauthorized {
		t.Fatalf("relay probe status = %d, want 401", rec.Code)
	}
	if rec := probe(http.MethodGet, "/v1/direct", "", "Bearer "+after.Code, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("LAN probe with pairing code status = %d, want 401", rec.Code)
	}
	if rec := probe(http.MethodPost, "/v1/pair", `{"previous_token":"bad"}`, "Bearer "+after.Code, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed proof status = %d, want 400", rec.Code)
	}
	if !p.CheckPairCode(after.Code) {
		t.Fatal("read-only probes or invalid proof consumed the pairing code")
	}
	lanToken := decodePairToken(t, probe(http.MethodPost, "/v1/pair", `{}`, "Bearer "+after.Code, nil))
	if p.CheckPairCode(after.Code) {
		t.Fatal("pairing code survived successful LAN pairing")
	}
	// The consumed code stays unusable through another route.
	if rec := probe(http.MethodPost, "/v1/pair", `{}`, "Bearer "+after.Code, relayPeer); rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed LAN code over relay status = %d, want 401", rec.Code)
	}
	deviceID := p.Snapshot().Devices[0].ID
	refresh, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	nextCode := decodeRoutesPayload(t, refresh).Code
	relayReq := probe(http.MethodPost, "/v1/pair", `{"previous_token":"`+lanToken+`"}`, "Bearer "+nextCode, relayPeer)
	relayToken := decodePairToken(t, relayReq)
	if rec := probe(http.MethodPost, "/v1/pair", `{}`, "Bearer "+nextCode, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("single-use code allowed second route consumption: status=%d", rec.Code)
	}
	if !p.ValidSession(relayToken) {
		t.Fatal("rotated relay token is not valid")
	}
	if p.ValidSession(lanToken) {
		t.Fatal("old LAN token stayed valid after rotation promotion")
	}
	devices := p.Snapshot().Devices
	if len(devices) != 1 || devices[0].ID != deviceID {
		t.Fatalf("rotating across routes duplicated device: %+v", devices)
	}
}

func mustLANAuth(t *testing.T) *LANAuth {
	t.Helper()
	auth, err := NewLANAuth("lan-pair-password")
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func TestPairingStandaloneRoutesPersistAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	clock := newPairFakeClock()
	cfg := PairingConfig{SessionFile: path, Standalone: true, Now: clock.Now, TTL: PairCodeTTL}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("c", 64)
	if err := p.SetRoutes(PairRoutes{
		Relay:       "https://relay.example.com/r/desktop-1234",
		LAN:         []string{"192.168.1.20:19443"},
		Fingerprint: fp,
	}); err != nil {
		t.Fatal(err)
	}
	payload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	qr := decodeRoutesPayload(t, payload)
	if qr.Version != PairProtocolVersionRoutes || len(qr.Routes.LAN) != 1 {
		t.Fatalf("standalone routes payload: %+v", qr)
	}
	token, ok, err := p.ConsumePairCode(qr.Code)
	if !ok || err != nil {
		t.Fatalf("consume standalone code: ok=%v err=%v", ok, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored sessionFile
	if err := json.Unmarshal(raw, &stored); err != nil || stored.Version != 2 || stored.Endpoint != "" {
		t.Fatalf("standalone session file version=%d endpoint=%q err=%v", stored.Version, stored.Endpoint, err)
	}
	restored, err := RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("restore standalone: p=%v err=%v", restored, err)
	}
	if !restored.ValidSession(token) || restored.Snapshot().Endpoint != "" || restored.Snapshot().PairedDevices != 1 {
		t.Fatal("standalone authorization did not survive restart")
	}
	// A restored desktop can issue new codes and rotate the same device once
	// another route is added.
	if err := restored.SetRoutes(PairRoutes{
		Tailscale:   "100.64.0.1:8787",
		Relay:       "https://relay.example.com/r/desktop-1234",
		LAN:         []string{"192.168.1.20:19443"},
		Fingerprint: fp,
	}); err != nil {
		t.Fatal(err)
	}
	nextPayload, err := restored.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	nextQR := decodeRoutesPayload(t, nextPayload)
	rotated, ok, err := restored.ConsumePairCodeWithPrevious(nextQR.Code, "phone", token)
	if !ok || err != nil || !restored.ValidSession(rotated) || restored.Snapshot().PairedDevices != 1 {
		t.Fatalf("rotate across restart: ok=%v err=%v devices=%d", ok, err, restored.Snapshot().PairedDevices)
	}
}
