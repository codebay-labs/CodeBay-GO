package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// A capsule snapped to an edge has square corners on that side: the half of it
// past the screen edge is what a sausage with both ends round gets wrong.
func TestCapsuleMeetsItsEdgeSquare(t *testing.T) {
	cases := []struct {
		edge   floatingEdge
		square [4]float32
	}{
		{edgeLeft, [4]float32{0, 1, 1, 0}},
		{edgeRight, [4]float32{1, 0, 0, 1}},
		{edgeTop, [4]float32{0, 0, 1, 1}},
		{edgeBottom, [4]float32{1, 1, 0, 0}},
		{edgeNone, [4]float32{1, 1, 1, 1}},
	}
	for _, tc := range cases {
		corners := floatingCapsuleCorners(tc.edge)
		for i, want := range tc.square {
			got := corners[i]
			if want == 0 {
				if got != 0 {
					t.Errorf("%v: corner %d = %v, want square", tc.edge, i, got)
				}
				continue
			}
			if got != floatingCapsuleCorner {
				t.Errorf("%v: corner %d = %v, want %v", tc.edge, i, got, floatingCapsuleCorner)
			}
		}
	}
}

// A snapped capsule has half of it past the screen edge, which is why the side
// there is square: the window is what clips the half away, and the view rounds
// only the side that shows.
func TestSnappedCapsuleIsHalfOffScreen(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
	const width = 240
	cases := []struct {
		edge   floatingEdge
		hidden int // DIPs of the bar past the screen edge
	}{
		{edgeLeft, work.X - (capsuleRect(edgeLeft, work, width, 400, 400).X)},
		{edgeRight, capsuleRect(edgeRight, work, width, 400, 400).X + width - (work.X + work.Width)},
		{edgeTop, work.Y - capsuleRect(edgeTop, work, width, 700, 400).Y},
		{edgeBottom, capsuleRect(edgeBottom, work, width, 700, 400).Y + floatingCapsuleHeight - (work.Y + work.Height)},
	}
	for _, tc := range cases {
		if tc.hidden <= 0 {
			t.Errorf("%v: the bar is fully on screen, want half of it past the edge", tc.edge)
		}
		corners := floatingCapsuleCorners(tc.edge)
		// Which corners are square follows the side that is hidden.
		squareCount := 0
		for _, r := range corners {
			if r == 0 {
				squareCount++
			}
		}
		if squareCount != 2 {
			t.Errorf("%v: %d square corners, want the two on the hidden side", tc.edge, squareCount)
		}
	}
}
