package acpservice

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fakeContextEngine struct {
	mu           sync.Mutex
	opened       []ContextRouteOptions
	updates      []ContextRouteUpdate
	routes       map[string]*fakeContextRoute
	usageQueries []ContextUsageQuery
	closed       bool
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
	return ContextReading{Input: 321, Output: 54, Health: "ok", Folds: 4, Compression: 123, StorageBytes: 456}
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
		ContextEngine:  ContextEngineBuiltin,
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
	if opened[0].SessionID != id || opened[0].Agent != "claudeCode" || opened[0].Protocol != "anthropic" || !opened[0].Tools {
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
	if snap == nil || !snap.Managed || snap.ProxyInput != 321 || snap.ProxyOutput != 54 || snap.BuiltinHealth != "ok" || snap.FoldedItems != 4 || snap.SavedTokens != 123 || snap.StorageBytes != 456 {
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
	cases := []struct {
		name     string
		enabled  bool
		resumeID string
		recorded string
		host     string
		want     string
	}{
		{"disabled", false, "s", ContextEngineBuiltin, ContextEngineBuiltin, ""},
		{"resume keeps builtin despite legacy host", true, "s", ContextEngineBuiltin, ContextEngineBillion, ContextEngineBuiltin},
		{"resume keeps legacy despite builtin host", true, "s", ContextEngineBillion, ContextEngineBuiltin, ContextEngineBillion},
		{"pre-tracking resume falls back to legacy", true, "s", "", ContextEngineBuiltin, ContextEngineBillion},
		{"fresh follows builtin host", true, "", "", ContextEngineBuiltin, ContextEngineBuiltin},
		{"fresh follows legacy host", true, "", "", ContextEngineBillion, ContextEngineBillion},
		{"fresh with unset host keeps legacy", true, "", "", "", ContextEngineBillion},
	}
	for _, tc := range cases {
		if got := ResolveChannelContextEngine(tc.enabled, tc.resumeID, tc.recorded, tc.host); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
