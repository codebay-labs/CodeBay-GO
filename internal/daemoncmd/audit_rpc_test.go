package daemoncmd

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
	"os"
	"path/filepath"
	"testing"
)

func TestAuditRPCLocalOnlyAndChangedContent(t *testing.T) {
	h := newMetaTestHandler(t)
	t.Cleanup(h.runShutdownHooks)
	paired := protocol.WithCaller(context.Background(), &protocol.CallerContext{Kind: protocol.CallerPairedDevice, DeviceID: "device", Scopes: protocol.DefaultMobileScopes(), ScopeRev: 1})
	for _, method := range []string{"snapshot.audit.begin", "snapshot.audit.finish", "snapshot.audit.discard"} {
		m, ok := h.rpc.MethodMeta(method)
		if !ok || !m.LocalOnly {
			t.Fatalf("method %s not restricted", method)
		}
		if _, e := vfsRPC(t, h, paired, method, map[string]any{}); e == nil || e.Code != protocol.CodeLocalOnly {
			t.Fatalf("paired caller %s = %v", method, e)
		}
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if e := os.WriteFile(p, []byte("old\n"), 0600); e != nil {
		t.Fatal(e)
	}
	raw, e := vfsRPC(t, h, localRPCContext(), "snapshot.audit.begin", map[string]string{"directory": dir})
	if e != nil {
		t.Fatal(e)
	}
	var begin struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &begin); err != nil || begin.ID == "" {
		t.Fatal("invalid token")
	}
	if e := os.WriteFile(p, []byte("new\n"), 0600); e != nil {
		t.Fatal(e)
	}
	raw, e = vfsRPC(t, h, localRPCContext(), "snapshot.audit.finish", map[string]string{"id": begin.ID})
	if e != nil {
		t.Fatal(e)
	}
	var result snapshot.AuditResult
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Changes) != 1 {
		t.Fatalf("bad result %v", err)
	}
	c := result.Changes[0]
	if string(result.Blobs[c.BeforeBlob]) != "old\n" || string(result.Blobs[c.AfterBlob]) != "new\n" {
		t.Fatal("changed bytes lost")
	}
	raw, e = vfsRPC(t, h, localRPCContext(), "snapshot.audit.finish", map[string]string{"id": begin.ID})
	if e != nil {
		t.Fatal(e)
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Coverage != "baseline_unavailable" {
		t.Fatal("token replay returned evidence")
	}
}
