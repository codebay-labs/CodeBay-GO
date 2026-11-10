package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// Expanding a capsule lands the card inside the work area, and collapsing it
// again shrinks it back in place: the two moves the buttons make, checked on a
// display rather than on a window. A capsule near a screen corner must not push
// the card off the screen, and the pill appears over the card's center.
func TestFloatingExpandCollapseOnADisplay(t *testing.T) {
	work := floatingWork()
	displays := []floatingDisplay{{Frame: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}, Work: work}}
	points := []struct {
		name string
		x, y int
	}{
		{"top-left corner", work.X + 20, work.Y + 20},
		{"bottom-right corner", work.X + work.Width - 20, work.Y + work.Height - 20},
		{"middle", work.X + work.Width/2, work.Y + work.Height/2},
	}
	for _, p := range points {
		capsule := capsuleRect(work, 240, p.x, p.y)
		card := expandFrom(capsule, work)
		if card.X < work.X || card.Y < work.Y {
			t.Errorf("%s: card %+v starts outside the work area", p.name, card)
		}
		if card.X+card.Width > work.X+work.Width || card.Y+card.Height > work.Y+work.Height {
			t.Errorf("%s: card %+v ends outside the work area", p.name, card)
		}
		// Back to the capsule: it sits over the card's center, since nothing
		// pulls it to a side any more.
		back := collapseTo(card, work, 240)
		if got, want := back.X+back.Width/2, card.X+card.Width/2; absInt(got-want) > 1 {
			t.Errorf("%s: collapsed center x = %d, want %d", p.name, got, want)
		}
		if got, want := back.Y+back.Height/2, card.Y+card.Height/2; absInt(got-want) > 1 {
			t.Errorf("%s: collapsed center y = %d, want %d", p.name, got, want)
		}
	}
	// The display the card lands on is the one it was expanded over.
	capsule := capsuleRect(work, 240, 300, 400)
	if display, ok := displayForRect(expandFrom(capsule, work), displays); !ok || display.Work != work {
		t.Fatalf("card landed on %+v, want the only display", display)
	}
}
