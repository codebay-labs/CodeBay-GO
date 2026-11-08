package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// An empty panel is not a dead end: it offers the agents the user turned on, so
// the panel can start a session of its own.
func TestFloatingEmptyStateOffersAgents(t *testing.T) {
	state := New()
	// The agents array is pairs: a name, then its settings.
	state.settingsValues = map[string]any{
		"agents": []any{
			"claudeCode", map[string]any{"isEnabled": true},
			"codex", map[string]any{"isEnabled": true},
		},
	}
	agents := state.floatingStartableAgents()
	if len(agents) == 0 {
		t.Fatal("the empty panel offers no agent")
	}
	seen := map[string]bool{}
	for _, a := range agents {
		seen[a.kind] = true
		if a.name == "" {
			t.Errorf("%s has no display name", a.kind)
		}
	}
	if !seen["claudeCode"] {
		t.Errorf("an enabled agent is missing: %v", seen)
	}

	tt := ui.NewTester(state.FloatingForRender("expanded", nil), floatingWidth, floatingHeight)
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText(tr("还没有 Agent 会话", "No agent session yet")) {
		t.Errorf("the empty panel says nothing; texts: %v", tt.Texts())
	}
	for _, a := range agents {
		if !tt.HasText(a.name) {
			t.Errorf("the empty panel does not offer %q; texts: %v", a.name, tt.Texts())
		}
	}
	renderPanel(t, "/tmp/codebay-go-floating-empty-state.png", state.FloatingForRender("expanded", nil), floatingWidth, floatingHeight)
}

// A disabled agent is not offered.
func TestFloatingEmptyStateSkipsDisabledAgents(t *testing.T) {
	state := New()
	state.settingsValues = map[string]any{
		"agents": []any{
			"claudeCode", map[string]any{"isEnabled": false},
			"codex", map[string]any{"isEnabled": true},
		},
	}
	for _, a := range state.floatingStartableAgents() {
		if a.kind == "claudeCode" {
			t.Error("a disabled agent is offered")
		}
	}
}
