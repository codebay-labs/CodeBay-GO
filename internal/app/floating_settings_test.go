package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/settings"
)

// settingsState is an App whose settings.json is a temp file.
func settingsState(t *testing.T) (*App, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.json")
	state := New()
	state.settingsStore = settings.Open(path)
	return state, path
}

// The panel's state survives a restart: the edge, the position, whether it was
// collapsed, which agent and which session.
func TestFloatingPersistsItsState(t *testing.T) {
	state, path := settingsState(t)
	state.floating.edge = edgeLeft
	state.floating.phase = phaseSnapped
	state.floating.alwaysOnTop = false
	state.floating.model = buildFloatingModel([]*Tab{
		{ID: "c1", AgentKind: "claudecode", AgentName: "Claude Code", StartedAt: nowPlus(0), term: &terminal.Terminal{}},
		{ID: "d1", AgentKind: "deepseek", AgentName: "DeepSeek", StartedAt: nowPlus(1), term: &terminal.Terminal{}},
	}, "deepseek", "d1")
	state.persistFloating()

	values, err := settings.Open(path).Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	group, _ := values.Values["floating"].(map[string]any)
	if group == nil {
		t.Fatalf("no floating group in %v", values.Values)
	}
	if group["edge"] != "left" {
		t.Errorf("edge = %v, want left", group["edge"])
	}
	if group["isCollapsed"] != true {
		t.Errorf("isCollapsed = %v, want true", group["isCollapsed"])
	}
	if group["isPinned"] != false {
		t.Errorf("isPinned = %v, want false", group["isPinned"])
	}
	if group["currentAgent"] != "deepseek" || group["currentTab"] != "d1" {
		t.Errorf("agent %v / tab %v, want deepseek / d1", group["currentAgent"], group["currentTab"])
	}
}

// A restart reads the state back.
func TestFloatingStateComesBack(t *testing.T) {
	_, path := settingsState(t)
	store := settings.Open(path)
	if _, err := store.Patch(map[string]any{"floating": map[string]any{
		"edge":         "top",
		"isCollapsed":  false,
		"isPinned":     true,
		"currentAgent": "codex",
		"currentTab":   "x1",
		"x":            float64(300),
		"y":            float64(120),
	}}); err != nil {
		t.Fatal(err)
	}
	state := New()
	state.settingsStore = store
	doc, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	state.settingsValues = doc.Values
	s := floatingSettingsFrom(state.settingsValues)
	if s.edge != edgeTop {
		t.Errorf("edge = %v, want top", s.edge)
	}
	if s.collapsed {
		t.Error("collapsed = true, want false")
	}
	if !s.pinned {
		t.Error("pinned = false, want true")
	}
	if s.agent != "codex" || s.tab != "x1" {
		t.Errorf("agent %q tab %q, want codex x1", s.agent, s.tab)
	}
	if s.x != 300 || s.y != 120 {
		t.Errorf("position = %d,%d, want 300,120", s.x, s.y)
	}
}

// A capsule half off the screen remembers the card it expands to, so the next
// expansion lands where this one did.
func TestFloatingRemembersTheCardNotTheCapsule(t *testing.T) {
	state, path := settingsState(t)
	work := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
	card := mygo.Rectangle{X: 530, Y: 92, Width: floatingWidth, Height: floatingHeight}
	capsule := collapseTo(card, edgeRight, work, 240)
	if capsule.X == card.X {
		t.Fatal("the capsule is where the card is, so this test proves nothing")
	}
	// What persistFloating does with a window in the capsule's place.
	display, ok := displayForRect(capsule, []floatingDisplay{{Frame: work, Work: work}})
	if !ok {
		t.Fatal("no display for the capsule")
	}
	remembered := expandFrom(capsule, display.Work)
	if remembered.X < work.X || remembered.Y < work.Y ||
		remembered.X+remembered.Width > work.X+work.Width || remembered.Y+remembered.Height > work.Y+work.Height {
		t.Fatalf("remembered card %+v leaves the work area", remembered)
	}
	if _, err := settings.Open(path).Patch(map[string]any{"floating": map[string]any{
		"x": float64(remembered.X), "y": float64(remembered.Y),
	}}); err != nil {
		t.Fatal(err)
	}
	doc, err := settings.Open(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	got := floatingSettingsFrom(doc.Values)
	if absInt(got.x-remembered.X) > 1 || absInt(got.y-remembered.Y) > 1 {
		t.Fatalf("remembered %d,%d, want %d,%d", got.x, got.y, remembered.X, remembered.Y)
	}
	_ = state
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// A file that predates the group gets its defaults, and the chord is the one
// the design picked: option-space.
func TestFloatingDefaultsForAnOldFile(t *testing.T) {
	state, path := settingsState(t)
	if err := os.WriteFile(path, []byte("{\n\t\"appearance\": \"light\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc, err := state.settingsStore.Load()
	if err != nil {
		t.Fatalf("an old file must still load: %v", err)
	}
	state.settingsValues = doc.Values
	s := floatingSettingsFrom(state.settingsValues)
	if !s.enabled {
		t.Error("the panel starts off, want on by default")
	}
	if s.hotkey != "Alt+Space" {
		t.Errorf("hotkey = %q, want Alt+Space", s.hotkey)
	}
	if s.edge != edgeRight {
		t.Errorf("edge = %v, want right", s.edge)
	}
	if !s.collapsed {
		t.Error("a fresh panel should start collapsed")
	}
}

// nowPlus is a fixed start time, n minutes apart, so tab order is stable.
func nowPlus(n int) (out time.Time) {
	return time.Date(2026, 11, 8, 12, n, 0, 0, time.UTC)
}
