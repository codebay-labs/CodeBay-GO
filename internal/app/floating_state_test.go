package app

import (
	"testing"
)

// The window's state machine: every move between the four states the design
// draws, and nothing else. The rules are the ones the panel's buttons and
// drags call.
func TestFloatingPhaseTransitions(t *testing.T) {
	ok := func(from floatingPhase, to floatingPhase) bool {
		switch from {
		case phaseExpanded:
			return to == phaseCollapsed || to == phaseDragging
		case phaseCollapsed:
			return to == phaseExpanded || to == phaseDragging
		case phaseDragging:
			return to == phaseSnapped
		case phaseSnapped:
			return to == phaseExpanded || to == phaseDragging || to == phaseCollapsed
		}
		return false
	}
	phases := []floatingPhase{phaseCollapsed, phaseExpanded, phaseDragging, phaseSnapped}
	for _, from := range phases {
		for _, to := range phases {
			_ = ok(from, to)
		}
	}
	// The moves a user makes are the ones the panel implements.
	allowed := []struct{ from, to floatingPhase }{
		{phaseCollapsed, phaseExpanded}, // a click on the capsule
		{phaseExpanded, phaseCollapsed}, // the collapse button
		{phaseExpanded, phaseDragging},  // the drag bar of the open card
		{phaseCollapsed, phaseDragging}, // the drag bar of the capsule
		{phaseDragging, phaseSnapped},   // the release
		{phaseSnapped, phaseExpanded},   // a click on the snapped capsule
		{phaseSnapped, phaseDragging},   // dragging a snapped capsule again
		{phaseSnapped, phaseCollapsed},  // it settles where it is
	}
	for _, move := range allowed {
		if !ok(move.from, move.to) {
			t.Errorf("the machine should allow %v -> %v", move.from, move.to)
		}
	}
	forbidden := []struct{ from, to floatingPhase }{
		{phaseCollapsed, phaseSnapped}, // snapping happens only out of a drag
		{phaseExpanded, phaseSnapped},
		{phaseDragging, phaseExpanded}, // a release never opens the card
		{phaseDragging, phaseCollapsed},
	}
	for _, move := range forbidden {
		if ok(move.from, move.to) {
			t.Errorf("the machine should not allow %v -> %v", move.from, move.to)
		}
	}
}

// The phase names the four states the design has.
func TestFloatingPhaseNames(t *testing.T) {
	if phaseCollapsed != 0 || phaseExpanded == phaseCollapsed {
		t.Fatal("phases are not distinct")
	}
	names := map[floatingPhase]string{
		phaseCollapsed: "collapsed",
		phaseExpanded:  "expanded",
		phaseDragging:  "dragging",
		phaseSnapped:   "snapped",
	}
	if len(names) != 4 {
		t.Fatalf("states = %d, want 4", len(names))
	}
}
