package chatbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestRestorePairingBackfillsLegacyScopes(t *testing.T) {
	for _, version := range []int{1, 2} {
		path := filepath.Join(t.TempDir(), "phone-pairing.json")
		cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", MaxSessions: 4}
		seed, err := NewPairing(cfg)
		if err != nil {
			t.Fatal(err)
		}
		token, err := seed.IssueSession("100.64.0.10")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var file sessionFile
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
		// Strip per-device scopes to reproduce a legacy v1/v2 file.
		file.Version = version
		if version == 2 {
			file.Endpoint = ""
		}
		for i := range file.Sessions {
			file.Sessions[i].Device.Scopes = nil
			file.Sessions[i].Device.ScopeRev = 0
		}
		legacy, err := json.Marshal(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, legacy, 0600); err != nil {
			t.Fatal(err)
		}
		restored, err := RestorePairing(cfg)
		if err != nil || restored == nil {
			t.Fatalf("v%d legacy restore: pairing=%v err=%v", version, restored, err)
		}
		device, ok, err := restored.AuthenticateDevice(token)
		if err != nil || !ok {
			t.Fatalf("v%d legacy authenticate: ok=%v err=%v", version, ok, err)
		}
		if !reflect.DeepEqual(device.Scopes, protocol.DefaultMobileScopes()) {
			t.Fatalf("v%d legacy scopes = %v, want defaults", version, device.Scopes)
		}
		if device.ScopeRev != 1 {
			t.Fatalf("v%d legacy scope_rev = %d, want 1", version, device.ScopeRev)
		}
	}
}

func TestPairingRotationPreservesScopesAndRevision(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phone-pairing.json")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", MaxSessions: 2}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, err := p.IssueSession("100.64.0.10")
	if err != nil {
		t.Fatal(err)
	}
	device, ok, err := p.AuthenticateDevice(first)
	if err != nil || !ok {
		t.Fatalf("authenticate: ok=%v err=%v", ok, err)
	}
	wantScopes := []string{protocol.ScopeChatRead, protocol.ScopeChatSend, protocol.ScopeRuntimeControl}
	updated, err := p.SetDeviceScopes(device.ID, wantScopes)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ScopeRev != 2 {
		t.Fatalf("scope_rev = %d, want 2", updated.ScopeRev)
	}
	rotated, err := p.IssueSessionWithPrevious("100.64.0.20", first)
	if err != nil {
		t.Fatal(err)
	}
	// Pending token is committed atomically on first authenticated use.
	promoted, ok, err := p.AuthenticateDevice(rotated)
	if err != nil || !ok {
		t.Fatalf("promote rotated token: ok=%v err=%v", ok, err)
	}
	if promoted.ID != device.ID || promoted.Peer != "100.64.0.20" {
		t.Fatalf("rotation changed identity: %+v", promoted)
	}
	if !reflect.DeepEqual(promoted.Scopes, protocol.NormalizeScopes(wantScopes)) {
		t.Fatalf("rotated scopes = %v, want %v", promoted.Scopes, protocol.NormalizeScopes(wantScopes))
	}
	if promoted.ScopeRev != 2 {
		t.Fatalf("rotated scope_rev = %d, want 2", promoted.ScopeRev)
	}
	// Persisted form must carry the same scopes and revision.
	restored, err := RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("restore: %v", err)
	}
	reloaded, ok := restored.DeviceByID(device.ID)
	if !ok || reloaded.ScopeRev != 2 || !reflect.DeepEqual(reloaded.Scopes, protocol.NormalizeScopes(wantScopes)) {
		t.Fatalf("reloaded device = %+v ok=%v", reloaded, ok)
	}
}

func TestRestorePairingPreservesExplicitEmptyScopes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phone-pairing.json")
	cfg := PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787", MaxSessions: 2}
	p, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	token, err := p.IssueSession("100.64.0.10")
	if err != nil {
		t.Fatal(err)
	}
	device, ok, err := p.AuthenticateDevice(token)
	if err != nil || !ok {
		t.Fatalf("authenticate: ok=%v err=%v", ok, err)
	}
	cleared, err := p.SetDeviceScopes(device.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cleared.Scopes) != 0 || cleared.ScopeRev != 2 {
		t.Fatalf("cleared device = %+v, want empty scopes at rev 2", cleared)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted sessionFile
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted.Sessions) != 1 {
		t.Fatalf("persisted sessions = %d, want 1", len(persisted.Sessions))
	}
	if persisted.Sessions[0].Device.ScopeRev != 2 || len(persisted.Sessions[0].Device.Scopes) != 0 {
		t.Fatalf("persisted device = %+v, want rev 2 with omitted scopes", persisted.Sessions[0].Device)
	}

	restored, err := RestorePairing(cfg)
	if err != nil || restored == nil {
		t.Fatalf("restore: pairing=%v err=%v", restored, err)
	}
	reloaded, ok := restored.DeviceByID(device.ID)
	if !ok {
		t.Fatal("device missing after restore")
	}
	if len(reloaded.Scopes) != 0 {
		t.Fatalf("restored scopes = %v, want empty", reloaded.Scopes)
	}
	if reloaded.ScopeRev != 2 {
		t.Fatalf("restored scope_rev = %d, want 2", reloaded.ScopeRev)
	}
}

func TestSetDeviceScopesRejectsUnsafeScopesAndRevokes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phone-pairing.json")
	p, err := NewPairing(PairingConfig{SessionFile: path, Endpoint: "100.64.0.1:8787"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := p.IssueSession("100.64.0.10")
	if err != nil {
		t.Fatal(err)
	}
	device, _, _ := p.AuthenticateDevice(token)

	type revocation struct {
		id  string
		rev uint64
	}
	var revoked []revocation
	p.SetScopeRevokedHandler(func(id string, rev uint64) {
		revoked = append(revoked, revocation{id: id, rev: rev})
	})

	for _, bad := range [][]string{{protocol.ScopeLocalAdmin}, {protocol.ScopeChatRead, "root:everything"}} {
		if _, err := p.SetDeviceScopes(device.ID, bad); err == nil {
			t.Fatalf("SetDeviceScopes(%v) succeeded, want rejection", bad)
		}
	}
	unchanged, _ := p.DeviceByID(device.ID)
	if unchanged.ScopeRev != 1 || len(revoked) != 0 {
		t.Fatalf("rejected update mutated state: rev=%d revoked=%v", unchanged.ScopeRev, revoked)
	}

	// Duplicate/unsorted input is normalized and revision increments atomically.
	updated, err := p.SetDeviceScopes(device.ID, []string{
		protocol.ScopeQuotaRead, protocol.ScopeChatRead, protocol.ScopeChatRead,
		protocol.ScopeChatSend, protocol.ScopeChatSend,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ScopeRev != 2 {
		t.Fatalf("scope_rev = %d, want 2", updated.ScopeRev)
	}
	want := []string{protocol.ScopeChatRead, protocol.ScopeChatSend, protocol.ScopeQuotaRead}
	if !reflect.DeepEqual(updated.Scopes, want) {
		t.Fatalf("normalized scopes = %v, want %v", updated.Scopes, want)
	}
	if len(revoked) != 1 || revoked[0].id != device.ID || revoked[0].rev != 2 {
		t.Fatalf("revocation callback = %+v", revoked)
	}

	// Duplicate update still bumps the revision so live connections re-check.
	again, err := p.SetDeviceScopes(device.ID, want)
	if err != nil {
		t.Fatal(err)
	}
	if again.ScopeRev != 3 {
		t.Fatalf("scope_rev = %d, want 3", again.ScopeRev)
	}

	// Persistence failure rolls back memory and does not notify.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	before := len(revoked)
	if _, err := p.SetDeviceScopes(device.ID, []string{protocol.ScopeChatRead}); err == nil {
		t.Fatal("SetDeviceScopes succeeded despite persistence failure")
	}
	rolled, ok := p.DeviceByID(device.ID)
	if !ok || rolled.ScopeRev != 3 || !reflect.DeepEqual(rolled.Scopes, want) {
		t.Fatalf("rollback failed: %+v ok=%v", rolled, ok)
	}
	if len(revoked) != before {
		t.Fatalf("revocation fired on failed persist: %+v", revoked)
	}

	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	// Unpairing fires a revocation with revision 0.
	if ok := p.Unpair(device.ID); !ok {
		t.Fatal("Unpair returned false")
	}
	last := revoked[len(revoked)-1]
	if last.id != device.ID || last.rev != 0 {
		t.Fatalf("unpair revocation = %+v, want rev 0", last)
	}
	if _, ok := p.DeviceByID(device.ID); ok {
		t.Fatal("device still resolvable after unpair")
	}
}
