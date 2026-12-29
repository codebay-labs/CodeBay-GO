package acpservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/contextengine"
)

func TestBuiltinContextEngineAdapterWiring(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ctx")
	eng := contextengine.New(contextengine.Options{Dir: dir, Exe: "/bin/true"})
	t.Cleanup(func() { _ = eng.Close() })
	adapter := NewBuiltinContextEngine(eng)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	rt, err := adapter.OpenRoute(ctx, ContextRouteOptions{
		SessionID:  "adapter-session",
		ProviderID: "prov-1",
		Agent:      "codex",
		Protocol:   "anthropic",
		WorkDir:    dir,
		Model:      "claude-sonnet",
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute through adapter: %v", err)
	}
	base, err := rt.BindURL("https://api.anthropic.com", "anthropic")
	if err != nil {
		t.Fatalf("BindURL through adapter: %v", err)
	}
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("BindURL returned %q, want loopback URL", base)
	}
	srv := rt.MCPServer()
	if srv == nil || srv["name"] != "codebay-context" {
		t.Fatalf("MCPServer through adapter = %#v", srv)
	}
	args, _ := srv["args"].([]string)
	if len(args) != 2 || args[0] != "--context-mcp" || args[1] == "" {
		t.Fatalf("MCPServer args = %#v", srv["args"])
	}
	if fi, err := os.Stat(args[1]); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("MCP socket stat=%v err=%v want 0600", fi, err)
	}

	info, ok := rt.(ContextMITMInfo)
	if !ok {
		t.Fatal("adapter route does not implement ContextMITMInfo")
	}
	origin, rootCA, combinedCA, ok := info.MITMTarget()
	if !ok || !strings.HasPrefix(origin, "http://codebay-ctx:") {
		t.Fatalf("MITMTarget = %q (%v)", origin, ok)
	}
	for _, path := range []string{rootCA, combinedCA} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("CA file %s stat=%v err=%v", path, fi, err)
		}
	}

	tools := false
	if err := adapter.UpdateRoute("adapter-session", ContextRouteUpdate{
		ProviderID: "prov-2",
		Model:      "claude-opus",
		Window:     200000,
		MaxOutput:  8000,
		Tools:      &tools,
	}); err != nil {
		t.Fatalf("UpdateRoute through adapter: %v", err)
	}
	if reading := adapter.Usage(ctx, ContextUsageQuery{SessionID: "adapter-session", ProviderID: "prov-2"}); reading.Input != 0 || reading.Output != 0 {
		t.Fatalf("unexpected usage before traffic: %+v", reading)
	}
	adapter.CloseRoute("adapter-session")
	if err := adapter.UpdateRoute("adapter-session", ContextRouteUpdate{Model: "x"}); err == nil {
		t.Fatal("UpdateRoute after CloseRoute should fail")
	}

	var nilAdapter ContextEngine = NewBuiltinContextEngine(nil)
	if _, err := nilAdapter.OpenRoute(ctx, ContextRouteOptions{SessionID: "x"}); err == nil {
		t.Fatal("nil engine adapter OpenRoute should fail")
	}
	nilAdapter.CloseRoute("x")
	if got := nilAdapter.Usage(ctx, ContextUsageQuery{}); got.Input != 0 || got.Output != 0 {
		t.Fatalf("nil engine usage=%+v", got)
	}
	if err := nilAdapter.Close(); err != nil {
		t.Fatalf("nil engine Close: %v", err)
	}
}
