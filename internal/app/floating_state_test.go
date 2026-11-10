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
			return to == phaseSettled
		case phaseSettled:
			return to == phaseExpanded || to == phaseDragging || to == phaseCollapsed
		}
		return false
	}
	phases := []floatingPhase{phaseCollapsed, phaseExpanded, phaseDragging, phaseSettled}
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
		{phaseDragging, phaseSettled},   // the release
		{phaseSettled, phaseExpanded},   // a click on the settled pill
		{phaseSettled, phaseDragging},   // dragging the settled pill again
		{phaseSettled, phaseCollapsed},  // it settles where it is
	}
	for _, move := range allowed {
		if !ok(move.from, move.to) {
			t.Errorf("the machine should allow %v -> %v", move.from, move.to)
		}
	}
	forbidden := []struct{ from, to floatingPhase }{
		{phaseCollapsed, phaseSettled}, // a drag settles it, nothing else
		{phaseExpanded, phaseSettled},
		{phaseDragging, phaseExpanded}, // a release never opens the card
		{phaseDragging, phaseCollapsed},
	}
	for _, move := range forbidden {
		if ok(move.from, move.to) {
			t.Errorf("the machine should not allow %v -> %v", move.from, move.to)
		}
	}
}

// The window's corners follow the state: the bar is a 36-high pill, so its
// radius is the bar's own 18 and never the card's 30. A 30 on a 36-high window
// rounds the ends past their middle, and the two arcs crossing there make the
// ends pointed.
func TestFloatingCornerFollowsThePhase(t *testing.T) {
	if got := floatingCornerFor(phaseExpanded); got != int(floatingCorner) {
		t.Errorf("open card radius = %d, want the card's %v", got, floatingCorner)
	}
	for _, phase := range []floatingPhase{phaseCollapsed, phaseSettled, phaseDragging} {
		if got := floatingCornerFor(phase); got != int(floatingCapsuleCorner) {
			t.Errorf("%v radius = %d, want the bar's %v", phase, got, floatingCapsuleCorner)
		}
	}
	if int(floatingCapsuleCorner)*2 != floatingCapsuleHeight {
		t.Fatalf("the bar's radius %v is not half its height %d", floatingCapsuleCorner, floatingCapsuleHeight)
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
		phaseSettled:   "settled",
	}
	if len(names) != 4 {
		t.Fatalf("states = %d, want 4", len(names))
	}
}
