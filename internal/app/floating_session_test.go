package app

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

// A session the panel started belongs to the panel: the main window's strip
// neither lists it nor closes it, so closing the main window leaves it running.
func TestPanelSessionBelongsToThePanel(t *testing.T) {
	state := New()
	state.runs = NewSessions(func(fn func()) { fn() }, func() terminal.Options { return terminal.Options{} })

	mainTab := state.runs.AddBlank("p", "/tmp", "main session")
	panelTab := state.runs.AddBlank("p", "/tmp", "panel session")
	// A session has a terminal; a blank page does not.
	for _, tab := range []*Tab{mainTab, panelTab} {
		tab.term = &terminal.Terminal{}
	}
	panelTab.Surface = "floating"

	// The main window's strip lists its own only.
	var listed []string
	for _, tab := range state.runs.List() {
		if tabOnSurface(tab, "main") {
			listed = append(listed, tab.ID)
		}
	}
	if len(listed) != 1 || listed[0] != mainTab.ID {
		t.Fatalf("the main strip lists %v, want only its own session", listed)
	}

	// The panel builds its model from its own sessions.
	model := buildFloatingModel(state.floatingTabs(), "", "")
	if len(model.agents) != 1 || len(model.agents[0].Tabs) != 1 || model.agents[0].Tabs[0].ID != panelTab.ID {
		t.Fatalf("the panel shows %+v, want only its own session", model.agents)
	}
}

// Closing the main window hides it; the sessions keep running, the panel's
// included. The panel's own strip is what keeps them reachable.
func TestMainWindowCloseKeepsPanelSessions(t *testing.T) {
	state := New()
	state.runs = NewSessions(func(fn func()) { fn() }, func() terminal.Options { return terminal.Options{} })
	panelTab := state.runs.AddBlank("p", "/tmp", "panel session")
	panelTab.Surface = "floating"
	panelTab.term = &terminal.Terminal{}
	before := len(state.runs.List())

	// What OnClose does with the main window: hide it, never end sessions.
	state.winHiddenForTest()

	if got := len(state.runs.List()); got != before {
		t.Fatalf("sessions = %d after closing the main window, want %d", got, before)
	}
	if model := buildFloatingModel(state.floatingTabs(), "", ""); len(model.agents) != 1 {
		t.Fatalf("the panel lost its session with the main window: %+v", model.agents)
	}
}

// A tab from an older file has no surface, and belongs to the main window.
func TestTabOnSurfaceDefaultsToMain(t *testing.T) {
	if !tabOnSurface(&Tab{ID: "old"}, "main") {
		t.Error("a tab with no surface does not belong to the main window")
	}
	if tabOnSurface(&Tab{ID: "old"}, "floating") {
		t.Error("a tab with no surface belongs to the panel")
	}
	if tabOnSurface(nil, "main") {
		t.Error("a missing tab belongs to a window")
	}
	if !tabOnSurface(&Tab{ID: "x", Surface: "floating"}, "floating") {
		t.Error("a panel tab does not belong to the panel")
	}
}
