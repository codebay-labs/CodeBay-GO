package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// Expanding a capsule of every edge lands the card inside the work area, and
// collapsing it again keeps its center along the edge: the two moves the
// buttons make, checked on a display rather than on a window.
func TestFloatingExpandCollapseOnADisplay(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
	displays := []floatingDisplay{{Frame: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}, Work: work}}
	for _, edge := range []floatingEdge{edgeLeft, edgeRight, edgeTop, edgeBottom} {
		capsule := capsuleRect(edge, work, 240, work.X+work.Width/2, work.Y+work.Height/2)
		card := expandFrom(capsule, work)
		if card.X < work.X || card.Y < work.Y {
			t.Errorf("%v: card %+v starts outside the work area", edge, card)
		}
		if card.X+card.Width > work.X+work.Width || card.Y+card.Height > work.Y+work.Height {
			t.Errorf("%v: card %+v ends outside the work area", edge, card)
		}
		// Back to the capsule: on a vertical edge it slides along it to the
		// card's center, and on a horizontal one it stays pinned to the edge and
		// tracks the card along it instead.
		back := collapseTo(card, edge, work, 240)
		switch edge {
		case edgeLeft, edgeRight:
			if got, want := back.Y+back.Height/2, card.Y+card.Height/2; absInt(got-want) > floatingCapsuleHeight {
				t.Errorf("%v: collapsed center %d, want near %d", edge, got, want)
			}
		case edgeTop:
			if back.Y != work.Y-floatingCapsuleHeight/2 {
				t.Errorf("top: capsule y = %d, want pinned to the edge", back.Y)
			}
			if got, want := back.X+back.Width/2, card.X+card.Width/2; absInt(got-want) > 1 {
				t.Errorf("top: capsule center x = %d, want %d", got, want)
			}
		case edgeBottom:
			if want := work.Y + work.Height - floatingCapsuleHeight/2; back.Y != want {
				t.Errorf("bottom: capsule y = %d, want %d", back.Y, want)
			}
			if got, want := back.X+back.Width/2, card.X+card.Width/2; absInt(got-want) > 1 {
				t.Errorf("bottom: capsule center x = %d, want %d", got, want)
			}
		}
	}
	// The display the card lands on is the one it was expanded over.
	if display, ok := displayForRect(expandFrom(capsuleRect(edgeLeft, work, 240, 300, 400), work), displays); !ok || display.Work != work {
		t.Fatalf("card landed on %+v, want the only display", display)
	}
}
