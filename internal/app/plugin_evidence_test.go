package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPluginEvidenceListsOnlyRealStores proves the evidence names the stores
// that exist and never invents one for a command that has none.
func TestPluginEvidenceListsOnlyRealStores(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".demo-cli"), 0o755); err != nil {
		t.Fatal(err)
	}

	evidence := pluginEvidenceFor("demo-cli")
	joined := strings.Join(evidence.SessionCandidates, " ")
	if !strings.Contains(joined, ".demo-cli") {
		t.Fatalf("candidates = %v, want the existing folder", evidence.SessionCandidates)
	}
	if evidence.Path != "" {
		t.Fatalf("path = %q, want empty for a command that is not installed", evidence.Path)
	}

	empty := pluginEvidenceFor("   ")
	if !empty.IsEmpty() {
		t.Fatalf("a blank request should carry no evidence: %+v", empty)
	}
}

// TestPluginRepairStopsWithoutAuto proves the loop only runs for an AI-written
// plugin that failed, which is what keeps a manual paste from being rewritten.
func TestPluginRepairStopsWithoutAuto(t *testing.T) {
	state := &pluginPanelState{aiAuto: false, checks: []PluginCheck{{Name: "x", OK: false}}}
	(&App{}).repairPluginDraft(state)
	if state.aiRound != 0 || state.aiNote != "" {
		t.Fatalf("a manual draft was repaired: %+v", state)
	}

	state = &pluginPanelState{aiAuto: true, installable: true, checks: []PluginCheck{{Name: "x", OK: false}}}
	(&App{}).repairPluginDraft(state)
	if state.aiRound != 0 {
		t.Fatalf("a passing plugin was repaired: %+v", state)
	}

	state = &pluginPanelState{aiAuto: true, aiRound: pluginMaxRepairRounds, checks: []PluginCheck{{Name: "x", OK: false}}}
	(&App{}).repairPluginDraft(state)
	if state.aiAuto {
		t.Fatal("the loop should stop after its last round")
	}
}
