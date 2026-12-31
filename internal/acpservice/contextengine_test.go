package acpservice

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeContextEngine struct {
	mu           sync.Mutex
	opened       []ContextRouteOptions
	updates      []ContextRouteUpdate
	routes       map[string]*fakeContextRoute
	usageQueries []ContextUsageQuery
	closed       bool
	mitm         bool
}

type fakeContextRoute struct {
	engine    *fakeContextEngine
	sessionID string
	mu        sync.Mutex
	binds     [][2]string
	closed    bool
}

func (r *fakeContextRoute) BindURL(upstream, protocol string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.binds = append(r.binds, [2]string{upstream, protocol})
	return "http://127.0.0.1:45678/ctx/tok/" + protocol + "/" + upstream, nil
}

func (r *fakeContextRoute) MITMTarget() (string, string, string, bool) {
	if !r.engine.mitm {
		return "", "", "", false
	}
	return "http://127.0.0.1:45678", "", "", true
}

func (r *fakeContextRoute) MCPServer() map[string]any {
	return map[string]any{"name": "codebay-context", "command": "context-mcp", "args": []string{"--context-mcp"}}
}

func (e *fakeContextEngine) OpenRoute(_ context.Context, opts ContextRouteOptions) (ContextRoute, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.opened = append(e.opened, opts)
	r := &fakeContextRoute{engine: e, sessionID: opts.SessionID}
	if e.routes == nil {
		e.routes = map[string]*fakeContextRoute{}
	}
	e.routes[opts.SessionID] = r
	return r, nil
}

func (e *fakeContextEngine) UpdateRoute(sessionID string, opts ContextRouteUpdate) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.updates = append(e.updates, opts)
	return nil
}

func (e *fakeContextEngine) CloseRoute(sessionID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if r := e.routes[sessionID]; r != nil {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
	}
}

func (e *fakeContextEngine) Usage(_ context.Context, q ContextUsageQuery) ContextReading {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.usageQueries = append(e.usageQueries, q)
	return ContextReading{Input: 321, Output: 54, Health: "observe", Reason: "unsupported_request", ProxyUsage: "measured", Folds: 4, Compression: 123, StorageBytes: 456}
}

func (e *fakeContextEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	return nil
}

func (e *fakeContextEngine) snapshot() ([]ContextRouteOptions, []ContextRouteUpdate, []ContextUsageQuery) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]ContextRouteOptions(nil), e.opened...),
		append([]ContextRouteUpdate(nil), e.updates...),
		append([]ContextUsageQuery(nil), e.usageQueries...)
}

func TestBuiltinContextEngineLifecycleAndUsage(t *testing.T) {
	events := make(chan emitted, 256)
	s := newFakeService(events)
	engine := &fakeContextEngine{}
	s.SetContextEngine(engine)
	defer s.CloseAll()

	logPath := filepath.Join(t.TempDir(), "prompts")
	id := "chan:c:t:ctx"
	home := t.TempDir()
	err := s.StartOwnedChannel(StartParams{
		ID:             id,
		ProjectID:      "ch:c",
		ChannelAttempt: "a1",
		ChannelTurn:    1,
		Agent:          "claudeCode",
		Cwd:            t.TempDir(),
		Argv:           []string{os.Args[0]},
		Env: []string{
			"CODEBAY_FAKE_ACP=1",
			"CODEBAY_FAKE_COMPACT=enabled",
			"CODEBAY_FAKE_ACP_PROMPT_LOG=" + logPath,
			"HOME=" + home,
		},
		Prompt:         "hello",
		BillionContext: true,
		Resume:         "incompatible-session",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusRunning })
	waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusReady })

	opened, updates, queries := engine.snapshot()
	if len(opened) != 1 {
		t.Fatalf("opened = %+v", opened)
	}
	if opened[0].ProviderID != "" || opened[0].SessionID != id || opened[0].Agent != "claudeCode" || opened[0].Protocol != "anthropic" || !opened[0].Tools {
		t.Fatalf("open options = %+v", opened[0])
	}
	engine.mu.Lock()
	route := engine.routes[id]
	engine.mu.Unlock()
	if route == nil {
		t.Fatal("route not created")
	}
	route.mu.Lock()
	binds := append([][2]string(nil), route.binds...)
	route.mu.Unlock()
	if len(binds) != 1 || binds[0][0] != "https://api.anthropic.com" || binds[0][1] != "anthropic" {
		t.Fatalf("binds = %+v", binds)
	}
	foundProvider := false
	for _, u := range updates {
		if u.ProviderID == "s1" {
			foundProvider = true
		}
	}
	if !foundProvider {
		t.Fatalf("provider id not updated: %+v", updates)
	}
	sess := s.session(id)
	sess.mu.Lock()
	snap := sess.turnContext
	sess.mu.Unlock()
	if snap == nil || !snap.Managed || snap.ProxyInput != 321 || snap.ProxyOutput != 54 || snap.BuiltinHealth != "observe" || snap.BuiltinReason != "unsupported_request" || snap.ProxyUsage != "measured" || snap.FoldedItems != 4 || snap.SavedTokens != 123 || snap.StorageBytes != 456 {
		t.Fatalf("turn context = %+v", snap)
	}
	if len(queries) != 1 || queries[0].SessionID != id || queries[0].ProviderID != "s1" || queries[0].Start == 0 || queries[0].End < queries[0].Start {
		t.Fatalf("usage queries = %+v", queries)
	}

	if _, err := s.Close(context.Background(), mustJSON(t, map[string]any{"id": id})); err != nil {
		t.Fatal(err)
	}
	route.mu.Lock()
	closed := route.closed
	route.mu.Unlock()
	if !closed {
		t.Fatal("route was not closed on session close")
	}
}

func TestBuiltinContextEngineDisablesToolsWhenMCPRejected(t *testing.T) {
	events := make(chan emitted, 256)
	s := newFakeService(events)
	engine := &fakeContextEngine{}
	s.SetContextEngine(engine)
	defer s.CloseAll()

	id := "chan:c:t:reject"
	err := s.StartOwnedChannel(StartParams{
		ID:             id,
		ProjectID:      "ch:c",
		ChannelAttempt: "a1",
		ChannelTurn:    1,
		Agent:          "claudeCode",
		Cwd:            t.TempDir(),
		Argv:           []string{os.Args[0]},
		Env: []string{
			"CODEBAY_FAKE_ACP=1",
			"CODEBAY_FAKE_ACP_REJECT_MCP_NAME=codebay-context",
			"HOME=" + t.TempDir(),
		},
		BillionContext: true,
		ContextEngine:  ContextEngineBuiltin,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusReady })

	_, updates, _ := engine.snapshot()
	disabled := false
	for _, u := range updates {
		if u.Tools != nil && !*u.Tools {
			disabled = true
		}
	}
	if !disabled {
		t.Fatalf("context tools were not disabled after MCP rejection: %+v", updates)
	}
	sess := s.session(id)
	sess.mu.Lock()
	attached := sess.mcpAttached
	route := sess.contextRoute
	sess.mu.Unlock()
	if route == nil {
		t.Fatal("route closed unexpectedly")
	}
	_ = attached
}

func TestResolveChannelContextEngine(t *testing.T) {
	if ResolveChannelContextEngine(false) != "" || ResolveChannelContextEngine(true) != ContextEngineBuiltin {
		t.Fatal("unexpected context engine")
	}
}

// Exercise the actual ACP start path with fake process/route, then test the
// real usage and selection events without making requests to any provider.
func TestBuiltinContextCodexExecutorWindow(t *testing.T) {
	events := make(chan emitted, 256)
	s := newFakeService(events)
	engine := &fakeContextEngine{mitm: true}
	s.SetContextEngine(engine)
	defer s.CloseAll()
	home, cwd := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(`model = "gpt-6.3-astra"
model_context_window = 1000000
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.3-astra","context_window":272000,"max_context_window":872000,"effective_context_window_percent":95},{"slug":"next","context_window":120000,"max_context_window":120000}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	id := "chan:c:t:codex-window"
	err := s.StartOwnedChannel(StartParams{ID: id, ProjectID: "ch:c", ChannelAttempt: "a1", ChannelTurn: 1, Agent: "codex", Cwd: cwd, Argv: []string{os.Args[0]}, Env: []string{"CODEBAY_FAKE_ACP=1", "CODEX_HOME=" + home}, BillionContext: true, Model: `"gpt-6.3-astra"`})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusReady })
	opened, _, _ := engine.snapshot()
	if len(opened) != 1 || opened[0].Window != 828400 || opened[0].Model != "gpt-6.3-astra" {
		t.Fatalf("initial route budget: %+v", opened)
	}
	sess := s.session(id)
	s.onUpdate(sess, acp.Update{SessionUpdate: "usage_update", Size: 258400})
	_, updates, _ := engine.snapshot()
	if got := updates[len(updates)-1]; got.Model != "gpt-6.3-astra" || got.Window != 258400 {
		t.Fatalf("real usage: %+v", got)
	}
	sess.mu.Lock()
	sess.status = StatusRunning
	sess.contextTurnModel = "gpt-6.3-astra"
	sess.config = []acp.ConfigOption{{ID: "model", Category: "model", CurrentValue: `"next"`}}
	sess.mu.Unlock()
	s.syncCodexContextWindow(sess, 258400) // late report from the old turn
	_, updates, _ = engine.snapshot()
	if got := updates[len(updates)-1]; got.Model != "next" || got.Window != 114000 {
		t.Fatalf("stale window reused: %+v", got)
	}
	count := len(updates)
	s.syncCodexContextWindow(sess, 258400)
	_, updates, _ = engine.snapshot()
	if len(updates) != count {
		t.Fatalf("late event caused update: %+v", updates[count:])
	}
}
