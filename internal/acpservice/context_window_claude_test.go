package acpservice

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestClaudeContextWindowFollowsConfirmedPicker(t *testing.T) {
	const model = "provider-a/deepseek-fixture"
	selected := model + "[1m]"
	s := newFakeService(make(chan emitted, 16))
	engine := &fakeContextEngine{}
	s.SetContextEngine(engine)
	sess := &Session{id: "fixture", agent: "claudeCode", builtinContext: true, status: StatusReady}
	s.syncClaudeContextWindow(sess, 0)
	_, updates, _ := engine.snapshot()
	if len(updates) != 0 {
		t.Fatal("unconfirmed requested model allocated window")
	}
	sess.config = []acp.ConfigOption{{ID: "model", Category: "model", CurrentValue: selected}}
	s.syncClaudeContextWindow(sess, 0)
	_, updates, _ = engine.snapshot()
	if len(updates) != 1 || updates[0].Model != selected || updates[0].Window != 1_000_000 {
		t.Fatalf("confirmed selection missing declared window: %+v", updates)
	}
	sess.contextTurnModel = selected
	sess.status = StatusRunning
	s.syncClaudeContextWindow(sess, 1_000_000)
	sess.config[0].CurrentValue = model
	s.syncClaudeContextWindow(sess, 1_000_000)
	_, updates, _ = engine.snapshot()
	if len(updates) != 3 || updates[2].Model != model || updates[2].Window != 0 {
		t.Fatalf("same-wire mode switch inherited old turn window: %+v", updates)
	}
	s.syncClaudeContextWindow(sess, 1_000_000)
	_, updates, _ = engine.snapshot()
	if len(updates) != 3 {
		t.Fatal("late old-turn reported window reached new selection")
	}
	sess.contextTurnModel = model
	s.syncClaudeContextWindow(sess, 128_000)
	_, updates, _ = engine.snapshot()
	if len(updates) != 4 || updates[3].Window != 128_000 {
		t.Fatal("actual current turn budget lost")
	}
	sess.config[0].CurrentValue = "provider-b/deepseek-fixture[1m]"
	s.syncClaudeContextWindow(sess, 128_000)
	_, updates, _ = engine.snapshot()
	if len(updates) != 5 || updates[4].Window != 1_000_000 || updates[4].Model != "provider-b/deepseek-fixture[1m]" {
		t.Fatalf("new explicit selection lost its own budget: %+v", updates)
	}
}
