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

func TestLANAuthRoundTripAndVerify(t *testing.T) {
	if _, err := NewLANAuth("short"); err == nil {
		t.Fatal("short password accepted")
	}
	auth, err := NewLANAuth("correct-horse-battery")
	if err != nil {
		t.Fatalf("NewLANAuth: %v", err)
	}
	encoded := auth.Encode()
	if strings.Contains(encoded, "correct-horse-battery") {
		t.Fatal("verifier contains password")
	}
	parsed, err := ParseLANAuth(encoded)
	if err != nil {
		t.Fatalf("ParseLANAuth: %v", err)
	}
	if !parsed.Verify("correct-horse-battery") {
		t.Fatal("correct password rejected")
	}
	if parsed.Verify("correct-horse-battery ") {
		t.Fatal("wrong password accepted")
	}
}

func TestLANPairIssuesSessionAndIsRateLimited(t *testing.T) {
	backend := newFakeBackend()
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	auth, err := NewLANAuth("lan-password")
	if err != nil {
		t.Fatalf("NewLANAuth: %v", err)
	}
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Pairing:         pairing,
		AllowLAN:        true,
		LANAuth:         auth,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	post := func(password, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/lan/pair",
			strings.NewReader(`{"password":"`+password+`"}`))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}
	lanRemote := "192.168.1.20:51000"
	rec := post("wrong-password", lanRemote)
	assertError(t, rec, http.StatusUnauthorized)
	tokenRec := post("lan-password", lanRemote)
	if tokenRec.Code != http.StatusOK {
		t.Fatalf("LAN pair status = %d body=%s", tokenRec.Code, tokenRec.Body.String())
	}
	if tokenRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", tokenRec.Header().Get("Cache-Control"))
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(tokenRec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	if err := ValidateSessionToken(body.Token); err != nil {
		t.Fatalf("invalid token: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/groups", nil)
	req.RemoteAddr = lanRemote
	req.Header.Set("Authorization", "Bearer "+body.Token)
	groups := httptest.NewRecorder()
	server.ServeHTTP(groups, req)
	if groups.Code != http.StatusOK {
		t.Fatalf("authorized LAN request status = %d body=%s", groups.Code, groups.Body.String())
	}
	for i := 0; i < 5; i++ {
		assertError(t, post("wrong-password", "192.168.1.21:51000"), http.StatusUnauthorized)
	}
	assertError(t, post("lan-password", "192.168.1.21:51000"), http.StatusTooManyRequests)
	assertError(t, post("lan-password", "8.8.8.8:51000"), http.StatusForbidden)
}

func TestRelayTrustedPeerBypassesTailscalePeerCheck(t *testing.T) {
	ts := newFakeTailscale()
	ts.setError(errorsForTest("tailscale unavailable"))
	server := newTestServerWithTailscale(t, newFakeBackend(), ts, time.Second)
	req := httptest.NewRequest(http.MethodGet, "/v1/groups", nil)
	req.RemoteAddr = "203.0.113.5:443"
	req.Header.Set("Authorization", "Bearer "+testToken)
	req = req.WithContext(relay.WithTrustedPeer(req.Context(), "203.0.113.5"))
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("relayed request status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ts.callCount() != 0 {
		t.Fatalf("tailscale status calls = %d, want 0", ts.callCount())
	}
}

func errorsForTest(message string) error { return &testError{message} }

type testError struct{ message string }

func (e *testError) Error() string { return e.message }

func TestLANPairRotatesPreviousTokenAndRejectsMalformedProof(t *testing.T) {
	backend := newFakeBackend()
	clock := newPairFakeClock()
	pairing := newTestPairing(t, clock, 0)
	auth, err := NewLANAuth("lan-password")
	if err != nil {
		t.Fatalf("NewLANAuth: %v", err)
	}
	server, err := NewServer(Config{
		Backend:         backend,
		Tailscale:       newFakeTailscale(),
		Pairing:         pairing,
		AllowLAN:        true,
		LANAuth:         auth,
		UpstreamTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	post := func(body, remote string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/lan/pair", strings.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, req)
		return rec
	}
	parseToken := func(rec *httptest.ResponseRecorder) string {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("LAN pair status=%d body=%s", rec.Code, rec.Body.String())
		}
		var body struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Token
	}
	first := parseToken(post(`{"password":"lan-password"}`, "192.168.1.20:51000"))
	deviceID := pairing.Snapshot().Devices[0].ID
	rotated := parseToken(post(`{"password":"lan-password","previous_token":"`+first+`"}`, "192.168.1.20:51000"))
	if !pairing.ValidSession(first) || !pairing.ValidSession(rotated) || pairing.ValidSession(first) {
		t.Fatal("LAN pair did not keep old until pending promotion")
	}
	if devices := pairing.Snapshot().Devices; len(devices) != 1 || devices[0].ID != deviceID {
		t.Fatalf("devices after LAN rotation = %+v", devices)
	}
	rec := post(`{"password":"lan-password","previous_token":"bad"}`, "192.168.1.20:51000")
	assertError(t, rec, http.StatusBadRequest)
	if !pairing.ValidSession(rotated) {
		t.Fatal("malformed proof revoked current session")
	}
}
