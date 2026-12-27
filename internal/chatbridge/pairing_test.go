package chatbridge

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type pairFakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newPairFakeClock() *pairFakeClock {
	return &pairFakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *pairFakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *pairFakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestPairing(t *testing.T, clock *pairFakeClock, maxSessions int) *Pairing {
	t.Helper()
	p, err := NewPairing(PairingConfig{
		Endpoint:    "100.64.0.1:8787",
		Now:         clock.Now,
		TTL:         PairCodeTTL,
		MaxSessions: maxSessions,
	})
	if err != nil {
		t.Fatalf("NewPairing: %v", err)
	}
	return p
}

func decodePairPayload(t *testing.T, payload string) (endpoint, code string) {
	t.Helper()
	if len(payload) == 0 || len(payload) > MaxPairPayloadBytes {
		t.Fatalf("payload length = %d, want 1..%d", len(payload), MaxPairPayloadBytes)
	}
	var parsed struct {
		Type     string `json:"type"`
		Version  int    `json:"v"`
		Endpoint string `json:"endpoint"`
		Code     string `json:"code"`
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		t.Fatalf("payload is not valid JSON: %v", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		t.Fatal("payload has trailing JSON")
	}
	if parsed.Type != PairProtocolType || parsed.Version != PairProtocolVersion {
		t.Fatalf("payload type/version = %q/%d", parsed.Type, parsed.Version)
	}
	if err := ValidatePairCode(parsed.Code); err != nil {
		t.Fatalf("payload code rejected: %v", err)
	}
	if len(parsed.Code) != PairCodeLength {
		t.Fatalf("payload code length = %d", len(parsed.Code))
	}
	if raw, err := base64.RawURLEncoding.DecodeString(parsed.Code); err != nil || len(raw) != PairCodeBytes {
		t.Fatalf("payload code is not 32 raw bytes")
	}
	if strings.Contains(parsed.Code, "=") {
		t.Fatal("payload code contains padding")
	}
	return parsed.Endpoint, parsed.Code
}

func TestPairingCodeAndPayloadContract(t *testing.T) {
	for _, endpoint := range []string{"", "0.0.0.0:8787", "127.0.0.1:8787", "100.64.0.1", "100.64.0.1:0"} {
		if _, err := NewPairing(PairingConfig{Endpoint: endpoint}); err == nil {
			t.Fatalf("NewPairing accepted endpoint %q", endpoint)
		}
	}

	clock := newPairFakeClock()
	p := newTestPairing(t, clock, 0)
	if snap := p.Snapshot(); snap.State != PairStateEmpty || snap.Payload != "" || snap.PairedDevices != 0 {
		t.Fatalf("initial snapshot state = %q", snap.State)
	}
	payload, err := p.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	endpoint, code := decodePairPayload(t, payload)
	if endpoint != "100.64.0.1:8787" {
		t.Fatalf("payload endpoint = %q", endpoint)
	}
	snap := p.Snapshot()
	if snap.State != PairStateActive || snap.Endpoint != endpoint || snap.Payload != payload {
		t.Fatalf("active snapshot state = %q", snap.State)
	}
	if snap.Remaining != PairCodeTTL {
		t.Fatalf("remaining = %v, want %v", snap.Remaining, PairCodeTTL)
	}

	accept := []string{
		strings.Repeat("A", PairCodeLength),
		code,
	}
	for _, candidate := range accept {
		if err := ValidatePairCode(candidate); err != nil {
			t.Fatalf("ValidatePairCode accepted code rejected: %v", err)
		}
	}
	reject := []string{
		"",
		strings.Repeat("A", PairCodeLength-1),
		strings.Repeat("A", PairCodeLength+1),
		code + "=",
		code[:PairCodeLength-1] + "!",
		strings.Repeat("A", PairCodeLength-1) + "B",
		" " + code,
	}
	for _, candidate := range reject {
		if err := ValidatePairCode(candidate); err != ErrInvalidPairCode {
			t.Fatalf("ValidatePairCode unexpectedly accepted malformed candidate: %v", err)
		}
	}

	if err := ValidateSessionToken(strings.Repeat("a", SessionTokenLength)); err != nil {
		t.Fatalf("valid lowercase hex session token rejected: %v", err)
	}
	for _, bad := range []string{
		"",
		strings.Repeat("a", SessionTokenLength-1),
		strings.Repeat("a", SessionTokenLength+1),
		strings.Repeat("A", SessionTokenLength),
		strings.Repeat("g", SessionTokenLength),
		strings.Repeat("a", SessionTokenLength-1) + "-",
	} {
		if err := ValidateSessionToken(bad); err != ErrInvalidSessionToken {
			t.Fatalf("ValidateSessionToken unexpectedly accepted malformed candidate: %v", err)
		}
	}
}

func TestPairingRefreshExpiryAndRevoke(t *testing.T) {
	clock := newPairFakeClock()
	p := newTestPairing(t, clock, 0)
	firstPayload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, firstCode := decodePairPayload(t, firstPayload)

	secondPayload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, secondCode := decodePairPayload(t, secondPayload)
	if firstCode == secondCode {
		t.Fatal("refresh reused the old code")
	}
	if p.CheckPairCode(firstCode) {
		t.Fatal("old code still valid after refresh")
	}
	if _, ok, err := p.ConsumePairCode(firstCode); ok || err != nil {
		t.Fatal("old code consumed after refresh")
	}
	if !p.CheckPairCode(secondCode) {
		t.Fatal("refreshed code is not active")
	}

	clock.Advance(PairCodeTTL - time.Second)
	if snap := p.Snapshot(); snap.State != PairStateActive || snap.Remaining != time.Second {
		t.Fatalf("state before expiry = %q remaining=%v", snap.State, snap.Remaining)
	}
	clock.Advance(time.Second)
	snap := p.Snapshot()
	if snap.State != PairStateExpired || snap.Payload != "" || snap.Remaining != 0 {
		t.Fatalf("state at expiry = %q payload=%d", snap.State, len(snap.Payload))
	}
	if p.CheckPairCode(secondCode) {
		t.Fatal("expired code still valid")
	}
	if _, ok, err := p.ConsumePairCode(secondCode); ok || err != nil {
		t.Fatal("expired code consumed")
	}

	thirdPayload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, thirdCode := decodePairPayload(t, thirdPayload)
	if !p.CheckPairCode(thirdCode) {
		t.Fatal("code after expiry refresh is not active")
	}
	p.Revoke()
	p.Revoke()
	snap = p.Snapshot()
	if snap.State != PairStateRevoked || snap.Payload != "" {
		t.Fatalf("state after revoke = %q payload=%d", snap.State, len(snap.Payload))
	}
	if p.CheckPairCode(thirdCode) {
		t.Fatal("revoked code still valid")
	}
	if _, ok, err := p.ConsumePairCode(thirdCode); ok || err != nil {
		t.Fatal("revoked code consumed")
	}
}

func TestPairingConsumeIsAtomicAndSingleUse(t *testing.T) {
	clock := newPairFakeClock()
	p := newTestPairing(t, clock, 0)
	payload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, code := decodePairPayload(t, payload)

	const workers = 32
	type result struct {
		token string
		ok    bool
		err   error
	}
	results := make(chan result, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			token, ok, err := p.ConsumePairCode(code)
			results <- result{token: token, ok: ok, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var successes []string
	for res := range results {
		if res.err != nil {
			t.Fatalf("ConsumePairCode error: %v", res.err)
		}
		if res.ok {
			successes = append(successes, res.token)
		}
	}
	if len(successes) != 1 {
		t.Fatalf("successful consumes = %d, want 1", len(successes))
	}
	token := successes[0]
	if err := ValidateSessionToken(token); err != nil {
		t.Fatalf("issued session token invalid: %v", err)
	}
	if token == code {
		t.Fatal("session token equals pair code")
	}
	if !p.ValidSession(token) {
		t.Fatal("issued session token not accepted")
	}
	if snap := p.Snapshot(); snap.State != PairStatePaired || snap.Payload != "" || snap.PairedDevices != 1 {
		t.Fatalf("paired snapshot state = %q devices=%d", snap.State, snap.PairedDevices)
	}
	if again, ok, err := p.ConsumePairCode(code); ok || err != nil {
		t.Fatal("used code consumed twice")
	} else if again != "" {
		t.Fatal("used code returned a token")
	}
}

func TestPairingSessionLimitAndRestartInvalidation(t *testing.T) {
	clock := newPairFakeClock()
	p := newTestPairing(t, clock, 2)
	var tokens []string
	for i := 0; i < 3; i++ {
		payload, err := p.Refresh()
		if err != nil {
			t.Fatal(err)
		}
		_, code := decodePairPayload(t, payload)
		token, ok, err := p.ConsumePairCode(code)
		if err != nil || !ok {
			t.Fatalf("consume %d ok=%v err=%v", i, ok, err)
		}
		tokens = append(tokens, token)
	}
	if p.ValidSession(tokens[0]) {
		t.Fatal("oldest session was not evicted at the limit")
	}
	if !p.ValidSession(tokens[1]) || !p.ValidSession(tokens[2]) {
		t.Fatal("newest sessions were not kept")
	}
	if snap := p.Snapshot(); snap.PairedDevices != 2 {
		t.Fatalf("paired devices = %d, want 2", snap.PairedDevices)
	}

	// Revoking the unused code must not drop active sessions.
	payload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, activeCode := decodePairPayload(t, payload)
	p.Revoke()
	if !p.ValidSession(tokens[2]) {
		t.Fatal("Revoke dropped an active session")
	}
	if p.CheckPairCode(activeCode) {
		t.Fatal("revoked code still valid")
	}

	// A new process has a new manager and therefore loses all sessions/codes.
	restarted := newTestPairing(t, clock, 2)
	if restarted.ValidSession(tokens[1]) || restarted.ValidSession(tokens[2]) {
		t.Fatal("session survived manager restart")
	}
	if restarted.CheckPairCode(activeCode) {
		t.Fatal("pair code survived manager restart")
	}
	if _, ok, err := restarted.ConsumePairCode(activeCode); ok || err != nil {
		t.Fatal("old code consumed after restart")
	}
}

func TestLocalTailscaleIPv4Discovery(t *testing.T) {
	status := TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{
			netip.MustParseAddr("fd7a:115c:a1e0::1"),
			netip.MustParseAddr("100.64.0.42"),
			netip.MustParseAddr("100.64.0.43"),
		},
	}
	got, err := LocalTailscaleIPv4(status)
	if err != nil || got != netip.MustParseAddr("100.64.0.42") {
		t.Fatalf("LocalTailscaleIPv4 = %v, %v", got, err)
	}
	for _, bad := range []TailscaleStatus{
		{Running: false, SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.42")}},
		{Running: true},
		{Running: true, SelfIPs: []netip.Addr{netip.MustParseAddr("fd7a:115c:a1e0::1"), netip.MustParseAddr("127.0.0.1")}},
	} {
		if _, err := LocalTailscaleIPv4(bad); err != ErrNotTailscaleNode {
			t.Fatalf("LocalTailscaleIPv4 bad status err = %v, want ErrNotTailscaleNode", err)
		}
	}
}
