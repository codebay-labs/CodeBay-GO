package chatbridge

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPairingPrivateStore(t *testing.T) {
	cfg := PairingConfig{SessionFile: filepath.Join(t.TempDir(), "devices.json"), Endpoint: "100.64.0.1:8787", MaxSessions: 2}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	issue := func() string {
		payload, err := p.Refresh()
		if err != nil {
			t.Fatal(err)
		}
		_, code := decodePairPayload(t, payload)
		token, ok, err := p.ConsumePairCode(code)
		if !ok || err != nil {
			t.Fatal("pairing failed")
		}
		raw, err := os.ReadFile(cfg.SessionFile)
		if err != nil || bytes.Contains(raw, []byte(token)) || bytes.Contains(raw, []byte(code)) {
			t.Fatal("credential storage")
		}
		return token
	}
	first, second := issue(), issue()
	restore := func() {
		t.Helper()
		p, err = RestorePairing(cfg)
		if err != nil || p == nil {
			t.Fatalf("restore: %v", err)
		}
	}
	restore()
	third := issue()
	restore()
	if p.ValidSession(first) || !p.ValidSession(second) || !p.ValidSession(third) {
		t.Fatal("wrong eviction order")
	}
	if ok, err := p.unpairToken(second); err != nil || !ok {
		t.Fatal("phone unpair")
	}
	restore()
	if p.ValidSession(second) || !p.ValidSession(third) {
		t.Fatal("wrong restored session")
	}
	if !p.Unpair(p.Snapshot().Devices[0].ID) {
		t.Fatal("desktop unpair")
	}
	if p, err := RestorePairing(cfg); err != nil || p != nil {
		t.Fatal("last revocation lost")
	}
}

func TestPairingStoreFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787"}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, code := decodePairPayload(t, payload)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if token, ok, err := p.ConsumePairCode(code); err == nil || ok || token != "" || p.Snapshot().PairedDevices != 0 {
		t.Fatal("issued unpersisted token")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	token, ok, err := p.ConsumePairCode(code)
	if err != nil || !ok {
		t.Fatal("retry failed")
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("unsafe mode")
		}
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := RestorePairing(cfg); err == nil {
			t.Fatal("accepted public file")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestorePairing(cfg); err == nil {
		t.Fatal("accepted damaged file")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "block"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.unpairToken(token); err == nil || ok || !p.ValidSession(token) {
		t.Fatal("reported unsuccessful revoke as durable")
	}
}

func TestPairingRotationPersistsAndRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", MaxSessions: 1}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, code := decodePairPayload(t, payload)
	first, ok, err := p.ConsumePairCodeWithPrevious(code, "100.64.0.10", "")
	if err != nil || !ok {
		t.Fatalf("first pair ok=%v err=%v", ok, err)
	}
	firstDevice := p.Snapshot().Devices[0]
	payload, err = p.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, code = decodePairPayload(t, payload)
	rotated, ok, err := p.ConsumePairCodeWithPrevious(code, "100.64.0.20", first)
	if err != nil || !ok {
		t.Fatalf("rotate ok=%v err=%v", ok, err)
	}
	if !p.ValidSession(first) {
		t.Fatal("rotation invalidated old token before phone committed pending token")
	}
	if devices := p.Snapshot().Devices; len(devices) != 1 ||
		devices[0].ID != firstDevice.ID || devices[0].Peer != "100.64.0.20" ||
		!devices[0].PairedAt.Equal(firstDevice.PairedAt) {
		t.Fatalf("rotated devices = %+v", devices)
	}
	restored, err := RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("restore: %v", err)
	}
	if !restored.ValidSession(first) || !restored.ValidSession(rotated) || restored.ValidSession(first) {
		t.Fatal("pending rotation did not survive restart and promote atomically")
	}
	if devices := restored.Snapshot().Devices; len(devices) != 1 || devices[0].ID != firstDevice.ID {
		t.Fatalf("restored devices = %+v", devices)
	}
	restored, err = RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("restore after promotion: %v", err)
	}
	if restored.ValidSession(first) || !restored.ValidSession(rotated) {
		t.Fatal("promotion did not persist old-token revocation")
	}

	// Failed persistence must keep the old token and leave the pair code usable.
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
	payload, err = restored.Refresh()
	if err != nil {
		t.Fatal(err)
	}
	_, failedCode := decodePairPayload(t, payload)
	token, ok, err := restored.ConsumePairCodeWithPrevious(failedCode, "100.64.0.30", rotated)
	if err == nil || ok || token != "" {
		t.Fatalf("rotation on store failure token=%q ok=%v err=%v", token, ok, err)
	}
	if !restored.ValidSession(rotated) || !restored.CheckPairCode(failedCode) {
		t.Fatal("failed rotation dropped old token or code")
	}
	if devices := restored.Snapshot().Devices; len(devices) != 1 || devices[0].ID != firstDevice.ID || devices[0].Peer != "100.64.0.20" {
		t.Fatalf("failed rotation mutated devices = %+v", devices)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	token, ok, err = restored.ConsumePairCodeWithPrevious(failedCode, "100.64.0.30", rotated)
	if err != nil || !ok || !restored.ValidSession(rotated) || !restored.ValidSession(token) || restored.ValidSession(rotated) {
		t.Fatalf("retry rotation ok=%v err=%v", ok, err)
	}
}

func TestPairingPromotionPersistsAndRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", MaxSessions: 1}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, err := p.IssueSession("100.64.0.10")
	if err != nil {
		t.Fatal(err)
	}
	id := p.Snapshot().Devices[0].ID
	rotated, err := p.IssueSessionWithPrevious("100.64.0.11", first)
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
	if ok, err := p.AuthenticateSession(rotated); err == nil || ok {
		t.Fatalf("promotion on store failure ok=%v err=%v", ok, err)
	}
	if ok, err := p.AuthenticateSession(first); err != nil || !ok {
		t.Fatalf("failed promotion revoked old token: ok=%v err=%v", ok, err)
	}
	if devices := p.Snapshot().Devices; len(devices) != 1 || devices[0].ID != id {
		t.Fatalf("failed promotion mutated devices = %+v", devices)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.AuthenticateSession(rotated); err != nil || !ok {
		t.Fatalf("promotion retry ok=%v err=%v", ok, err)
	}
	if p.ValidSession(first) {
		t.Fatal("old token still valid after promotion retry")
	}
	restored, err := RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("restore: %v", err)
	}
	if restored.ValidSession(first) || !restored.ValidSession(rotated) {
		t.Fatal("promotion retry did not persist")
	}
}

func TestSavedPendingRetryLoss(t *testing.T) {
	cfg := PairingConfig{SessionFile: filepath.Join(t.TempDir(), "devices.json"), Endpoint: "100.64.0.1:8787"}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(proof string) string {
		t.Helper()
		token, err := p.IssueSessionWithPrevious("peer", proof)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	first := issue("")
	id := p.Snapshot().Devices[0].ID
	saved := issue(first)
	// The phone saved the token but its first authenticated request never arrived.
	p.sessionFile = t.TempDir()
	if _, err := p.IssueSessionWithPrevious("peer", saved); err == nil || !p.ValidSession(first) {
		t.Fatal("failed rotation did not roll back")
	}
	p.sessionFile = cfg.SessionFile
	lost := issue(saved)
	p, err = RestorePairing(cfg)
	if err != nil || p == nil {
		t.Fatalf("restore: %v", err)
	}
	if !p.ValidSession(saved) || p.ValidSession(first) {
		t.Fatal("saved proof did not become active across restart")
	}
	retry := issue(saved)
	if p.ValidSession(lost) || !p.ValidSession(retry) || p.ValidSession(saved) {
		t.Fatal("unexpected authorization after retry")
	}
	if devices := p.Snapshot().Devices; len(devices) != 1 || devices[0].ID != id {
		t.Fatalf("device changed: %+v", devices)
	}
}
