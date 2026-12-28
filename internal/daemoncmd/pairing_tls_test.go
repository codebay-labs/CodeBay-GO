package daemoncmd

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

type pairTLSListener struct {
	mu  sync.Mutex
	lan net.Listener
}

func (f *pairTLSListener) listen(network, address string) (net.Listener, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(address, "0.0.0.0:") {
		f.mu.Lock()
		f.lan = ln
		f.mu.Unlock()
	}
	return ln, nil
}

func (f *pairTLSListener) lanListener(t *testing.T) net.Listener {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lan == nil {
		t.Fatal("LAN listener was not created")
	}
	return f.lan
}

func pairingTLSControllerDeps(dir string, now time.Time, ln *pairTLSListener) pairingDeps {
	return pairingDeps{
		sessionFile:      filepath.Join(dir, "phone-pairing.json"),
		enabled:          true,
		listen:           ln.listen,
		tailscale:        &fakePairingTailscale{status: testTailscaleStatus()},
		backend:          fakePairingBackend{},
		now:              func() time.Time { return now },
		ttl:              120 * time.Second,
		upstreamTimeout:  2 * time.Second,
		tailscaleTimeout: time.Second,
	}
}

func readPairingTLSFile(t *testing.T, dir string) (pairingTLSFile, os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, tlsConfigName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read TLS file: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat TLS file: %v", err)
	}
	var stored pairingTLSFile
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatalf("decode TLS file: %v", err)
	}
	return stored, info.Mode().Perm()
}

func TestPairingTLSCertificatePersistsAndRegenerates(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	enabled := true
	password := "correct-horse-battery"
	port := 19443

	firstLN := &pairTLSListener{}
	first := newPairingController(pairingTLSControllerDeps(dir, now, firstLN))
	if _, err := first.configureLAN(&enabled, &password, &port); err != nil {
		t.Fatalf("configureLAN: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, tlsConfigName)); !os.IsNotExist(err) {
		t.Fatalf("TLS file should not exist before LAN start: %v", err)
	}
	if _, err := first.Start(8787); err != nil {
		t.Fatalf("Start: %v", err)
	}
	info := first.direct.Get()
	if !info.Direct || info.TLSPort != port || len(info.TLSFingerprint) != 64 {
		t.Fatalf("direct info after start: direct=%v port=%d fp_len=%d", info.Direct, info.TLSPort, len(info.TLSFingerprint))
	}
	stored, mode := readPairingTLSFile(t, dir)
	if mode != 0o600 {
		t.Fatalf("TLS file mode = %v, want 0600", mode)
	}
	if !strings.Contains(stored.CertPEM, "BEGIN CERTIFICATE") || !strings.Contains(stored.KeyPEM, "BEGIN EC PRIVATE KEY") {
		t.Fatal("TLS file missing certificate or private key PEM")
	}
	material, err := loadPairingTLSMaterial(stored, now)
	if err != nil {
		t.Fatalf("persisted TLS material invalid: %v", err)
	}
	if material.fingerprint != info.TLSFingerprint {
		t.Fatal("direct fingerprint does not match persisted certificate")
	}
	cert := material.certificate.Leaf
	if cert == nil || cert.Subject.CommonName != "CodeBay Go" {
		t.Fatal("certificate CN is not CodeBay Go")
	}
	if !containsString(cert.DNSNames, "localhost") || len(cert.IPAddresses) != 1 || !cert.IPAddresses[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Fatal("certificate SANs do not include localhost and 127.0.0.1")
	}
	if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatal("certificate is not restricted to ServerAuth")
	}
	if !cert.NotAfter.After(now.AddDate(9, 11, 0)) || !cert.NotAfter.Before(now.AddDate(10, 0, 2)) {
		t.Fatalf("certificate validity is not about ten years (notAfter=%s)", cert.NotAfter.Format(time.RFC3339))
	}
	ecKey, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if cert.PublicKeyAlgorithm != x509.ECDSA || !ok || ecKey.Curve.Params().BitSize != 256 {
		t.Fatal("certificate key is not ECDSA P-256")
	}
	firstRef := info.TLSFingerprint
	first.Shutdown()

	// A restarted controller reuses the same persisted certificate.
	secondLN := &pairTLSListener{}
	second := newPairingController(pairingTLSControllerDeps(dir, now, secondLN))
	if _, err := second.Start(8787); err != nil {
		t.Fatalf("second Start: %v", err)
	}
	if got := second.direct.Get().TLSFingerprint; got != firstRef {
		t.Fatal("restart did not reuse the persisted certificate fingerprint")
	}
	storedAgain, mode := readPairingTLSFile(t, dir)
	if mode != 0o600 || storedAgain.CertPEM != stored.CertPEM || storedAgain.KeyPEM != stored.KeyPEM {
		t.Fatal("restart rewrote the persisted TLS material")
	}
	second.Shutdown()

	// Corrupt JSON is regenerated and overwritten with a private file.
	corruptPath := filepath.Join(dir, tlsConfigName)
	if err := os.WriteFile(corruptPath, []byte("{not-json"), 0o644); err != nil {
		t.Fatalf("write corrupt TLS file: %v", err)
	}
	corruptCtrl := newPairingController(pairingTLSControllerDeps(dir, now, &pairTLSListener{}))
	corruptMaterial, err := corruptCtrl.ensurePairingTLS()
	if err != nil {
		t.Fatalf("ensure from corrupt: %v", err)
	}
	if corruptMaterial.fingerprint == firstRef {
		t.Fatal("corrupt TLS file was not regenerated")
	}
	corruptStored, corruptMode := readPairingTLSFile(t, dir)
	if corruptMode != 0o600 {
		t.Fatalf("regenerated corrupt TLS file mode = %v, want 0600", corruptMode)
	}
	if _, err := loadPairingTLSMaterial(corruptStored, now); err != nil {
		t.Fatalf("regenerated corrupt TLS material invalid: %v", err)
	}

	// A certificate/private-key mismatch is regenerated.
	matA, storedA, err := generatePairingTLS(now)
	if err != nil {
		t.Fatalf("generate A: %v", err)
	}
	matB, storedB, err := generatePairingTLS(now)
	if err != nil {
		t.Fatalf("generate B: %v", err)
	}
	if err := writePrivateJSON(corruptPath, pairingTLSFile{CertPEM: storedA.CertPEM, KeyPEM: storedB.KeyPEM}); err != nil {
		t.Fatalf("write mismatched TLS file: %v", err)
	}
	mismatchCtrl := newPairingController(pairingTLSControllerDeps(dir, now, &pairTLSListener{}))
	mismatchMaterial, err := mismatchCtrl.ensurePairingTLS()
	if err != nil {
		t.Fatalf("ensure from mismatch: %v", err)
	}
	if mismatchMaterial.fingerprint == matA.fingerprint || mismatchMaterial.fingerprint == matB.fingerprint {
		t.Fatal("mismatched TLS material was not regenerated")
	}
	mismatchStored, _ := readPairingTLSFile(t, dir)
	if _, err := loadPairingTLSMaterial(mismatchStored, now); err != nil {
		t.Fatalf("regenerated mismatch TLS material invalid: %v", err)
	}

	// An expired persisted certificate is regenerated.
	_, expiredStored, err := generatePairingTLS(now.AddDate(-11, 0, 0))
	if err != nil {
		t.Fatalf("generate expired: %v", err)
	}
	if err := writePrivateJSON(corruptPath, expiredStored); err != nil {
		t.Fatalf("write expired TLS file: %v", err)
	}
	expiredCtrl := newPairingController(pairingTLSControllerDeps(dir, now, &pairTLSListener{}))
	expiredMaterial, err := expiredCtrl.ensurePairingTLS()
	if err != nil {
		t.Fatalf("ensure from expired: %v", err)
	}
	if expiredMaterial.fingerprint == mismatchMaterial.fingerprint {
		t.Fatal("expired TLS file was not regenerated")
	}
	expiredReloaded, _ := readPairingTLSFile(t, dir)
	reloaded, err := loadPairingTLSMaterial(expiredReloaded, now)
	if err != nil || !reloaded.certificate.Leaf.NotAfter.After(now) {
		t.Fatalf("regenerated expired TLS material invalid: %v", err)
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestPairingTLSLANHandshakeDirectAndMDNS(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	enabled := true
	password := "correct-horse-battery"
	port := 19443
	ln := &pairTLSListener{}
	ctrl := newPairingController(pairingTLSControllerDeps(dir, now, ln))
	if _, err := ctrl.configureLAN(&enabled, &password, &port); err != nil {
		t.Fatalf("configureLAN: %v", err)
	}
	snap, err := ctrl.Start(8787)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer ctrl.Shutdown()
	if !snap.Running || !snap.LanRunning || snap.LanPort != port || snap.Code == "" {
		t.Fatalf("start snapshot running=%v lanRunning=%v lanPort=%d codeLen=%d", snap.Running, snap.LanRunning, snap.LanPort, len(snap.Code))
	}
	qr := decodePairingPayload(t, snap.Payload)
	if snap.Code != qr.Code {
		t.Fatal("snapshot code does not match payload code")
	}
	snapJSON, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal active snapshot: %v", err)
	}
	var activeRaw map[string]any
	if err := json.Unmarshal(snapJSON, &activeRaw); err != nil {
		t.Fatalf("decode active snapshot JSON: %v", err)
	}
	if activeRaw["code"] != qr.Code {
		t.Fatal("active snapshot JSON missing code")
	}
	direct := ctrl.direct.Get()
	if direct.V != 1 || direct.ID != snap.RelayID || !direct.Direct || direct.TLSPort != port || len(direct.TLSFingerprint) != 64 {
		t.Fatalf("direct info: v=%d id_len=%d direct=%v port=%d fp_len=%d", direct.V, len(direct.ID), direct.Direct, direct.TLSPort, len(direct.TLSFingerprint))
	}
	if direct.TLSFingerprint != strings.ToLower(direct.TLSFingerprint) {
		t.Fatal("fingerprint is not lowercase hex")
	}
	if _, err := hex.DecodeString(direct.TLSFingerprint); err != nil {
		t.Fatal("fingerprint is not hex")
	}

	// mDNS advertises the TLS port and certificate fingerprint.
	ctrl.mu.Lock()
	adv := ctrl.lanRun.mdns
	relayID := ctrl.relay.ID
	ctrl.mu.Unlock()
	if adv == nil {
		t.Fatal("LAN mDNS advertiser was not created")
	}
	txt, srvPort, err := parseMDNSTXSAndSRV(adv.Response(120))
	if err != nil {
		t.Fatalf("parse mDNS response: %v", err)
	}
	if srvPort != uint16(port) {
		t.Fatalf("mDNS SRV port = %d, want %d", srvPort, port)
	}
	if txt["v"] != "1" || txt["id"] != relayID || txt["fp"] != direct.TLSFingerprint || txt["name"] != "CodeBay Go" {
		t.Fatalf("mDNS TXT keys/values mismatch: v=%q idMatch=%v fpMatch=%v name=%q",
			txt["v"], txt["id"] == relayID, txt["fp"] == direct.TLSFingerprint, txt["name"])
	}

	lanAddr := ln.lanListener(t).Addr().String()
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	conn, err := tls.DialWithDialer(dialer, "tcp4", lanAddr, &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
		ServerName:         "localhost",
	})
	if err != nil {
		t.Fatalf("TLS dial: %v", err)
	}
	state := conn.ConnectionState()
	if state.Version < tls.VersionTLS12 {
		_ = conn.Close()
		t.Fatalf("TLS version = %#x, want >= 1.2", state.Version)
	}
	if len(state.PeerCertificates) != 1 {
		_ = conn.Close()
		t.Fatal("expected one server certificate")
	}
	cert := state.PeerCertificates[0]
	der, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		_ = conn.Close()
		t.Fatalf("marshal public key: %v", err)
	}
	sum := sha256.Sum256(der)
	fp := hex.EncodeToString(sum[:])
	if fp != direct.TLSFingerprint {
		_ = conn.Close()
		t.Fatalf("handshake fingerprint mismatch: got_len=%d want_len=%d", len(fp), len(direct.TLSFingerprint))
	}
	if cert.Subject.CommonName != "CodeBay Go" {
		_ = conn.Close()
		t.Fatalf("TLS certificate CN = %q", cert.Subject.CommonName)
	}
	_ = conn.Close()

	client := newPairTLSHTTPClient(t, lanAddr, direct.TLSFingerprint)
	base := "https://127.0.0.1:19443"
	resp, err := client.Get(base + "/v1/direct")
	if err != nil {
		t.Fatalf("unauthorized direct request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized direct status = %d", resp.StatusCode)
	}

	pairResp, err := client.Post(base+"/v1/lan/pair", "application/json", strings.NewReader(`{"password":"`+password+`"}`))
	if err != nil {
		t.Fatalf("LAN pair request: %v", err)
	}
	defer pairResp.Body.Close()
	if pairResp.StatusCode != http.StatusOK {
		t.Fatalf("LAN pair status = %d", pairResp.StatusCode)
	}
	var pairBody struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(pairResp.Body).Decode(&pairBody); err != nil || pairBody.Token == "" {
		t.Fatalf("decode LAN pair token: %v", err)
	}

	req, err := http.NewRequest(http.MethodGet, base+"/v1/direct", nil)
	if err != nil {
		t.Fatalf("new direct request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+pairBody.Token)
	directResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("direct request: %v", err)
	}
	defer directResp.Body.Close()
	if directResp.StatusCode != http.StatusOK {
		t.Fatalf("direct status = %d", directResp.StatusCode)
	}
	if directResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("direct Cache-Control = %q", directResp.Header.Get("Cache-Control"))
	}
	body, err := io.ReadAll(directResp.Body)
	if err != nil {
		t.Fatalf("read direct body: %v", err)
	}
	if strings.Contains(string(body), password) || strings.Contains(string(body), pairBody.Token) {
		t.Fatal("direct response leaked credentials")
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode direct body: %v", err)
	}
	if len(raw) != 5 || raw["v"] != float64(1) || raw["id"] != snap.RelayID || raw["direct"] != true ||
		raw["tls_port"] != float64(port) || raw["tls_fingerprint"] != direct.TLSFingerprint {
		t.Fatalf("direct body mismatch: fields=%d direct=%v port=%v idMatch=%v fpMatch=%v",
			len(raw), raw["direct"], raw["tls_port"], raw["id"] == snap.RelayID, raw["tls_fingerprint"] == direct.TLSFingerprint)
	}

	// The primary server (relay/Tailscale listener) exposes the same directory.
	ctrl.mu.Lock()
	mainHandler := ctrl.run.handler
	ctrl.mu.Unlock()
	mainReq := httptest.NewRequest(http.MethodGet, "/v1/direct", nil)
	mainReq.RemoteAddr = "203.0.113.7:443"
	mainReq.Header.Set("Authorization", "Bearer "+pairBody.Token)
	mainReq = mainReq.WithContext(relay.WithTrustedPeer(mainReq.Context(), "203.0.113.7"))
	mainRec := httptest.NewRecorder()
	mainHandler.ServeHTTP(mainRec, mainReq)
	if mainRec.Code != http.StatusOK {
		t.Fatalf("primary server direct status = %d", mainRec.Code)
	}
	var mainInfo chatbridge.DirectInfo
	if err := json.Unmarshal(mainRec.Body.Bytes(), &mainInfo); err != nil {
		t.Fatalf("decode primary direct response: %v", err)
	}
	if mainInfo.ID != snap.RelayID || !mainInfo.Direct || mainInfo.TLSPort != port || mainInfo.TLSFingerprint != direct.TLSFingerprint {
		t.Fatalf("primary direct mismatch: idMatch=%v direct=%v port=%d fpMatch=%v",
			mainInfo.ID == snap.RelayID, mainInfo.Direct, mainInfo.TLSPort, mainInfo.TLSFingerprint == direct.TLSFingerprint)
	}

	// Stopping LAN flips direct:false, clears TLS fields, and keeps the ID.
	disabled := false
	stopped, err := ctrl.configureLAN(&disabled, nil, nil)
	if err != nil {
		t.Fatalf("disable LAN: %v", err)
	}
	if stopped.LanRunning || stopped.RelayID != snap.RelayID {
		t.Fatalf("disabled snapshot lanRunning=%v relayIDMatch=%v", stopped.LanRunning, stopped.RelayID == snap.RelayID)
	}

	off := ctrl.direct.Get()
	if off.V != 1 || off.ID != snap.RelayID || off.Direct || off.TLSPort != 0 || off.TLSFingerprint != "" {
		t.Fatalf("direct info after stop: v=%d idMatch=%v direct=%v port=%d fp_len=%d",
			off.V, off.ID == snap.RelayID, off.Direct, off.TLSPort, len(off.TLSFingerprint))
	}
	if _, err := tls.DialWithDialer(dialer, "tcp4", lanAddr, &tls.Config{InsecureSkipVerify: true}); err == nil {
		t.Fatal("TLS listener still accepted connections after LAN stop")
	}
	ended := ctrl.Stop()
	if ended.Code != "" || ended.Payload != "" {
		t.Fatalf("inactive snapshot retained one-time material: codeLen=%d payloadLen=%d", len(ended.Code), len(ended.Payload))
	}
	endedJSON, err := json.Marshal(ended)
	if err != nil {
		t.Fatalf("marshal ended snapshot: %v", err)
	}
	var endedRaw map[string]any
	if err := json.Unmarshal(endedJSON, &endedRaw); err != nil {
		t.Fatalf("decode ended snapshot JSON: %v", err)
	}
	if _, present := endedRaw["code"]; present {
		t.Fatal("inactive snapshot JSON must omit code")
	}
	ctrl.Shutdown()
	if final := ctrl.direct.Get(); final.Direct || final.TLSFingerprint != "" || final.ID != snap.RelayID {
		t.Fatalf("direct info after shutdown: direct=%v fp_len=%d idMatch=%v", final.Direct, len(final.TLSFingerprint), final.ID == snap.RelayID)
	}
}

func newPairTLSHTTPClient(t *testing.T, target, wantFingerprint string) *http.Client {
	t.Helper()
	tlsCfg := &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
		ServerName:         "localhost",
	}
	tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return errors.New("missing server certificate")
		}
		cert, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return err
		}
		fp, err := pairingCertFingerprint(cert)
		if err != nil {
			return err
		}
		if fp != wantFingerprint {
			return errors.New("certificate fingerprint mismatch")
		}
		return nil
	}
	transport := &http.Transport{
		TLSClientConfig: tlsCfg,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp4", target)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func parseMDNSTXSAndSRV(pkt []byte) (map[string]string, uint16, error) {
	if len(pkt) < 12 {
		return nil, 0, io.ErrUnexpectedEOF
	}
	count := int(binary.BigEndian.Uint16(pkt[6:8]))
	pos := 12
	txt := map[string]string{}
	var port uint16
	skipName := func(pos int) (int, error) {
		for {
			if pos >= len(pkt) {
				return 0, io.ErrUnexpectedEOF
			}
			n := int(pkt[pos])
			pos++
			if n == 0 {
				return pos, nil
			}
			if pos+n > len(pkt) {
				return 0, io.ErrUnexpectedEOF
			}
			pos += n
		}
	}
	for i := 0; i < count; i++ {
		var err error
		pos, err = skipName(pos)
		if err != nil {
			return nil, 0, err
		}
		if pos+10 > len(pkt) {
			return nil, 0, io.ErrUnexpectedEOF
		}
		typ := binary.BigEndian.Uint16(pkt[pos : pos+2])
		rdlen := int(binary.BigEndian.Uint16(pkt[pos+8 : pos+10]))
		pos += 10
		if pos+rdlen > len(pkt) {
			return nil, 0, io.ErrUnexpectedEOF
		}
		data := pkt[pos : pos+rdlen]
		pos += rdlen
		switch typ {
		case 16:
			for p := 0; p < len(data); {
				n := int(data[p])
				p++
				if p+n > len(data) {
					return nil, 0, io.ErrUnexpectedEOF
				}
				if k, v, ok := strings.Cut(string(data[p:p+n]), "="); ok {
					txt[k] = v
				}
				p += n
			}
		case 33:
			if len(data) < 8 {
				return nil, 0, io.ErrUnexpectedEOF
			}
			port = binary.BigEndian.Uint16(data[len(data)-2:])
		}
	}
	return txt, port, nil
}
