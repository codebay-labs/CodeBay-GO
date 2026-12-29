package daemoncmd

import (
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

func waitPairingSnapshot(t *testing.T, ctrl *pairingController, timeout time.Duration, ready func(pairingSnapshot) bool) pairingSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap := ctrl.Snapshot()
		if ready(snap) {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap := ctrl.Snapshot()
	t.Fatalf("pairing snapshot did not reach expected state: running=%v state=%s endpointLen=%d payloadLen=%d lan=%v relay=%v paired=%d",
		snap.Running, snap.State, len(snap.Endpoint), len(snap.Payload), snap.LanRunning, snap.RelayConnected, snap.PairedDevices)
	return snap
}

func postPairingCodeTLS(t *testing.T, client *http.Client, base, code string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/v1/pair", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+code)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("pair request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair status = %d body=%s", resp.StatusCode, body)
	}
	var parsed struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Token) != 64 {
		t.Fatalf("invalid pair response: %v %s", err, body)
	}
	return parsed.Token
}

func TestPairingStandaloneLANStartPairAndResume(t *testing.T) {
	noRoutes := newPairingController(pairingDeps{enabled: true, backend: fakePairingBackend{}})
	if _, err := noRoutes.Start(8787); protocolErrorCode(err) != protocol.CodeInvalidRequest {
		t.Fatalf("standalone Start without LAN/relay error = %v", err)
	}
	noRoutes.Shutdown()

	dir := t.TempDir()
	ln := &pairTLSListener{}
	deps := pairingDeps{
		enabled:          true,
		sessionFile:      filepath.Join(dir, "phone-pairing.json"),
		listen:           ln.listen,
		backend:          fakePairingBackend{},
		now:              func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
		ttl:              120 * time.Second,
		upstreamTimeout:  2 * time.Second,
		tailscaleTimeout: time.Second,
		lanAddrs:         func() []string { return []string{"192.168.1.20"} },
	}
	ctrl := newPairingController(deps)
	enabled := true
	password := "correct-horse-battery"
	port := 19444
	if _, err := ctrl.configureLAN(&enabled, &password, &port); err != nil {
		t.Fatalf("configureLAN: %v", err)
	}
	started, err := ctrl.Start(8787)
	if err != nil {
		t.Fatalf("Start standalone LAN: %v", err)
	}
	if !started.Running || started.Endpoint != "" || !started.LanRunning || started.Code == "" || started.Payload == "" {
		t.Fatalf("standalone snapshot: running=%v endpoint=%q lan=%v code=%d payload=%d",
			started.Running, started.Endpoint, started.LanRunning, len(started.Code), len(started.Payload))
	}
	qr := decodePairingPayload(t, started.Payload)
	if qr.Version != 3 || qr.Code != started.Code || qr.Routes.Tailscale != "" || qr.Routes.Relay != "" ||
		len(qr.Routes.LAN) != 1 || qr.Routes.LAN[0] != "192.168.1.20:19444" || len(qr.Fingerprint) != 64 {
		t.Fatalf("standalone LAN QR mismatch: %+v", qr)
	}
	client := newPairTLSHTTPClient(t, ln.lanListener(t).Addr().String(), ctrl.direct.Get().TLSFingerprint)
	base := "https://" + ln.lanListener(t).Addr().String()
	token := postPairingCodeTLS(t, client, base, qr.Code)
	paired := ctrl.Snapshot()
	if paired.PairedDevices != 1 || paired.State != "paired" {
		t.Fatalf("LAN pair snapshot: state=%s paired=%d", paired.State, paired.PairedDevices)
	}
	deviceID := paired.Devices[0].ID
	if stopped := ctrl.Stop(); stopped.PairedDevices != 1 || stopped.Running {
		t.Fatalf("stop snapshot: running=%v paired=%d", stopped.Running, stopped.PairedDevices)
	}

	// Resume restores standalone authorization without generating a fresh QR.
	resumed := newPairingController(deps)
	resumed.Resume()
	restored := waitPairingSnapshot(t, resumed, 3*time.Second, func(s pairingSnapshot) bool { return s.Running })
	if restored.Payload != "" || restored.Endpoint != "" || restored.PairedDevices != 1 ||
		restored.Devices[0].ID != deviceID || restored.State == "active" {
		t.Fatalf("standalone resume snapshot: state=%s endpoint=%q payloadLen=%d paired=%d",
			restored.State, restored.Endpoint, len(restored.Payload), restored.PairedDevices)
	}
	resumed.mu.Lock()
	authOK := resumed.pairing != nil && resumed.pairing.ValidSession(token)
	resumed.mu.Unlock()
	if !authOK {
		t.Fatal("standalone LAN session did not survive resume")
	}
	time.Sleep(150 * time.Millisecond)
	if s := resumed.Snapshot(); s.Payload != "" || s.State == "active" {
		t.Fatalf("resume generated a QR code after bind: state=%s payloadLen=%d", s.State, len(s.Payload))
	}

	// Starting again keeps the device but issues a fresh one-time code and
	// publishes the current LAN route in a v3 payload.
	reissued, err := resumed.Start(8787)
	if err != nil {
		t.Fatalf("restart standalone LAN: %v", err)
	}
	if !reissued.Running || reissued.PairedDevices != 1 || reissued.Code == "" || reissued.Devices[0].ID != deviceID {
		t.Fatalf("reissued snapshot: running=%v paired=%d", reissued.Running, reissued.PairedDevices)
	}
	reissuedQR := decodePairingPayload(t, reissued.Payload)
	if reissuedQR.Version != 3 || reissuedQR.Code != reissued.Code || reissuedQR.Code == qr.Code || len(reissuedQR.Routes.LAN) != 1 {
		t.Fatalf("reissued QR mismatch: %+v", reissuedQR)
	}
	resumed.Shutdown()
}

func TestPairingStandaloneRelayStartAndResumeDoesNotIssueCode(t *testing.T) {
	relayServer := httptest.NewTLSServer(relay.NewServer("relay-key"))
	t.Cleanup(relayServer.Close)
	pool := x509.NewCertPool()
	pool.AddCert(relayServer.Certificate())
	dir := t.TempDir()
	deps := pairingDeps{
		enabled:          true,
		sessionFile:      filepath.Join(dir, "phone-pairing.json"),
		backend:          fakePairingBackend{},
		now:              func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
		ttl:              120 * time.Second,
		upstreamTimeout:  2 * time.Second,
		tailscaleTimeout: time.Second,
		relayRootCAs:     pool,
	}
	ctrl := newPairingController(deps)
	configured, err := ctrl.configureRelay(relayServer.URL, "relay-key")
	if err != nil {
		t.Fatalf("configureRelay: %v", err)
	}
	started, err := ctrl.Start(8787)
	if err != nil {
		t.Fatalf("Start standalone relay: %v", err)
	}
	if !started.Running || started.Endpoint != "" {
		t.Fatalf("standalone relay snapshot: running=%v endpoint=%q", started.Running, started.Endpoint)
	}
	active := waitPairingSnapshot(t, ctrl, 5*time.Second, func(s pairingSnapshot) bool {
		return s.Payload != "" && s.State == "active"
	})
	qr := decodePairingPayload(t, active.Payload)
	wantRelay := strings.TrimRight(relayServer.URL, "/") + "/r/" + configured.RelayID
	if qr.Version != 2 || qr.Endpoint != wantRelay || qr.Code != active.Code || qr.Fingerprint == "" || len(qr.Fingerprint) != 64 {
		t.Fatalf("standalone relay QR mismatch: v=%d codeMatch=%v fpLen=%d endpoint=%q want=%q",
			qr.Version, qr.Code == active.Code, len(qr.Fingerprint), qr.Endpoint, wantRelay)
	}
	ctrl.mu.Lock()
	token, ok, err := ctrl.pairing.ConsumePairCode(qr.Code)
	ctrl.mu.Unlock()
	if !ok || err != nil {
		t.Fatalf("consume relay QR code: ok=%v err=%v", ok, err)
	}
	deviceID := ctrl.Snapshot().Devices[0].ID
	ctrl.Stop()

	// Restoring a paired standalone relay desktop resumes the tunnel without
	// silently generating a new pairing code when the relay reconnects.
	resumed := newPairingController(deps)
	resumed.Resume()
	restored := waitPairingSnapshot(t, resumed, 5*time.Second, func(s pairingSnapshot) bool {
		return s.Running && s.RelayConnected
	})
	if restored.Payload != "" || restored.State == "active" || restored.PairedDevices != 1 || restored.Devices[0].ID != deviceID {
		t.Fatalf("standalone relay resume: state=%s payloadLen=%d paired=%d",
			restored.State, len(restored.Payload), restored.PairedDevices)
	}
	time.Sleep(250 * time.Millisecond)
	if s := resumed.Snapshot(); s.Payload != "" || s.State == "active" {
		t.Fatalf("relay resume generated a QR code: state=%s payloadLen=%d", s.State, len(s.Payload))
	}
	resumed.mu.Lock()
	valid := resumed.pairing != nil && resumed.pairing.ValidSession(token)
	resumed.mu.Unlock()
	if !valid {
		t.Fatal("relay session did not survive resume")
	}
	resumed.Shutdown()
}

func TestPairingRoutesSyncAcrossTailscaleLANAndRelay(t *testing.T) {
	relayServer := httptest.NewTLSServer(relay.NewServer("relay-key"))
	t.Cleanup(relayServer.Close)
	pool := x509.NewCertPool()
	pool.AddCert(relayServer.Certificate())
	dir := t.TempDir()
	ln := &pairTLSListener{}
	deps := pairingDeps{
		enabled:          true,
		sessionFile:      filepath.Join(dir, "phone-pairing.json"),
		listen:           ln.listen,
		tailscale:        &fakePairingTailscale{status: testTailscaleStatus()},
		backend:          fakePairingBackend{},
		now:              func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
		ttl:              120 * time.Second,
		upstreamTimeout:  2 * time.Second,
		tailscaleTimeout: time.Second,
		lanAddrs:         func() []string { return []string{"192.168.1.20"} },
		relayRootCAs:     pool,
	}
	ctrl := newPairingController(deps)
	enabled := true
	password := "correct-horse-battery"
	lanPort := 19445
	if _, err := ctrl.configureLAN(&enabled, &password, &lanPort); err != nil {
		t.Fatalf("configureLAN: %v", err)
	}
	configured, err := ctrl.configureRelay(relayServer.URL, "relay-key")
	if err != nil {
		t.Fatalf("configureRelay: %v", err)
	}
	started, err := ctrl.Start(8787)
	if err != nil {
		t.Fatalf("Start TS+LAN+relay: %v", err)
	}
	initial := decodePairingPayload(t, started.Payload)
	if initial.Version != 3 || initial.Routes.Tailscale != "100.64.0.1:8787" ||
		len(initial.Routes.LAN) != 1 || initial.Routes.LAN[0] != "192.168.1.20:19445" || initial.Routes.Relay != "" {
		t.Fatalf("initial routes mismatch: %+v", initial)
	}
	connected := waitPairingSnapshot(t, ctrl, 5*time.Second, func(s pairingSnapshot) bool {
		if !s.RelayConnected || s.Payload == "" {
			return false
		}
		var parsed struct {
			Routes struct {
				Relay string `json:"r"`
			} `json:"routes"`
		}
		return json.Unmarshal([]byte(s.Payload), &parsed) == nil && parsed.Routes.Relay != ""
	})
	wantRelay := strings.TrimRight(relayServer.URL, "/") + "/r/" + configured.RelayID
	full := decodePairingPayload(t, connected.Payload)
	if full.Code != initial.Code || full.Routes.Tailscale != "100.64.0.1:8787" ||
		full.Routes.Relay != wantRelay || len(full.Routes.LAN) != 1 || full.Fingerprint == "" {
		t.Fatalf("synced routes mismatch: codePreserved=%v relay=%q fpLen=%d", full.Code == initial.Code, full.Routes.Relay, len(full.Fingerprint))
	}
	client := newPairTLSHTTPClient(t, ln.lanListener(t).Addr().String(), connected.RelayFingerprint)
	base := "https://" + ln.lanListener(t).Addr().String()
	token := postPairingCodeTLS(t, client, base, full.Code)
	if snap := ctrl.Snapshot(); snap.PairedDevices != 1 {
		t.Fatalf("paired devices = %d, want 1", snap.PairedDevices)
	}
	ctrl.mu.Lock()
	valid := ctrl.pairing != nil && ctrl.pairing.ValidSession(token)
	ctrl.mu.Unlock()
	if !valid {
		t.Fatal("shared QR code did not produce a valid session over LAN")
	}
	ctrl.Shutdown()
}

func TestPairingQRWithoutPassword(t *testing.T) {
	ln := &pairTLSListener{}
	c := newPairingController(pairingDeps{enabled: true, backend: fakePairingBackend{}, sessionFile: filepath.Join(t.TempDir(), "phone.json"), listen: ln.listen, lanAddrs: func() []string { return []string{"192.168.1.20"} }})
	defer c.Shutdown()
	enabled := true
	if _, err := c.configureLAN(&enabled, nil, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := c.Start(8787)
	if err != nil || !snap.LanRunning || snap.LanPasswordSet || snap.Payload == "" {
		t.Fatalf("QR-only LAN failed: %v", err)
	}
	addr := ln.lanListener(t).Addr().String()
	client := newPairTLSHTTPClient(t, addr, c.direct.Get().TLSFingerprint)
	postPairingCodeTLS(t, client, "https://"+addr, snap.Code)
}

func TestPairingFirstSetupLANAndLaterTailscale(t *testing.T) {
	ln := &pairTLSListener{}
	ts := &fakePairingTailscale{}
	c := newPairingController(pairingDeps{
		enabled: true, backend: fakePairingBackend{}, sessionFile: filepath.Join(t.TempDir(), "phone.json"),
		listen: ln.listen, tailscale: ts, lanAddrs: func() []string { return []string{"192.168.1.20"} },
	})
	defer c.Shutdown()
	initial, err := c.start(8787, true)
	if err != nil || initial.Endpoint != "" || !initial.LanRunning || initial.Code == "" {
		t.Fatalf("first setup: %v", err)
	}
	ts.setStatus(testTailscaleStatus())
	refreshed, err := c.Refresh()
	if err != nil || refreshed.Endpoint == "" || !refreshed.LanRunning || refreshed.Code == initial.Code {
		t.Fatalf("refresh after Tailscale start: %v", err)
	}
	off := false
	if _, err := c.configureLAN(&off, nil, nil); err != nil {
		t.Fatal(err)
	}
	next, err := c.start(8787, true)
	if err != nil || next.LanRunning || next.LanEnabled {
		t.Fatal("LAN opt-out lost")
	}
}

func TestPairingRelayReportsRejectedRegistration(t *testing.T) {
	server := httptest.NewTLSServer(relay.NewServer("test-key"))
	defer server.Close()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	c := newPairingController(pairingDeps{enabled: true, sessionFile: filepath.Join(t.TempDir(), "phone.json"), backend: fakePairingBackend{}, relayRootCAs: pool})
	defer c.Shutdown()
	if _, err := c.configureRelay(server.URL, "wrong-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Start(8787); err != nil {
		t.Fatal(err)
	}
	snap := waitPairingSnapshot(t, c, 2*time.Second, func(s pairingSnapshot) bool { return s.RelayError == "unauthorized" })
	if snap.RelayConnected || snap.Payload != "" {
		t.Fatal("rejected relay must not offer an invite")
	}
	if _, err := c.configureRelay(server.URL, "test-key"); err != nil {
		t.Fatal(err)
	}
	waitPairingSnapshot(t, c, 3*time.Second, func(s pairingSnapshot) bool { return s.RelayConnected && s.RelayError == "" && s.Payload != "" })
}

func TestPairingLANPortConflict(t *testing.T) {
	ln := &pairTLSListener{}
	attempts := 0
	c := newPairingController(pairingDeps{
		enabled: true, backend: fakePairingBackend{}, sessionFile: filepath.Join(t.TempDir(), "phone.json"),
		lanAddrs: func() []string { return []string{"192.168.1.20"} },
		listen: func(network, address string) (net.Listener, error) {
			attempts++
			if address == "0.0.0.0:8788" {
				return nil, &net.OpError{Op: "listen", Net: network, Err: syscall.EADDRINUSE}
			}
			return ln.listen(network, address)
		},
	})
	defer c.Shutdown()
	snap, err := c.start(8787, true)
	if err != nil || !snap.LanRunning || snap.LanPort != 8789 || attempts != 2 || c.direct.Get().TLSPort != 8789 || !strings.Contains(snap.Payload, "192.168.1.20:8789") {
		t.Fatalf("auto port: running=%v port=%d attempts=%d err=%v", snap.LanRunning, snap.LanPort, attempts, err)
	}
	addr := ln.lanListener(t).Addr().String()
	postPairingCodeTLS(t, newPairTLSHTTPClient(t, addr, c.direct.Get().TLSFingerprint), "https://"+addr, snap.Code)
	fixed := 8788
	snap, err = c.configureLAN(nil, nil, &fixed)
	if err != nil || snap.LanRunning || snap.LanError != "lan port in use" || attempts != 3 {
		t.Fatalf("fixed port: running=%v attempts=%d reason=%q err=%v", snap.LanRunning, attempts, snap.LanError, err)
	}
}
