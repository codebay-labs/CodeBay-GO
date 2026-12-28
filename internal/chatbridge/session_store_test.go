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
