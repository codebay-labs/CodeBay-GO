package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// Both ends of the capsule are round, on every edge it attaches to: squaring
// the hidden side made the bar an olive with a point.
func TestCapsuleEndsAreRound(t *testing.T) {
	for _, edge := range []floatingEdge{edgeLeft, edgeRight, edgeTop, edgeBottom, edgeNone} {
		corners := floatingCapsuleCorners(edge)
		for i, r := range corners {
			if r != floatingCapsuleCorner {
				t.Errorf("%v: corner %d = %v, want the bar's radius %v", edge, i, r, floatingCapsuleCorner)
			}
		}
	}
}

// A snapped capsule has half of it past the screen edge: the window clips that
// half away, and what shows keeps the bar's round end.
func TestSnappedCapsuleIsHalfOffScreen(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
	const width = 240
	cases := []struct {
		edge   floatingEdge
		hidden int
	}{
		{edgeLeft, work.X - capsuleRect(edgeLeft, work, width, 400, 400).X},
		{edgeRight, capsuleRect(edgeRight, work, width, 400, 400).X + width - (work.X + work.Width)},
		{edgeTop, work.Y - capsuleRect(edgeTop, work, width, 700, 400).Y},
		{edgeBottom, capsuleRect(edgeBottom, work, width, 700, 400).Y + floatingCapsuleHeight - (work.Y + work.Height)},
	}
	for _, tc := range cases {
		if tc.hidden <= 0 {
			t.Errorf("%v: the bar is fully on screen, want half of it past the edge", tc.edge)
		}
		// What shows of the bar still has its round end.
		if got := floatingCapsuleCorners(tc.edge); got[0] != floatingCapsuleCorner {
			t.Errorf("%v: the visible end is not round: %v", tc.edge, got)
		}
	}
}
