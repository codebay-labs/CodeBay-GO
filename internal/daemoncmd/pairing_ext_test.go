package daemoncmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestPairingLANAndRelayConfigPersistPrivately(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	deps := pairingDeps{
		sessionFile:      filepath.Join(dir, "phone-pairing.json"),
		enabled:          true,
		tailscale:        &fakePairingTailscale{},
		backend:          fakePairingBackend{},
		now:              func() time.Time { return now },
		ttl:              120 * time.Second,
		upstreamTimeout:  time.Second,
		tailscaleTimeout: time.Second,
	}
	ctrl := newPairingController(deps)
	enabled := true
	password := "correct-horse-battery"
	snap, err := ctrl.configureLAN(&enabled, &password, nil)
	if err != nil {
		t.Fatalf("configureLAN: %v", err)
	}
	if !snap.LanEnabled || !snap.LanPasswordSet || snap.LanRunning || snap.LanPort != 0 {
		t.Fatalf("unexpected LAN snapshot: enabled=%v set=%v running=%v port=%d",
			snap.LanEnabled, snap.LanPasswordSet, snap.LanRunning, snap.LanPort)
	}
	lanData, err := os.ReadFile(filepath.Join(dir, lanConfigName))
	if err != nil {
		t.Fatalf("read LAN config: %v", err)
	}
	if strings.Contains(string(lanData), password) || !strings.Contains(string(lanData), "pbkdf2-sha256$") {
		t.Fatal("LAN config must store only the salted verifier")
	}
	info, err := os.Stat(filepath.Join(dir, lanConfigName))
	if err != nil {
		t.Fatalf("stat LAN config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("LAN config mode = %v", info.Mode().Perm())
	}
	for _, bad := range []string{
		"http://relay.example.com",
		"https://user@relay.example.com",
		"https://relay.example.com?x=1",
		"https://relay.example.com#frag",
		"https://relay.example.com/prefix",
	} {
		if _, err := ctrl.configureRelay(bad, "relay-key"); protocolErrorCode(err) != protocol.CodeInvalidParams {
			t.Fatalf("invalid relay URL %q error = %v", bad, err)
		}
	}
	snap, err = ctrl.configureRelay("https://relay.example.com", "relay-key")
	if err != nil {
		t.Fatalf("configureRelay: %v", err)
	}
	if snap.RelayURL != "https://relay.example.com" || len(snap.RelayID) != 24 || snap.RelayConnected {
		t.Fatalf("unexpected relay snapshot: url=%q id=%q connected=%v", snap.RelayURL, snap.RelayID, snap.RelayConnected)
	}
	if len(snap.RelayFingerprint) != 64 {
		t.Fatalf("relay fingerprint = %q, want 64 hex characters", snap.RelayFingerprint)
	}
	if _, err := os.Stat(filepath.Join(dir, tlsConfigName)); err != nil {
		t.Fatalf("pairing TLS config missing: %v", err)
	}
	relayData, err := os.ReadFile(filepath.Join(dir, relayConfigName))
	if err != nil {
		t.Fatalf("read relay config: %v", err)
	}
	if !strings.Contains(string(relayData), "https://relay.example.com") {
		t.Fatalf("relay config missing URL: %s", relayData)
	}
	relayInfo, err := os.Stat(filepath.Join(dir, relayConfigName))
	if err != nil {
		t.Fatalf("stat relay config: %v", err)
	}
	if relayInfo.Mode().Perm() != 0o600 {
		t.Fatalf("relay config mode = %v", relayInfo.Mode().Perm())
	}

	restored := newPairingController(deps)
	after := restored.Snapshot()
	if !after.LanEnabled || !after.LanPasswordSet || after.RelayURL != "https://relay.example.com" || after.RelayID != snap.RelayID {
		t.Fatalf("extension config not restored: %+v", after)
	}
}

func protocolErrorCode(err error) string {
	if pe, ok := err.(*protocol.Error); ok {
		return pe.Code
	}
	return ""
}
