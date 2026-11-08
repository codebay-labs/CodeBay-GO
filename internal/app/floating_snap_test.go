package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// oneDisplay is a 1440×900 laptop screen whose work area loses the menu bar.
func oneDisplay() []floatingDisplay {
	return []floatingDisplay{{
		Frame: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900},
		Work:  mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855},
		Scale: 2,
	}}
}

// The work area every snap test measures against: no menu bar at the top so the
// numbers stay easy to read.
func snapWork() mygo.Rectangle {
	return mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
}

func snapBody(x, y int) mygo.Rectangle {
	return mygo.Rectangle{X: x, Y: y, Width: 180, Height: 44}
}

func TestSnapEdgeForAllFourSides(t *testing.T) {
	work := snapWork()
	cases := []struct {
		name   string
		px, py int
		body   mygo.Rectangle
		want   floatingEdge
		inside bool
	}{
		// The pointer sits a few DIPs short of a side.
		{"left edge", 20, 400, snapBody(0, 378), edgeLeft, false},
		{"right edge", 1425, 400, snapBody(1330, 378), edgeRight, false},
		{"top edge", 700, 60, snapBody(610, 25), edgeTop, false},
		{"bottom edge", 700, 870, snapBody(610, 836), edgeBottom, false},
		// The pointer went past the side: past the left, past the bottom.
		{"past the left", -6, 400, snapBody(-20, 378), edgeLeft, true},
		{"past the bottom", 700, 886, snapBody(610, 860), edgeBottom, true},
		// Far from every side: the capsule floats free.
		{"middle", 700, 450, snapBody(610, 428), edgeNone, false},
		// Exactly on the threshold reaches the edge; one past it does not.
		{"threshold", 48, 450, snapBody(28, 428), edgeLeft, false},
		{"past threshold", 49, 450, snapBody(49, 428), edgeNone, false},
	}
	for _, tc := range cases {
		got := snapEdgeFor(tc.px, tc.py, tc.body, work, floatingSnapThreshold)
		if got.Edge != tc.want {
			t.Errorf("%s: edge = %v, want %v", tc.name, got.Edge, tc.want)
			continue
		}
		if got.Inside != tc.inside {
			t.Errorf("%s: inside = %v, want %v", tc.name, got.Inside, tc.inside)
		}
	}
}

// A corner drag where both sides are equally close keeps the capsule's width on
// screen, so the vertical side wins.
func TestSnapEdgeForCornerPrefersVertical(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1000, Height: 800}
	got := snapEdgeFor(10, 10, mygo.Rectangle{X: 0, Y: 0, Width: 180, Height: 44}, work, 48)
	if got.Edge != edgeLeft {
		t.Fatalf("corner edge = %v, want left", got.Edge)
	}
}

// The body touching the edge counts even when the pointer sits further inside,
// which is what a window dragged by its header looks like.
func TestSnapEdgeForBodyReachingEdge(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1000, Height: 800}
	got := snapEdgeFor(40, 400, mygo.Rectangle{X: 0, Y: 378, Width: 140, Height: 44}, work, 48)
	if got.Edge != edgeLeft {
		t.Fatalf("edge = %v, want left (the body touches)", got.Edge)
	}
}
