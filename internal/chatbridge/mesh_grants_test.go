package chatbridge

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestMeshGrantRotationRetirementFingerprint(t *testing.T) {
	p, _ := NewPairing(PairingConfig{Standalone: true})
	cfg := PairingConfig{Standalone: true, SessionFile: filepath.Join(t.TempDir(), "remote.json")}
	remote, err := NewPairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	local, err := remote.IssueSession("local-only")
	if err != nil {
		t.Fatal(err)
	}
	token, err := p.IssueSession("phone")
	if err != nil {
		t.Fatal(err)
	}
	derive := func(raw string, node int) string {
		digest := sha256.Sum256([]byte(raw))
		mac := hmac.New(sha256.New, digest[:])
		fmt.Fprintf(mac, "codebay-mesh-v1/workspace/%d", node)
		return hex.EncodeToString(mac.Sum(nil))
	}
	grants := p.MeshGrants("workspace", 2)
	if len(grants) != 1 {
		t.Fatal("missing grant")
	}
	if MeshGrantFingerprint(grants[0]) == grants[0].Digest {
		t.Fatal("fingerprint leaks verifier")
	}
	if err = remote.SetMeshGrants(grants); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := remote.AuthenticateDevice(derive(token, 3)); ok {
		t.Fatal("wrong node token accepted")
	}
	if _, ok, _ := remote.AuthenticateDevice(derive(token, 2)); !ok {
		t.Fatal("delegated grant missing")
	}
	rotated, err := p.IssueSessionWithPrevious("phone", token)
	if err != nil {
		t.Fatal(err)
	}
	pending := p.MeshGrants("workspace", 2)
	if MeshGrantFingerprint(pending[0]) != MeshGrantFingerprint(grants[0]) {
		t.Fatal("pending rotation invalidated held bearer")
	}
	if _, ok, _ := p.AuthenticateDevice(rotated); !ok {
		t.Fatal("pending token was not committed")
	}
	next := p.MeshGrants("workspace", 2)
	if next[0].Revision != grants[0].Revision || MeshGrantFingerprint(next[0]) == MeshGrantFingerprint(grants[0]) {
		t.Fatal("rotation not detected at unchanged scope revision")
	}
	if err = remote.PruneMeshGrants(map[string]string{next[0].ID: MeshGrantFingerprint(next[0])}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := remote.AuthenticateDevice(derive(token, 2)); ok {
		t.Fatal("old token still active after signed fingerprint")
	}
	if _, ok, _ := remote.AuthenticateDevice(local); !ok {
		t.Fatal("independent local session was removed")
	}
	if err = remote.SetMeshGrants(next); err != nil {
		t.Fatal(err)
	}
	restored, err := RestorePairing(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := restored.AuthenticateDevice(derive(rotated, 2)); !ok {
		t.Fatal("grant not durable")
	}
	if err = restored.PruneMeshGrants(nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := restored.AuthenticateDevice(derive(rotated, 2)); ok {
		t.Fatal("retired token remains active")
	}
	if _, ok, _ := restored.AuthenticateDevice(local); !ok {
		t.Fatal("local session was incorrectly removed")
	}
	// Verify that the authoritative allow-list is separate from the actual verifier.
	var _ protocol.MeshGrant = next[0]
}
