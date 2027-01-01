package acpservice

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestCodexQualifiedRuntimeWindowStaysOnExactTurnModel(t *testing.T) {
	s := newFakeService(make(chan emitted, 16))
	engine := &fakeContextEngine{mitm: true}
	s.SetContextEngine(engine)
	sess := &Session{id: "fixture", agent: "codex", builtinContext: true, status: StatusRunning, contextModel: "provider-a/flash", contextTurnModel: "provider-a/flash", config: []acp.ConfigOption{{ID: "model", Category: "model", CurrentValue: `"provider-a/flash"`}}}
	s.syncCodexContextWindow(sess, 258400)
	_, updates, _ := engine.snapshot()
	if len(updates) != 1 || updates[0].Model != "provider-a/flash" || updates[0].Window != 258400 {
		t.Fatalf("qualified runtime window rejected: %+v", updates)
	}
	sess.mu.Lock()
	sess.config[0].CurrentValue = `"provider-b/flash"`
	sess.mu.Unlock()
	s.syncCodexContextWindow(sess, 258400)
	_, updates, _ = engine.snapshot()
	if len(updates) != 2 || updates[1].Model != "provider-b/flash" || updates[1].Window != 0 {
		t.Fatalf("wrong model inherited window: %+v", updates)
	}
	s.syncCodexContextWindow(sess, 258400)
	_, updates, _ = engine.snapshot()
	if len(updates) != 2 {
		t.Fatal("late old model report updated new model")
	}
	sess.mu.Lock()
	sess.contextTurnModel = "provider-b/flash"
	sess.mu.Unlock()
	s.syncCodexContextWindow(sess, 120000)
	_, updates, _ = engine.snapshot()
	if len(updates) != 3 || updates[2].Window != 120000 {
		t.Fatalf("current turn model report lost: %+v", updates)
	}
}
