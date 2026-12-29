package contextengine

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewDefaultsExecutable(t *testing.T) {
	e := New(Options{Dir: filepath.Join(t.TempDir(), "default-exe")})
	t.Cleanup(func() { _ = e.Close() })
	if e.opts.Exe == "" {
		t.Fatal("New should default Exe to the running executable")
	}
	if e.StoreError() != nil {
		t.Fatalf("fresh engine store error: %v", e.StoreError())
	}
}

func TestEngineModelWindowsAndEnvPrecedence(t *testing.T) {
	e := newTestEngine(t, "", 0)
	cases := map[string]int{
		testModel:              4000,
		"test-model-2026":      4000,
		"claude-sonnet-4-5":    200000,
		"vendor/claude-opus-4": 200000,
		"gpt-5-codex":          400000,
		"gemini-2.5-pro":       1048576,
		"deepseek-chat":        128000,
		"unknown-model-xyz":    0,
	}
	for model, want := range cases {
		if got := e.modelWindow(model); got != want {
			t.Fatalf("modelWindow(%q)=%d want %d", model, got, want)
		}
	}

	// Environment entries extend defaults, and explicit Options win.
	t.Setenv("CODEBAY_CONTEXT_MODEL_WINDOWS", `{"env-model":6000,"test-model":3000}`)
	e2 := New(Options{
		Dir:    filepath.Join(t.TempDir(), "env-context"),
		Exe:    "/bin/true",
		Models: map[string]int{testModel: 4000},
	})
	t.Cleanup(func() { _ = e2.Close() })
	if got := e2.modelWindow("env-model"); got != 6000 {
		t.Fatalf("env model window=%d want 6000", got)
	}
	if got := e2.modelWindow("test-model"); got != 4000 {
		t.Fatalf("Options must override env: got %d want 4000", got)
	}
	if got := e2.modelWindow("claude-sonnet-4-5"); got != 200000 {
		t.Fatalf("default must still apply: got %d", got)
	}

	// Longest prefix wins over shorter configured prefixes.
	e3 := New(Options{
		Dir:    filepath.Join(t.TempDir(), "prefix-context"),
		Exe:    "/bin/true",
		Models: map[string]int{"claude-": 5000, "claude-sonnet": 9000},
	})
	t.Cleanup(func() { _ = e3.Close() })
	if got := e3.modelWindow("claude-sonnet-4-5"); got != 9000 {
		t.Fatalf("longest prefix=%d want 9000", got)
	}
	if got := e3.modelWindow("claude-opus-4"); got != 5000 {
		t.Fatalf("shorter prefix=%d want 5000", got)
	}
}

func TestRouteLifecycleUpdateAndBudget(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, writeAnthropicOK)
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "upd-session",
		ProviderID: "p1",
		Agent:      "claude",
		Protocol:   "anthropic",
		Model:      "unknown-model",
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	body := anthropicBody("first prompt", "unknown-model", fourLargeBatches())
	// Unknown model window: observe only, no refs, no stored contents.
	resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "upd-1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("observe request status=%d", resp.StatusCode)
	}
	if got := refsIn(up.last().Body); len(got) != 0 {
		t.Fatalf("unknown model window generated refs: %v", got)
	}
	if got := e.store.countContents("upd-session"); got != 0 {
		t.Fatalf("unknown model window stored %d contents", got)
	}

	// UpdateRoute supplies a window/budget and provider for the same route.
	start := time.Now().Add(-time.Second)
	if err := e.UpdateRoute("upd-session", RouteUpdate{
		ProviderID: "p2",
		Window:     4000,
		MaxOutput:  100,
	}); err != nil {
		t.Fatalf("UpdateRoute: %v", err)
	}
	resp2, _ := doRequest(t, nil, http.MethodPost, base+"/v1/messages", body, map[string]string{"x-request-id": "upd-2"})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("updated request status=%d", resp2.StatusCode)
	}
	if got := refsIn(up.last().Body); len(got) != 2 {
		t.Fatalf("updated window generated %d refs, want 2", len(got))
	}
	reading := waitUsage(t, e, usageQueryFor("upd-session", "p2", start, time.Now().Add(time.Second)), 1050, 40)
	if reading.Input != 1050 || reading.Output != 40 {
		t.Fatalf("usage after UpdateRoute=%+v", reading)
	}

	// Reopening the same session revokes the old route token.
	rt2, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "upd-session",
		ProviderID: "p3",
		Agent:      "claude",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := rt.BindURL(up.srv.URL, "anthropic"); err == nil {
		t.Fatal("old revoked route should not bind")
	}
	// UpdateRoute unknown session is an error, nil Tools leaves tools alone.
	if err := e.UpdateRoute("missing-session", RouteUpdate{Model: "x"}); err == nil {
		t.Fatal("UpdateRoute unknown session should error")
	}
	if err := e.UpdateRoute("upd-session", RouteUpdate{Model: "test-model", Tools: nil}); err != nil {
		t.Fatalf("UpdateRoute model: %v", err)
	}
	rt2.mu.Lock()
	model, tools := rt2.model, rt2.tools
	rt2.mu.Unlock()
	if model != testModel || !tools {
		t.Fatalf("UpdateRoute model/tools = %q/%v", model, tools)
	}
	f := false
	if err := e.UpdateRoute("upd-session", RouteUpdate{Tools: &f}); err != nil {
		t.Fatalf("UpdateRoute disable tools: %v", err)
	}
	rt2.mu.Lock()
	tools = rt2.tools
	rt2.mu.Unlock()
	if tools {
		t.Fatal("UpdateRoute Tools=false did not disable tools")
	}
	if rt2.MCPServer() != nil {
		t.Fatal("MCPServer should be nil after UpdateRoute Tools=false")
	}
	e.CloseRoute("upd-session")
	if err := e.UpdateRoute("upd-session", RouteUpdate{Model: "x"}); err == nil {
		t.Fatal("UpdateRoute after CloseRoute should error")
	}
	if _, err := rt2.BindURL(up.srv.URL, "anthropic"); err == nil {
		t.Fatal("closed route should not bind")
	}
	if _, err := e.OpenRoute(ctx, RouteOptions{}); err == nil {
		t.Fatal("OpenRoute with empty session id should error")
	}
}

func countSessionRows(t *testing.T, e *Engine, table, sessionID string) int {
	t.Helper()
	var n int
	q := "SELECT COUNT(*) FROM " + table + " WHERE session_id=?"
	if err := e.store.db.QueryRow(q, sessionID).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func TestClearSessionIsolationAndPermissions(t *testing.T) {
	ctx := contextWithTimeout(t)
	dir := filepath.Join(t.TempDir(), "ctx")
	e := newTestEngine(t, dir, 0)
	up := newUpstream(t, writeAnthropicOK)
	open := func(session, firstUser string) (*Route, string) {
		rt, err := e.OpenRoute(ctx, RouteOptions{
			SessionID:  session,
			ProviderID: "prov-" + session,
			Agent:      "claude",
			Protocol:   "anthropic",
			Model:      testModel,
			Tools:      true,
		})
		if err != nil {
			t.Fatalf("OpenRoute %s: %v", session, err)
		}
		base, err := rt.BindURL(up.srv.URL, "anthropic")
		if err != nil {
			t.Fatalf("BindURL %s: %v", session, err)
		}
		resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/messages", anthropicBody(firstUser, testModel, fourLargeBatches()), map[string]string{"x-request-id": "req-" + session})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d", session, resp.StatusCode)
		}
		refs := refsIn(up.last().Body)
		if len(refs) != 2 {
			t.Fatalf("%s folded refs=%d want 2", session, len(refs))
		}
		return rt, refs[0]
	}
	_, refA := open("sA", "first prompt A")
	_, _ = open("sB", "first prompt B")

	for _, session := range []string{"sA", "sB"} {
		if got := e.store.countContents(session); got != 2 {
			t.Fatalf("%s contents=%d want 2", session, got)
		}
		if got := countSessionRows(t, e, "plans", session); got != 1 {
			t.Fatalf("%s plans=%d want 1", session, got)
		}
		if got := countSessionRows(t, e, "usage", session); got != 1 {
			t.Fatalf("%s usage=%d want 1", session, got)
		}
	}

	// Data directory and SQLite files are account-only.
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("data dir stat=%v err=%v want 0700", fi, err)
	}
	dbPath := filepath.Join(dir, "context.sqlite")
	if fi, err := os.Stat(dbPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("db stat=%v err=%v want 0600", fi, err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if fi, err := os.Stat(dbPath + suffix); err == nil && fi.Mode().Perm() != 0o600 {
			t.Fatalf("db%s perm=%v want 0600", suffix, fi.Mode().Perm())
		}
	}

	// Clear one session: all of its rows disappear, the other session stays.
	if err := e.ClearSession("sA"); err != nil {
		t.Fatalf("ClearSession: %v", err)
	}
	if got := e.store.countContents("sA"); got != 0 {
		t.Fatalf("sA contents after clear=%d", got)
	}
	for _, table := range []string{"plans", "usage"} {
		if got := countSessionRows(t, e, table, "sA"); got != 0 {
			t.Fatalf("sA %s after clear=%d", table, got)
		}
	}
	if got := e.store.countContents("sB"); got != 2 {
		t.Fatalf("sB contents after clearing sA=%d want 2", got)
	}
	if got := countSessionRows(t, e, "plans", "sB"); got != 1 {
		t.Fatalf("sB plans after clearing sA=%d want 1", got)
	}
	if got := countSessionRows(t, e, "usage", "sB"); got != 1 {
		t.Fatalf("sB usage after clearing sA=%d want 1", got)
	}

	// Refs from the cleared session resolve as unavailable, never fabricated.
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "sA",
		ProviderID: "prov-sA",
		Agent:      "claude",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("reopen sA: %v", err)
	}
	mcp := openMCPClient(t, rt)
	text, isErr := mcp.tool(t, 1, "context_read", map[string]any{"ref": refA})
	if !isErr || !strings.Contains(text, "ref not found in this session") {
		t.Fatalf("cleared ref read: isErr=%v text=%q", isErr, text)
	}
	statusText, isErr := mcp.tool(t, 2, "context_status", map[string]any{})
	if isErr {
		t.Fatalf("context_status after clear error: %s", statusText)
	}
	st := parseStatusText(t, statusText)
	if st["session"] != "sA" || st["model"] != testModel || st["protocol"] != "anthropic" {
		t.Fatalf("unexpected status after clear: %v", st)
	}
	if got, _ := st["folded_results"].(float64); got != 0 {
		t.Fatalf("folded_results after clear=%v want 0", st["folded_results"])
	}
}
