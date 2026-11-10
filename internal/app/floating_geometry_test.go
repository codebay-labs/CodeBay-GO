package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// floatingWork is the work area the geometry tests measure against: a 1440×900
// laptop screen whose work area loses the menu bar.
func floatingWork() mygo.Rectangle {
	return mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
}

// oneDisplay is that screen as the panel sees it: one display, whose work area
// is floatingWork.
func oneDisplay() []floatingDisplay {
	return []floatingDisplay{{
		Frame: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900},
		Work:  mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855},
		Scale: 2,
	}}
}

// The capsule floats free: it is centered on the point given, and only the
// screen's own bounds move it, so nothing snaps it to an edge.
func TestCapsuleRectCentersOnThePoint(t *testing.T) {
	work := floatingWork()
	const width = 200
	cases := []struct {
		name       string
		tx, ty     int
		wantX      int
		wantY      int
		wantWidth  int
		wantHeight int
	}{
		{"middle", 700, 400, 700 - width/2, 400 - floatingCapsuleHeight/2, width, floatingCapsuleHeight},
		{"near the left", 20, 400, 0, 400 - floatingCapsuleHeight/2, width, floatingCapsuleHeight},
		{"near the right", 1430, 400, work.X + work.Width - width, 400 - floatingCapsuleHeight/2, width, floatingCapsuleHeight},
		{"above the work area", 700, 0, 700 - width/2, work.Y, width, floatingCapsuleHeight},
		{"below the work area", 700, 900, 700 - width/2, work.Y + work.Height - floatingCapsuleHeight, width, floatingCapsuleHeight},
	}
	for _, tc := range cases {
		got := capsuleRect(work, width, tc.tx, tc.ty)
		if got.X != tc.wantX || got.Y != tc.wantY || got.Width != tc.wantWidth || got.Height != tc.wantHeight {
			t.Errorf("%s: got %+v, want x=%d y=%d %dx%d", tc.name, got, tc.wantX, tc.wantY, tc.wantWidth, tc.wantHeight)
		}
	}
}

// Expanding over a corner keeps every edge of the panel inside the work area.
func TestExpandedRectStaysInsideWorkArea(t *testing.T) {
	work := floatingWork()
	capsules := []mygo.Rectangle{
		{X: work.X, Y: work.Y, Width: 200, Height: floatingCapsuleHeight},                                                          // the top-left corner
		{X: work.X + work.Width - 200, Y: work.Y + work.Height - floatingCapsuleHeight, Width: 200, Height: floatingCapsuleHeight}, // the bottom-right corner
		{X: work.X, Y: work.Y - floatingCapsuleHeight, Width: 200, Height: floatingCapsuleHeight},                                  // the left, above the work area
		{X: 620, Y: 400, Width: 200, Height: floatingCapsuleHeight},                                                                // the middle
		{X: 1240, Y: 300, Width: 200, Height: floatingCapsuleHeight},                                                               // the right
	}
	for _, capsule := range capsules {
		got := expandedRect(capsule, work)
		if got.Width != floatingWidth || got.Height != floatingHeight {
			t.Fatalf("capsule %+v: size %dx%d, want %dx%d", capsule, got.Width, got.Height, floatingWidth, floatingHeight)
		}
		if got.X < work.X || got.Y < work.Y || got.X+got.Width > work.X+work.Width || got.Y+got.Height > work.Y+work.Height {
			t.Errorf("capsule %+v expands to %+v, outside %+v", capsule, got, work)
		}
	}
}

// A display too small for the panel still yields an origin inside it: the panel
// is drawn from that corner and clipped, rather than half off-screen.
func TestExpandedRectOnSmallDisplay(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 25, Width: 300, Height: 500}
	got := expandedRect(mygo.Rectangle{X: 100, Y: 200, Width: 200, Height: floatingCapsuleHeight}, work)
	if got.X != work.X || got.Y != work.Y {
		t.Fatalf("got %+v, want the work area's corner", got)
	}
}

// Collapsing shrinks the card to the capsule in place: the pill sits over the
// card's center instead of sliding to a screen edge.
func TestCollapseToKeepsThePanelCentered(t *testing.T) {
	work := floatingWork()
	expanded := mygo.Rectangle{X: 530, Y: 92, Width: floatingWidth, Height: floatingHeight}
	got := collapseTo(expanded, work, 200)
	if want := expanded.X + expanded.Width/2 - 200/2; got.X != want {
		t.Errorf("capsule x = %d, want %d", got.X, want)
	}
	if want := expanded.Y + expanded.Height/2 - floatingCapsuleHeight/2; got.Y != want {
		t.Errorf("capsule y = %d, want %d", got.Y, want)
	}
}

// Collapsing and expanding again puts the panel back where it was: the two
// moves are each other's inverse, so the card does not walk across the screen.
func TestCollapseThenExpandRoundTrips(t *testing.T) {
	work := floatingWork()
	start := mygo.Rectangle{X: 530, Y: 92, Width: floatingWidth, Height: floatingHeight}
	capsule := collapseTo(start, work, 200)
	back := expandFrom(capsule, work)
	if back != start {
		t.Fatalf("expanded back to %+v, want %+v", back, start)
	}
	if capsule.X < work.X || capsule.Y < work.Y ||
		capsule.X+capsule.Width > work.X+work.Width || capsule.Y+capsule.Height > work.Y+work.Height {
		t.Errorf("capsule %+v leaves the work area", capsule)
	}
}

func TestDisplayForRectPicksTheScreenItIsOn(t *testing.T) {
	displays := []floatingDisplay{
		{Frame: mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}, Work: mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}},
		{Frame: mygo.Rectangle{X: 1440, Y: 0, Width: 1920, Height: 1080}, Work: mygo.Rectangle{X: 1440, Y: 25, Width: 1920, Height: 1055}},
	}
	cases := []struct {
		rect mygo.Rectangle
		want int
	}{
		{mygo.Rectangle{X: 100, Y: 100, Width: 380, Height: 720}, 0},
		{mygo.Rectangle{X: 2000, Y: 300, Width: 380, Height: 720}, 1},
		// Straddling the seam: the center decides.
		{mygo.Rectangle{X: 1400, Y: 100, Width: 380, Height: 720}, 1},
	}
	for _, tc := range cases {
		got, ok := displayForRect(tc.rect, displays)
		if !ok {
			t.Fatalf("no display for %+v", tc.rect)
		}
		if got.Frame.X != displays[tc.want].Frame.X {
			t.Errorf("%+v landed on %+v, want display %d", tc.rect, got.Frame, tc.want)
		}
	}
}

// A window restored on a screen that is gone comes back inside the one that is
// there.
func TestClampToDisplayBringsLostWindowBack(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1440, Height: 900}
	rect := mygo.Rectangle{X: 3000, Y: 200, Width: floatingWidth, Height: floatingHeight}
	got := clampToDisplay(rect, work)
	if got.X+got.Width > work.X+work.Width || got.Y+got.Height > work.Y+work.Height || got.X < work.X || got.Y < work.Y {
		t.Fatalf("got %+v, outside %+v", got, work)
	}
}

// The capsule is a small pill that holds one mark: its size is fixed, so a long
// agent name or a status line can no longer grow it.
func TestCapsuleIsASmallPill(t *testing.T) {
	if int(floatingCapsuleCorner)*2 != floatingCapsuleHeight {
		t.Errorf("the pill's corner %v is not half its height %d", floatingCapsuleCorner, floatingCapsuleHeight)
	}
	if floatingCapsuleWidth <= floatingCapsuleHeight {
		t.Errorf("the pill is %dx%d, want a capsule wider than it is tall", floatingCapsuleWidth, floatingCapsuleHeight)
	}
	rect := capsuleRect(floatingWork(), floatingCapsuleWidth, 700, 400)
	if rect.Width != floatingCapsuleWidth || rect.Height != floatingCapsuleHeight {
		t.Errorf("capsule is %dx%d, want %dx%d", rect.Width, rect.Height, floatingCapsuleWidth, floatingCapsuleHeight)
	}
}

func TestOneDisplayHelper(t *testing.T) {
	displays := oneDisplay()
	if len(displays) != 1 || displays[0].Work.Y != 25 {
		t.Fatalf("unexpected displays %+v", displays)
	}
}
