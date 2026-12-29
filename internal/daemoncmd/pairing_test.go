package daemoncmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

type fakePairingTailscale struct {
	mu     sync.Mutex
	status chatbridge.TailscaleStatus
	err    error
	calls  int
}

func (f *fakePairingTailscale) Status(context.Context) (chatbridge.TailscaleStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.status, f.err
}

func (f *fakePairingTailscale) setStatus(status chatbridge.TailscaleStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = status
}

func (f *fakePairingTailscale) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakePairingBackend struct{}

func (fakePairingBackend) ListChannels(context.Context) ([]chatbridge.ChannelInfo, error) {
	return nil, nil
}

func (fakePairingBackend) GetChannel(context.Context, string) (chatbridge.ChannelInfo, error) {
	return chatbridge.ChannelInfo{}, chatbridge.ErrNotFound
}

func (fakePairingBackend) CreateTopic(context.Context, string, string) (chatbridge.TopicInfo, error) {
	return chatbridge.TopicInfo{}, chatbridge.ErrInvalid
}

func (fakePairingBackend) PageMessages(context.Context, string, int64, int) (chatbridge.MessagePage, error) {
	return chatbridge.MessagePage{}, nil
}

func (fakePairingBackend) SendMessage(context.Context, string, string, string, []chatbridge.Image, int64) error {
	return nil
}

func (fakePairingBackend) SetChannelHiddenInAll(context.Context, string, bool) error {
	return nil
}

func (fakePairingBackend) SetTopicStatus(context.Context, string, string) error {
	return nil
}

func (fakePairingBackend) FilePreview(context.Context, chatbridge.FilePreviewRequest) (chatbridge.FilePreview, error) {
	return chatbridge.FilePreview{}, nil
}

type addrOverrideListener struct {
	net.Listener
	remote net.Addr

	mu     sync.Mutex
	closes int
}

func (l *addrOverrideListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &addrOverrideConn{Conn: conn, remote: l.remote}, nil
}

func (l *addrOverrideListener) Close() error {
	l.mu.Lock()
	l.closes++
	l.mu.Unlock()
	return l.Listener.Close()
}

func (l *addrOverrideListener) closeCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closes
}

type addrOverrideConn struct {
	net.Conn
	remote net.Addr
}

func (c *addrOverrideConn) RemoteAddr() net.Addr { return c.remote }

func testTailscaleStatus() chatbridge.TailscaleStatus {
	return chatbridge.TailscaleStatus{
		Running: true,
		SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.1")},
		Peers: []chatbridge.TailscalePeer{{
			IPs:    []netip.Addr{netip.MustParseAddr("100.64.0.2")},
			Online: true,
		}},
	}
}

func safeSnapshotSummary(s pairingSnapshot) string {
	return fmt.Sprintf("state=%q running=%t endpoint_len=%d payload_len=%d expires_at_len=%d remaining_ms=%d paired_devices=%d",
		s.State, s.Running, len(s.Endpoint), len(s.Payload), len(s.ExpiresAt), s.RemainingMS, s.PairedDevices)
}

func safeProtocolErrorSummary(pe *protocol.Error) string {
	if pe == nil {
		return "error=nil"
	}
	return fmt.Sprintf("error_code=%q error_message_len=%d", pe.Code, len(pe.Message))
}

func safeErrorSummary(err error) string {
	if err == nil {
		return "err=nil"
	}
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return safeProtocolErrorSummary(pe)
	}
	return fmt.Sprintf("err_type=%T", err)
}

func safeRPCResultSummary(res pairRPCResult) string {
	if res.err == nil {
		return fmt.Sprintf("ok=%t result_len=%d error=nil", res.ok, len(res.result))
	}
	return fmt.Sprintf("ok=%t result_len=%d %s", res.ok, len(res.result), safeProtocolErrorSummary(res.err))
}

func safeFramesSummary(frames []ipc.Frame) string {
	var b strings.Builder
	fmt.Fprintf(&b, "count=%d", len(frames))
	for i, frame := range frames {
		fmt.Fprintf(&b, " frame[%d]={type=%d flags=%d payload_len=%d}", i, frame.Type, frame.Flags, len(frame.Payload))
	}
	return b.String()
}

type testPairingListener struct {
	mu       sync.Mutex
	listener *addrOverrideListener
	requests []string
	failErr  error
}

func (f *testPairingListener) listen(network, address string) (net.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, network+" "+address)
	if f.failErr != nil {
		return nil, f.failErr
	}
	base, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f.listener = &addrOverrideListener{
		Listener: base,
		remote:   &net.TCPAddr{IP: net.ParseIP("100.64.0.2"), Port: 40000},
	}
	return f.listener, nil
}

func (f *testPairingListener) lastRequest() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return ""
	}
	return f.requests[len(f.requests)-1]
}

func (f *testPairingListener) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *testPairingListener) current() *addrOverrideListener {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listener
}

func newTestController(t *testing.T, enabled bool, ts *fakePairingTailscale, ln *testPairingListener, now *time.Time) *pairingController {
	t.Helper()
	return newPairingController(pairingDeps{
		enabled:          enabled,
		listen:           ln.listen,
		tailscale:        ts,
		backend:          fakePairingBackend{},
		now:              func() time.Time { return *now },
		ttl:              chatbridge.PairCodeTTL,
		upstreamTimeout:  time.Second,
		tailscaleTimeout: time.Second,
	})
}

type pairingQR struct {
	Type        string `json:"type"`
	Version     int    `json:"v"`
	Endpoint    string `json:"endpoint"`
	Code        string `json:"code"`
	Fingerprint string `json:"fingerprint"`
	Routes      struct {
		Tailscale string   `json:"t"`
		Relay     string   `json:"r"`
		LAN       []string `json:"l"`
	} `json:"routes"`
}

func decodePairingPayload(t *testing.T, payload string) pairingQR {
	t.Helper()
	if len(payload) == 0 || len(payload) > chatbridge.MaxPairPayloadBytes {
		t.Fatalf("payload length = %d", len(payload))
	}
	var qr pairingQR
	if err := json.Unmarshal([]byte(payload), &qr); err != nil {
		t.Fatalf("decode payload failed: %s", safeErrorSummary(err))
	}
	if qr.Type != chatbridge.PairProtocolType || qr.Version < chatbridge.PairProtocolVersion || qr.Version > chatbridge.PairProtocolVersionRoutes {
		t.Fatalf("unexpected payload type/version: type_len=%d version=%d", len(qr.Type), qr.Version)
	}
	if qr.Version != chatbridge.PairProtocolVersionRoutes && qr.Endpoint == "" {
		t.Fatalf("legacy payload missing endpoint for version %d", qr.Version)
	}
	if err := chatbridge.ValidatePairCode(qr.Code); err != nil {
		t.Fatalf("invalid pair code: %s", safeErrorSummary(err))
	}
	return qr
}

func pairingHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
}

func postPairCode(baseURL, code, contentType, body string) (*http.Response, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, baseURL+"/v1/pair", strings.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+code)
	resp, err := pairingHTTPClient().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data, nil
}

func getWithSession(baseURL, token string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, baseURL+"/v1/groups", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := pairingHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp, nil
}

func TestPairingControllerStartRefreshStopAndRestart(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ts := &fakePairingTailscale{status: testTailscaleStatus()}
	ln := &testPairingListener{}
	ctrl := newTestController(t, true, ts, ln, &now)
	defer ctrl.Shutdown()

	initial := ctrl.Snapshot()
	if initial.State != "empty" || initial.Running || initial.Endpoint != "" || initial.Payload != "" || initial.PairedDevices != 0 {
		t.Fatalf("initial snapshot: %s", safeSnapshotSummary(initial))
	}

	active, err := ctrl.Start(8787)
	if err != nil {
		t.Fatalf("start failed: %s", safeErrorSummary(err))
	}
	if ln.lastRequest() != "tcp4 100.64.0.1:8787" {
		t.Fatalf("listen request did not use the expected tailnet endpoint: request_len=%d", len(ln.lastRequest()))
	}
	if active.State != "active" || !active.Running || active.Endpoint != "100.64.0.1:8787" || active.PairedDevices != 0 {
		t.Fatalf("active snapshot: %s", safeSnapshotSummary(active))
	}
	if active.RemainingMS <= 0 || active.RemainingMS > 120000 {
		t.Fatalf("remaining_ms = %d", active.RemainingMS)
	}
	if _, err := time.Parse(time.RFC3339Nano, active.ExpiresAt); err != nil {
		t.Fatalf("invalid expires_at: len=%d %s", len(active.ExpiresAt), safeErrorSummary(err))
	}
	qr := decodePairingPayload(t, active.Payload)
	if qr.Endpoint != active.Endpoint {
		t.Fatalf("payload endpoint mismatch: payload_endpoint_len=%d snapshot_endpoint_len=%d", len(qr.Endpoint), len(active.Endpoint))
	}

	// Same port while active is idempotent and does not rebind.
	again, err := ctrl.Start(8787)
	if err != nil || again.Payload != active.Payload {
		t.Fatalf("idempotent start: %s, %s", safeSnapshotSummary(again), safeErrorSummary(err))
	}
	if ln.requestCount() != 1 {
		t.Fatalf("listen count = %d, want 1", ln.requestCount())
	}

	refreshed, err := ctrl.Refresh()
	if err != nil {
		t.Fatalf("refresh failed: %s", safeErrorSummary(err))
	}
	if refreshed.State != "active" || refreshed.Payload == active.Payload {
		t.Fatalf("refresh snapshot: %s", safeSnapshotSummary(refreshed))
	}
	newQR := decodePairingPayload(t, refreshed.Payload)
	baseURL := "http://" + ln.current().Addr().String()

	if resp, _, err := postPairCode(baseURL, qr.Code, "application/json", "{}"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old code status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}
	resp, body, err := postPairCode(baseURL, newQR.Code, "application/json", "{}")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("new code status = %v, body_len=%d, %s", respStatus(resp), len(body), safeErrorSummary(err))
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("unexpected Cache-Control header: value_len=%d", len(got))
	}
	var pairResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &pairResp); err != nil {
		t.Fatalf("decode pair response failed: %s", safeErrorSummary(err))
	}
	if len(pairResp.Token) != chatbridge.SessionTokenLength {
		t.Fatalf("session token length = %d", len(pairResp.Token))
	}
	sessionToken := pairResp.Token

	paired := ctrl.Snapshot()
	if paired.State != "paired" || !paired.Running || paired.Endpoint != "100.64.0.1:8787" || paired.Payload != "" || paired.ExpiresAt != "" || paired.RemainingMS != 0 || paired.PairedDevices != 1 {
		t.Fatalf("paired snapshot: %s", safeSnapshotSummary(paired))
	}
	if resp, _, err := postPairCode(baseURL, newQR.Code, "application/json", "{}"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed code status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}
	if resp, err := getWithSession(baseURL, sessionToken); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("session auth status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}
	if resp, err := getWithSession(baseURL, ""); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous group status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}

	// Starting again after a pair reuses the listener and issues a new code.
	reissued, err := ctrl.Start(8787)
	if err != nil || reissued.State != "active" || reissued.Payload == "" || reissued.PairedDevices != 1 {
		t.Fatalf("reissued snapshot: %s, %s", safeSnapshotSummary(reissued), safeErrorSummary(err))
	}
	if ln.requestCount() != 1 {
		t.Fatalf("listen count = %d, want 1", ln.requestCount())
	}
	reissuedQR := decodePairingPayload(t, reissued.Payload)
	refreshed2, err := ctrl.Refresh()
	if err != nil || refreshed2.Payload == reissued.Payload {
		t.Fatalf("second refresh: %s, %s", safeSnapshotSummary(refreshed2), safeErrorSummary(err))
	}
	unused := decodePairingPayload(t, refreshed2.Payload)

	closed := ctrl.ClosePanel()
	if !closed.Running || closed.Payload != "" || closed.PairedDevices != 1 || ln.current().closeCount() != 0 {
		t.Fatalf("panel close: %s", safeSnapshotSummary(closed))
	}
	if resp, err := getWithSession(baseURL, sessionToken); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatal("paired session disconnected when panel closed")
	}
	if resp, _, err := postPairCode(baseURL, unused.Code, "application/json", "{}"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("unused code survived panel close")
	}
	stopped := ctrl.Stop()
	if stopped.State != "empty" || stopped.Running || stopped.Endpoint != "" || stopped.Payload != "" || stopped.PairedDevices != 1 {
		t.Fatalf("stopped snapshot: %s", safeSnapshotSummary(stopped))
	}
	if ln.current().closeCount() == 0 {
		t.Fatal("listener was not closed")
	}
	if ctrl.pairing.CheckPairCode(unused.Code) {
		t.Fatal("unused code survived stop")
	}
	if ctrl.pairing.CheckPairCode(reissuedQR.Code) {
		t.Fatal("previous code survived stop")
	}
	if _, _, err := postPairCode(baseURL, unused.Code, "application/json", "{}"); err == nil {
		t.Fatal("HTTP listener still accepted after stop")
	}
	stoppedAgain := ctrl.Stop()
	if !reflect.DeepEqual(stoppedAgain, stopped) {
		t.Fatalf("repeated stop: got %s want %s", safeSnapshotSummary(stoppedAgain), safeSnapshotSummary(stopped))
	}

	// Restarting the same port keeps paired sessions in memory.
	restarted, err := ctrl.Start(8787)
	if err != nil || restarted.State != "active" || restarted.PairedDevices != 1 || restarted.Endpoint != "100.64.0.1:8787" {
		t.Fatalf("restarted snapshot: %s, %s", safeSnapshotSummary(restarted), safeErrorSummary(err))
	}
	restartURL := "http://" + ln.current().Addr().String()
	if resp, err := getWithSession(restartURL, sessionToken); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("session after restart status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}
	restartedQR := decodePairingPayload(t, restarted.Payload)
	if restartedQR.Code == unused.Code || restartedQR.Code == reissuedQR.Code {
		t.Fatal("restart reused an old code")
	}

	// A different port replaces the endpoint and drops old sessions.
	changed, err := ctrl.Start(8788)
	if err != nil || changed.Endpoint != "100.64.0.1:8788" || changed.PairedDevices != 0 || changed.State != "active" {
		t.Fatalf("changed port snapshot: %s, %s", safeSnapshotSummary(changed), safeErrorSummary(err))
	}
	if ln.requestCount() != 3 {
		t.Fatalf("listen count after port change = %d, want 3", ln.requestCount())
	}
	changedURL := "http://" + ln.current().Addr().String()
	if resp, err := getWithSession(changedURL, sessionToken); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after port change status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}

	ctrl.Shutdown()
	afterShutdown := ctrl.Snapshot()
	if !reflect.DeepEqual(afterShutdown, pairingSnapshot{State: "empty"}) {
		t.Fatalf("shutdown snapshot: %s", safeSnapshotSummary(afterShutdown))
	}
	if _, err := ctrl.Start(8787); err == nil {
		t.Fatal("start succeeded after shutdown")
	} else {
		assertPairingError(t, err, protocol.CodeInternal)
	}
}

func respStatus(resp *http.Response) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

func assertPairingError(t *testing.T, err error, code string) *protocol.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", code)
	}
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		t.Fatalf("error type %T is not a protocol error", err)
	}
	if pe.Code != code {
		t.Fatalf("error code = %q, want %q (message_len=%d)", pe.Code, code, len(pe.Message))
	}
	return pe
}

func TestPairingControllerExpiryAndFailures(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}
	ts := &fakePairingTailscale{status: testTailscaleStatus()}
	ln := &testPairingListener{}
	ctrl := newPairingController(pairingDeps{
		enabled:          true,
		listen:           ln.listen,
		tailscale:        ts,
		backend:          fakePairingBackend{},
		now:              clock,
		ttl:              chatbridge.PairCodeTTL,
		upstreamTimeout:  time.Second,
		tailscaleTimeout: time.Second,
	})
	defer ctrl.Shutdown()

	active, err := ctrl.Start(8787)
	if err != nil {
		t.Fatalf("start failed: %s", safeErrorSummary(err))
	}
	qr := decodePairingPayload(t, active.Payload)
	advance(121 * time.Second)

	expired := ctrl.Snapshot()
	if expired.State != "expired" || !expired.Running || expired.Endpoint != "100.64.0.1:8787" || expired.Payload != "" || expired.ExpiresAt != "" || expired.RemainingMS != 0 {
		t.Fatalf("expired snapshot: %s", safeSnapshotSummary(expired))
	}
	baseURL := "http://" + ln.current().Addr().String()
	if resp, _, err := postPairCode(baseURL, qr.Code, "application/json", "{}"); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired code status = %v, %s", respStatus(resp), safeErrorSummary(err))
	}
	refreshed, err := ctrl.Refresh()
	if err != nil || refreshed.State != "active" || refreshed.Payload == "" {
		t.Fatalf("refresh after expiry: %s, %s", safeSnapshotSummary(refreshed), safeErrorSummary(err))
	}
	if qr2 := decodePairingPayload(t, refreshed.Payload); qr2.Code == qr.Code {
		t.Fatal("refresh after expiry reused the expired code")
	}
	ctrl.Stop()
	if _, err := ctrl.Refresh(); err == nil {
		t.Fatal("refresh while stopped succeeded")
	} else {
		assertPairingError(t, err, protocol.CodeInvalidRequest)
	}

	for _, port := range []int{-1, 0, 65536} {
		if _, err := ctrl.Start(port); err == nil {
			t.Fatalf("port %d accepted", port)
		} else {
			assertPairingError(t, err, protocol.CodeInvalidParams)
		}
	}

	// A binding failure never echoes the underlying error or leaks active state.
	failTS := &fakePairingTailscale{status: testTailscaleStatus()}
	failLN := &testPairingListener{failErr: errors.New("secret bind detail")}
	failCtrl := newPairingController(pairingDeps{
		enabled:   true,
		listen:    failLN.listen,
		tailscale: failTS,
		backend:   fakePairingBackend{},
		now:       clock,
	})
	defer failCtrl.Shutdown()
	_, err = failCtrl.Start(8787)
	pe := assertPairingError(t, err, protocol.CodeInternal)
	if strings.Contains(pe.Message, "secret") {
		t.Fatalf("bind error leaked detail: %s", safeProtocolErrorSummary(pe))
	}
	snap := failCtrl.Snapshot()
	if snap.Running || snap.State != "empty" || snap.Endpoint != "" || snap.Payload != "" || snap.PairedDevices != 0 {
		t.Fatalf("snapshot after bind failure: %s", safeSnapshotSummary(snap))
	}

	// A Tailscale failure is sanitized and never binds a listener.
	tsErr := &fakePairingTailscale{err: errors.New("secret tailscale detail")}
	tsErrLN := &testPairingListener{}
	tsErrCtrl := newPairingController(pairingDeps{
		enabled:   true,
		listen:    tsErrLN.listen,
		tailscale: tsErr,
		backend:   fakePairingBackend{},
	})
	defer tsErrCtrl.Shutdown()
	_, err = tsErrCtrl.Start(8787)
	pe = assertPairingError(t, err, protocol.CodeInternal)
	if strings.Contains(pe.Message, "secret") {
		t.Fatalf("tailscale error leaked detail: %s", safeProtocolErrorSummary(pe))
	}
	if tsErrLN.requestCount() != 0 {
		t.Fatalf("listener bound %d times despite tailscale error", tsErrLN.requestCount())
	}
	if tsErr.callCount() == 0 {
		t.Fatal("tailscale status was not consulted")
	}

	// Stopped Tailscale nodes are rejected as unavailable.
	offTS := &fakePairingTailscale{status: chatbridge.TailscaleStatus{Running: false}}
	offLN := &testPairingListener{}
	offCtrl := newPairingController(pairingDeps{
		enabled:   true,
		listen:    offLN.listen,
		tailscale: offTS,
		backend:   fakePairingBackend{},
	})
	defer offCtrl.Shutdown()
	_, err = offCtrl.Start(8787)
	assertPairingError(t, err, protocol.CodeInternal)
	if offCtrl.Snapshot().Running || offLN.requestCount() != 0 {
		t.Fatalf("offline Tailscale leaked state or listener")
	}
}

func TestPairingRPCHandlersContract(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ts := &fakePairingTailscale{status: testTailscaleStatus()}
	ln := &testPairingListener{}
	ctrl := newTestController(t, true, ts, ln, &now)
	// The RPC clock must also be controllable for expiry-free lifecycle tests.
	ctrl.now = func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) }
	defer ctrl.Shutdown()

	h := &handler{rpc: rpc.NewRegistry(), pairing: ctrl}
	h.registerPairingRPCs()

	res := callPairRPC(t, h, protocol.MethodChatPairStart, map[string]any{"port": 8787})
	var started pairingSnapshot
	if err := json.Unmarshal(res.result, &started); err != nil {
		t.Fatalf("decode start result failed: %s", safeErrorSummary(err))
	}
	if started.State != "active" || !started.Running || started.Endpoint != "100.64.0.1:8787" || started.Payload == "" || started.PairedDevices != 0 {
		t.Fatalf("start result: %s", safeSnapshotSummary(started))
	}
	if ln.lastRequest() != "tcp4 100.64.0.1:8787" {
		t.Fatalf("listen request did not use the expected tailnet endpoint: request_len=%d", len(ln.lastRequest()))
	}

	var snap pairingSnapshot
	if err := json.Unmarshal(callPairRPC(t, h, protocol.MethodChatPairSnapshot, nil).result, &snap); err != nil {
		t.Fatalf("decode snapshot result failed: %s", safeErrorSummary(err))
	}
	if snap.State != "active" || !snap.Running || snap.Payload != started.Payload {
		t.Fatalf("snapshot result: %s", safeSnapshotSummary(snap))
	}

	var refreshed pairingSnapshot
	if err := json.Unmarshal(callPairRPC(t, h, protocol.MethodChatPairRefresh, map[string]any{}).result, &refreshed); err != nil {
		t.Fatalf("decode refresh result failed: %s", safeErrorSummary(err))
	}
	if refreshed.State != "active" || refreshed.Payload == "" || refreshed.Payload == started.Payload {
		t.Fatalf("refresh result: %s", safeSnapshotSummary(refreshed))
	}

	var stopped pairingSnapshot
	if err := json.Unmarshal(callPairRPC(t, h, protocol.MethodChatPairStop, map[string]any{}).result, &stopped); err != nil {
		t.Fatalf("decode stop result failed: %s", safeErrorSummary(err))
	}
	if stopped.State != "empty" || stopped.Running || stopped.Endpoint != "" || stopped.Payload != "" || stopped.PairedDevices != 0 {
		t.Fatalf("stop result: %s", safeSnapshotSummary(stopped))
	}
	if repeat := callPairRPC(t, h, protocol.MethodChatPairStop, map[string]any{}); !repeat.ok || !bytesEqualJSON(repeat.result, callPairRPC(t, h, protocol.MethodChatPairSnapshot, map[string]any{}).result) {
		t.Fatalf("repeated stop: %s", safeRPCResultSummary(repeat))
	}

	// An omitted port defaults to 8787.
	if err := json.Unmarshal(callPairRPC(t, h, protocol.MethodChatPairStart, nil).result, &snap); err != nil {
		t.Fatalf("decode default-port start failed: %s", safeErrorSummary(err))
	}
	if ln.lastRequest() != "tcp4 100.64.0.1:8787" || snap.State != "active" {
		t.Fatalf("default-port start mismatch: request_len=%d snapshot=%s", len(ln.lastRequest()), safeSnapshotSummary(snap))
	}

	for _, params := range []map[string]any{
		{"port": 0},
		{"port": 65536},
		{"port": "8787"},
		{"port": 8787.5},
	} {
		res := callPairRPC(t, h, protocol.MethodChatPairStart, params)
		if res.err == nil || res.err.Code != protocol.CodeInvalidParams {
			t.Fatalf("invalid start params returned unexpected error: %s", safeProtocolErrorSummary(res.err))
		}
	}

	// Refresh and stop report not-running after stop; snapshot never errors.
	callPairRPC(t, h, protocol.MethodChatPairStop, map[string]any{})
	if res := callPairRPC(t, h, protocol.MethodChatPairRefresh, map[string]any{}); res.err == nil || res.err.Code != protocol.CodeInvalidRequest {
		t.Fatalf("refresh while stopped error: %s", safeProtocolErrorSummary(res.err))
	}
	if res := callPairRPC(t, h, protocol.MethodChatPairSnapshot, map[string]any{}); res.err != nil {
		t.Fatalf("snapshot error: %s", safeProtocolErrorSummary(res.err))
	}

	// Remote/standalone daemons (no pairing controller) reject actions safely.
	disabled := &handler{rpc: rpc.NewRegistry()}
	disabled.registerPairingRPCs()
	if res := callPairRPC(t, disabled, protocol.MethodChatPairSnapshot, map[string]any{}); res.err != nil {
		t.Fatalf("disabled snapshot error: %s", safeProtocolErrorSummary(res.err))
	} else if err := json.Unmarshal(res.result, &snap); err != nil || snap.State != "empty" || snap.Running || snap.Endpoint != "" || snap.PairedDevices != 0 {
		t.Fatalf("disabled snapshot: %s, %s", safeSnapshotSummary(snap), safeErrorSummary(err))
	}
	for _, method := range []string{protocol.MethodChatPairStart, protocol.MethodChatPairRefresh, protocol.MethodChatPairStop} {
		res := callPairRPC(t, disabled, method, map[string]any{"port": 8787})
		if res.err == nil || res.err.Code != protocol.CodeInvalidRequest {
			t.Fatalf("disabled %s error: %s", method, safeProtocolErrorSummary(res.err))
		}
		if strings.Contains(res.err.Message, "secret") {
			t.Fatalf("disabled %s leaked detail: %s", method, safeProtocolErrorSummary(res.err))
		}
	}

	// A failing controller error stays sanitized at the RPC boundary.
	failTS := &fakePairingTailscale{err: errors.New("secret rpc tailscale")}
	failLN := &testPairingListener{}
	failCtrl := newPairingController(pairingDeps{
		enabled:   true,
		listen:    failLN.listen,
		tailscale: failTS,
		backend:   fakePairingBackend{},
	})
	defer failCtrl.Shutdown()
	failH := &handler{rpc: rpc.NewRegistry(), pairing: failCtrl}
	failH.registerPairingRPCs()
	res = callPairRPC(t, failH, protocol.MethodChatPairStart, map[string]any{})
	if res.err == nil || res.err.Code != protocol.CodeInternal || strings.Contains(res.err.Message, "secret") {
		t.Fatalf("failing start error = %s", safeProtocolErrorSummary(res.err))
	}
}

type pairRPCResult struct {
	ok     bool
	result json.RawMessage
	err    *protocol.Error
}

func callPairRPC(t *testing.T, h *handler, method string, params any) pairRPCResult {
	t.Helper()
	req := map[string]any{"id": 1, "method": method}
	if params != nil {
		req["params"] = params
	}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request failed: %s", safeErrorSummary(err))
	}
	out := h.rpc.Handle(context.Background(), payload)
	var env struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatalf("decode response failed: bytes=%d %s", len(out), safeErrorSummary(err))
	}
	return pairRPCResult{ok: env.Error == nil, result: env.Result, err: env.Error}
}

func bytesEqualJSON(a, b json.RawMessage) bool {
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return false
	}
	aj, _ := json.Marshal(av)
	bj, _ := json.Marshal(bv)
	return string(aj) == string(bj)
}

type fakeServeListener struct {
	addr       net.Addr
	accepting  chan struct{}
	acceptOnce sync.Once
	fail       chan struct{}
	failOnce   sync.Once
	closed     chan struct{}
	closeOnce  sync.Once
	acceptErr  error

	mu     sync.Mutex
	closes int
}

func newFakeServeListener(addr net.Addr) *fakeServeListener {
	return &fakeServeListener{
		addr:      addr,
		accepting: make(chan struct{}),
		fail:      make(chan struct{}),
		closed:    make(chan struct{}),
		acceptErr: errors.New("secret accept failure"),
	}
}

func (l *fakeServeListener) Accept() (net.Conn, error) {
	l.acceptOnce.Do(func() { close(l.accepting) })
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	case <-l.fail:
		return nil, l.acceptErr
	}
}

func (l *fakeServeListener) Addr() net.Addr { return l.addr }

func (l *fakeServeListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	l.mu.Lock()
	l.closes++
	l.mu.Unlock()
	return nil
}

func (l *fakeServeListener) failNow() {
	l.failOnce.Do(func() { close(l.fail) })
}

func (l *fakeServeListener) waitAccepting(t *testing.T) {
	t.Helper()
	select {
	case <-l.accepting:
	case <-time.After(2 * time.Second):
		t.Fatal("pairing Serve did not start accepting")
	}
}

func (l *fakeServeListener) waitClosed(t *testing.T) {
	t.Helper()
	select {
	case <-l.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("pairing listener was not closed")
	}
}

type scriptedPairingListener struct {
	mu        sync.Mutex
	listeners []*fakeServeListener
	requests  []string
}

func (f *scriptedPairingListener) listen(network, address string) (net.Listener, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, network+" "+address)
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, err
	}
	ln := newFakeServeListener(&net.TCPAddr{IP: net.IP(ap.Addr().AsSlice()), Port: int(ap.Port())})
	f.listeners = append(f.listeners, ln)
	return ln, nil
}

func (f *scriptedPairingListener) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *scriptedPairingListener) current() *fakeServeListener {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.listeners) == 0 {
		return nil
	}
	return f.listeners[len(f.listeners)-1]
}

func waitPairingRunCleared(t *testing.T, ctrl *pairingController) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		ctrl.mu.Lock()
		running := ctrl.running
		run := ctrl.run
		ctrl.mu.Unlock()
		if !running && run == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("pairing controller did not clear the exited listener")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPairingControllerServeExitCleansInstance(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ts := &fakePairingTailscale{status: testTailscaleStatus()}
	factory := &scriptedPairingListener{}
	ctrl := newPairingController(pairingDeps{
		enabled:          true,
		listen:           factory.listen,
		tailscale:        ts,
		backend:          fakePairingBackend{},
		now:              func() time.Time { return now },
		ttl:              chatbridge.PairCodeTTL,
		upstreamTimeout:  time.Second,
		tailscaleTimeout: time.Second,
	})
	defer ctrl.Shutdown()

	active, err := ctrl.Start(8787)
	if err != nil || active.State != "active" || !active.Running {
		t.Fatalf("start: %s, %s", safeSnapshotSummary(active), safeErrorSummary(err))
	}
	oldQR := decodePairingPayload(t, active.Payload)
	first := factory.current()
	first.waitAccepting(t)
	ctrl.mu.Lock()
	oldRun := ctrl.run
	ctrl.mu.Unlock()
	if oldRun == nil {
		t.Fatal("start did not record a listener instance")
	}

	// A Serve failure must revoke the unused code and clear the active state
	// without requiring Snapshot or Stop to notice the dead instance first.
	first.failNow()
	waitPairingRunCleared(t, ctrl)
	first.waitClosed(t)
	failed := ctrl.Snapshot()
	if !reflect.DeepEqual(failed, pairingSnapshot{State: "empty"}) {
		t.Fatalf("snapshot after Serve failure: %s", safeSnapshotSummary(failed))
	}
	ctrl.mu.Lock()
	pairing := ctrl.pairing
	ctrl.mu.Unlock()
	if pairing == nil || pairing.CheckPairCode(oldQR.Code) {
		t.Fatal("unused code survived a Serve failure")
	}
	if _, err := ctrl.Refresh(); err == nil {
		t.Fatal("refresh succeeded after Serve failure")
	} else {
		assertPairingError(t, err, protocol.CodeInvalidRequest)
	}

	restarted, err := ctrl.Start(8787)
	if err != nil || restarted.State != "active" || restarted.Payload == "" {
		t.Fatalf("restart: %s, %s", safeSnapshotSummary(restarted), safeErrorSummary(err))
	}
	newQR := decodePairingPayload(t, restarted.Payload)
	second := factory.current()
	if second == first {
		t.Fatal("restart reused the failed listener instance")
	}
	second.waitAccepting(t)

	// A delayed cleanup callback from the old instance must not touch the new
	// listener's code or running state.
	ctrl.serveExited(oldRun)
	afterStale := ctrl.Snapshot()
	if !afterStale.Running || afterStale.State != "active" || afterStale.Payload != restarted.Payload {
		t.Fatalf("stale cleanup changed new snapshot: %s", safeSnapshotSummary(afterStale))
	}
	if !pairing.CheckPairCode(newQR.Code) {
		t.Fatal("stale cleanup revoked the new code")
	}

	// Stop must not deadlock against a live Serve goroutine.
	stopDone := make(chan struct{})
	go func() {
		ctrl.Stop()
		close(stopDone)
	}()
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop blocked on the live listener")
	}
	second.waitClosed(t)
	if snap := ctrl.Snapshot(); snap.Running || snap.State != "empty" {
		t.Fatalf("snapshot after Stop: %s", safeSnapshotSummary(snap))
	}

	// Stop after a dead Serve also returns without waiting forever.
	if _, err := ctrl.Start(8787); err != nil {
		t.Fatalf("second restart failed: %s", safeErrorSummary(err))
	}
	third := factory.current()
	third.waitAccepting(t)
	third.failNow()
	waitPairingRunCleared(t, ctrl)
	deadStop := make(chan struct{})
	go func() {
		ctrl.Stop()
		close(deadStop)
	}()
	select {
	case <-deadStop:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop blocked after Serve had already exited")
	}
	if factory.requestCount() != 3 {
		t.Fatalf("listen count = %d, want 3", factory.requestCount())
	}
}

func callFramedRPC(t *testing.T, from string, h ipc.Handler, id any, method string, params any) (pairRPCResult, []byte) {
	t.Helper()
	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request failed: %s", safeErrorSummary(err))
	}
	frames, err := h.Handle(from, ipc.Frame{Type: ipc.TypeRPC, Payload: payload})
	if err != nil {
		t.Fatalf("handle %s failed: %s", method, safeErrorSummary(err))
	}
	if len(frames) != 1 || frames[0].Type != ipc.TypeRPC {
		t.Fatalf("handle %s frames = %s", method, safeFramesSummary(frames))
	}
	var env struct {
		ID     json.RawMessage `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(frames[0].Payload, &env); err != nil {
		t.Fatalf("decode response failed: bytes=%d %s", len(frames[0].Payload), safeErrorSummary(err))
	}
	return pairRPCResult{ok: env.Error == nil, result: env.Result, err: env.Error}, frames[0].Payload
}

func TestPairingRPCGuardAllowsOnlyLocalIPC(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ts := &fakePairingTailscale{status: testTailscaleStatus()}
	factory := &scriptedPairingListener{}
	ctrl := newPairingController(pairingDeps{
		enabled:          true,
		listen:           factory.listen,
		tailscale:        ts,
		backend:          fakePairingBackend{},
		now:              func() time.Time { return now },
		ttl:              chatbridge.PairCodeTTL,
		upstreamTimeout:  time.Second,
		tailscaleTimeout: time.Second,
	})
	defer ctrl.Shutdown()

	h := &handler{rpc: rpc.NewRegistry(), pairing: ctrl}
	h.registerPairingRPCs()
	h.rpc.Register(protocol.MethodPing, func(context.Context, json.RawMessage) (any, error) {
		return map[string]bool{"pong": true}, nil
	})
	optional := restrictPairingRPCs(h)

	pairMethods := []string{
		protocol.MethodChatPairResume,
		protocol.MethodChatPairStart,
		protocol.MethodChatPairSnapshot,
		protocol.MethodChatPairRefresh,
		protocol.MethodChatPairStop,
		protocol.MethodChatPairUnpair,
	}
	for i, method := range pairMethods {
		res, raw := callFramedRPC(t, "optional-client", optional, 100+i, method, map[string]any{"port": 8787})
		if res.ok || res.err == nil {
			t.Fatalf("optional transport %s succeeded: response_len=%d %s", method, len(raw), safeRPCResultSummary(res))
		}
		if res.err.Code != protocol.CodeInvalidRequest {
			t.Fatalf("optional transport %s code = %q, want %q", method, res.err.Code, protocol.CodeInvalidRequest)
		}
		if len(res.result) != 0 {
			t.Fatalf("optional transport %s returned result: result_len=%d", method, len(res.result))
		}
		if !strings.Contains(res.err.Message, "local IPC") {
			t.Fatalf("optional transport %s message mismatch: %s", method, safeProtocolErrorSummary(res.err))
		}
	}
	if factory.requestCount() != 0 {
		t.Fatalf("blocked optional request bound %d listeners", factory.requestCount())
	}
	if snap := ctrl.Snapshot(); !reflect.DeepEqual(snap, pairingSnapshot{State: "empty"}) {
		t.Fatalf("blocked optional requests changed snapshot: %s", safeSnapshotSummary(snap))
	}

	// The local Unix IPC handler can still start pairing and read the payload.
	startRes, raw := callFramedRPC(t, "unix-client", h, 7, protocol.MethodChatPairStart, map[string]any{"port": 8787})
	if !startRes.ok {
		t.Fatalf("local start failed: response_len=%d %s", len(raw), safeRPCResultSummary(startRes))
	}
	var started pairingSnapshot
	if err := json.Unmarshal(startRes.result, &started); err != nil {
		t.Fatalf("decode local start failed: %s", safeErrorSummary(err))
	}
	if started.State != "active" || !started.Running || started.Payload == "" {
		t.Fatalf("local start snapshot: %s", safeSnapshotSummary(started))
	}
	localListener := factory.current()
	localListener.waitAccepting(t)

	// Even with an active code, optional transports cannot read it or stop it.
	for _, method := range pairMethods[1:] {
		res, response := callFramedRPC(t, "optional-client", optional, 9, method, map[string]any{})
		if res.ok || res.err == nil || res.err.Code != protocol.CodeInvalidRequest {
			t.Fatalf("active optional %s unexpected response: response_len=%d %s", method, len(response), safeRPCResultSummary(res))
		}
		if strings.Contains(string(response), started.Payload) || strings.Contains(string(response), decodePairingPayload(t, started.Payload).Code) {
			t.Fatalf("active optional %s leaked pairing data: response_len=%d", method, len(response))
		}
	}
	if snap := ctrl.Snapshot(); !snap.Running || snap.Payload != started.Payload {
		t.Fatalf("optional transport changed active pairing: %s", safeSnapshotSummary(snap))
	}

	// Other RPCs keep working on the optional transports.
	pingRes, pingRaw := callFramedRPC(t, "optional-client", optional, 12, protocol.MethodPing, nil)
	if !pingRes.ok || !bytesEqualJSON(pingRes.result, json.RawMessage(`{"pong":true}`)) {
		t.Fatalf("optional ping unexpected: response_len=%d %s", len(pingRaw), safeRPCResultSummary(pingRes))
	}

	// Local IPC snapshot keeps returning the payload.
	localSnapRes, localSnapRaw := callFramedRPC(t, "unix-client", h, 13, protocol.MethodChatPairSnapshot, map[string]any{})
	if !localSnapRes.ok {
		t.Fatalf("local snapshot failed: response_len=%d %s", len(localSnapRaw), safeRPCResultSummary(localSnapRes))
	}
	var localSnap pairingSnapshot
	if err := json.Unmarshal(localSnapRes.result, &localSnap); err != nil || localSnap.Payload != started.Payload {
		t.Fatalf("local snapshot: %s, %s", safeSnapshotSummary(localSnap), safeErrorSummary(err))
	}

	stopRes, stopRaw := callFramedRPC(t, "unix-client", h, 14, protocol.MethodChatPairStop, map[string]any{})
	if !stopRes.ok {
		t.Fatalf("local stop failed: response_len=%d %s", len(stopRaw), safeRPCResultSummary(stopRes))
	}
	var stopped pairingSnapshot
	if err := json.Unmarshal(stopRes.result, &stopped); err != nil || stopped.Running || stopped.State != "empty" {
		t.Fatalf("local stop snapshot: %s, %s", safeSnapshotSummary(stopped), safeErrorSummary(err))
	}
}

type fakeConnectorHandler struct {
	handled int
	opened  int
	closed  bool
}

func (f *fakeConnectorHandler) Handle(string, ipc.Frame) ([]ipc.Frame, error) {
	f.handled++
	return nil, nil
}

func (f *fakeConnectorHandler) Open(ipc.Conn) func() {
	f.opened++
	return func() { f.closed = true }
}

type frameFuncHandler func(string, ipc.Frame) ([]ipc.Frame, error)

func (f frameFuncHandler) Handle(from string, frame ipc.Frame) ([]ipc.Frame, error) {
	return f(from, frame)
}

func TestPairingRPCGuardPreservesConnector(t *testing.T) {
	base := &fakeConnectorHandler{}
	wrapped := restrictPairingRPCs(base)
	connector, ok := wrapped.(ipc.Connector)
	if !ok {
		t.Fatal("guarded handler dropped ipc.Connector")
	}
	closeFn := connector.Open(ipc.Conn{ID: "optional", Send: func(ipc.Frame) bool { return true }})
	if base.opened != 1 {
		t.Fatalf("Open calls = %d, want 1", base.opened)
	}
	if closeFn != nil {
		closeFn()
	}
	if !base.closed {
		t.Fatal("Open close callback was not preserved")
	}

	frames, err := wrapped.Handle("optional", ipc.Frame{Type: ipc.TypeHello, Payload: []byte("hello")})
	if err != nil || frames != nil {
		t.Fatalf("non-RPC frame: %s, %s", safeFramesSummary(frames), safeErrorSummary(err))
	}
	if base.handled != 1 {
		t.Fatalf("delegated frames = %d, want 1", base.handled)
	}

	var plain ipc.Handler = frameFuncHandler(func(string, ipc.Frame) ([]ipc.Frame, error) { return nil, nil })
	if _, ok := restrictPairingRPCs(plain).(ipc.Connector); ok {
		t.Fatal("guard invented a Connector for a plain handler")
	}
}

func TestPairingUnpairRPC(t *testing.T) {
	now := time.Now()
	ctrl := newTestController(t, true, &fakePairingTailscale{status: testTailscaleStatus()}, &testPairingListener{}, &now)
	defer ctrl.Shutdown()
	h := &handler{rpc: rpc.NewRegistry(), pairing: ctrl}
	h.registerPairingRPCs()
	active, err := ctrl.Start(8787)
	if err != nil {
		t.Fatal(err)
	}
	qr := decodePairingPayload(t, active.Payload)
	token, ok, err := ctrl.pairing.ConsumePairCode(qr.Code)
	if !ok || err != nil {
		t.Fatal("pair failed")
	}
	res := callPairRPC(t, h, protocol.MethodChatPairSnapshot, nil)
	var snapshot pairingSnapshot
	if !res.ok || json.Unmarshal(res.result, &snapshot) != nil || len(snapshot.Devices) != 1 || strings.Contains(string(res.result), token) {
		t.Fatal("invalid device snapshot")
	}
	id := snapshot.Devices[0].ID
	if id == "" {
		t.Fatal("missing management id")
	}
	for i := 0; i < 2; i++ {
		result := callPairRPC(t, h, protocol.MethodChatPairUnpair, map[string]string{"id": id})
		var after pairingSnapshot
		if !result.ok || json.Unmarshal(result.result, &after) != nil || after.PairedDevices != 0 || ctrl.pairing.ValidSession(token) {
			t.Fatal("revocation failed")
		}
	}
}

func TestPairingPersistentRestart(t *testing.T) {
	ts := &fakePairingTailscale{status: testTailscaleStatus()}
	ln := &testPairingListener{}
	deps := pairingDeps{enabled: true, sessionFile: filepath.Join(t.TempDir(), "phones.json"), listen: ln.listen, tailscale: ts, backend: fakePairingBackend{}}
	c := newPairingController(deps)
	defer func() { c.Shutdown() }()
	c.Resume()
	if ts.callCount() != 0 || ln.requestCount() != 0 {
		t.Fatal("started without devices")
	}
	snap, err := c.Start(9876)
	if err != nil {
		t.Fatal(err)
	}
	qr := decodePairingPayload(t, snap.Payload)
	url := func() string { return "http://" + ln.current().Addr().String() }
	resp, raw, err := postPairCode(url(), qr.Code, "application/json", "{}")
	var pair struct{ Token string }
	if err != nil || resp.StatusCode != 200 || json.Unmarshal(raw, &pair) != nil || pair.Token == "" {
		t.Fatal("pair failed")
	}
	device := c.Snapshot().Devices[0]
	pending, err := c.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	oldCode := decodePairingPayload(t, pending.Payload).Code
	check := func() {
		t.Helper()
		c.Resume()
		deadline := time.Now().Add(3 * time.Second)
		for !c.Snapshot().Running && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		s := c.Snapshot()
		if !s.Running || s.Endpoint != snap.Endpoint || s.Payload != "" || len(s.Devices) != 1 || s.Devices[0].ID != device.ID || s.Devices[0].Peer != device.Peer {
			t.Fatal("did not restore endpoint and device")
		}
		if r, err := getWithSession(url(), pair.Token); err != nil || r.StatusCode != 200 {
			t.Fatal("restored authorization failed")
		}
		if r, _, err := postPairCode(url(), oldCode, "application/json", "{}"); err != nil || r.StatusCode != 401 {
			t.Fatal("restored unused code")
		}
	}
	c.Shutdown()
	c = newPairingController(deps)
	check()
	c.Stop()
	if s := c.Snapshot(); s.Running || s.PairedDevices != 1 {
		t.Fatal("window quit lost pairing")
	}
	check()
	c.Shutdown()
	ts.setStatus(chatbridge.TailscaleStatus{})
	c = newPairingController(deps)
	c.Resume()
	if c.Snapshot().PairedDevices != 1 {
		t.Fatal("offline device missing")
	}
	c.Stop()
	ts.setStatus(testTailscaleStatus())
	check()
	if s, err := c.Start(9877); err != nil || s.PairedDevices != 0 {
		t.Fatal("endpoint switch retained devices")
	}
	c.Shutdown()
	c = newPairingController(deps)
	c.Resume()
	if c.Snapshot().PairedDevices != 0 || c.Snapshot().Running {
		t.Fatal("old endpoint resurrected")
	}
}
