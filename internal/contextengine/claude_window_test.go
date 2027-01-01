package contextengine

import "testing"

func TestClaudePickerWindowIsExactAndGenerationScoped(t *testing.T) {
	const wire = "provider-a/deepseek-fixture"
	const selected = wire + "[1m]"
	e := newTestEngine(t, "", 0)
	prepare := func(rt *Route, model string) int {
		return rt.prepare(anthropicBody("fixture", model, nil), "anthropic", "/v1/messages", model, "fixture").Window
	}
	rt, err := e.OpenRoute(contextWithTimeout(t), RouteOptions{SessionID: "claude-window", ProviderID: "provider", Agent: "claudeCode", Model: selected, Tools: true, Window: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if got := prepare(rt, wire); got != 1_000_000 {
		t.Fatalf("explicit Claude picker lost wire window: %d", got)
	}
	if got := prepare(rt, "provider-b/deepseek-fixture"); got != 128_000 {
		t.Fatalf("different wire provider inherited selected budget: %d", got)
	}
	if err := rt.update(RouteUpdate{Model: wire}); err != nil {
		t.Fatal(err)
	}
	if got := prepare(rt, wire); got != 128_000 {
		t.Fatalf("same-wire mode switch inherited 1M: %d", got)
	}
	if err := rt.update(RouteUpdate{Model: "provider-b/deepseek-fixture[1m]", Window: 1_000_000}); err != nil {
		t.Fatal(err)
	}
	if got := prepare(rt, wire); got != 128_000 {
		t.Fatalf("other selected model leaked budget: %d", got)
	}
	if got := prepare(rt, "provider-b/deepseek-fixture"); got != 1_000_000 {
		t.Fatalf("new declared model lost window: %d", got)
	}
	other, err := e.OpenRoute(contextWithTimeout(t), RouteOptions{SessionID: "other-claude-like-window", ProviderID: "provider", Agent: "deepSeek", Model: selected, Tools: true, Window: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if got := prepare(other, wire); got != 128_000 {
		t.Fatalf("Claude picker rule escaped agent boundary: %d", got)
	}
}
