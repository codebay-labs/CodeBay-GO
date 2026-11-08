package app

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestCapsuleRectEmbedsHalfOnEachEdge(t *testing.T) {
	work := snapWork()
	const width = 200
	cases := []struct {
		edge       floatingEdge
		tx, ty     int
		wantX      int
		wantY      int
		wantWidth  int
		wantHeight int
	}{
		// Half of the capsule's width hides past the edge.
		{edgeLeft, 300, 400, -100, 378, width, floatingCapsuleHeight},
		{edgeRight, 1200, 400, 1440 - 100, 378, width, floatingCapsuleHeight},
		{edgeTop, 700, 40, 600, 25 - floatingCapsuleHeight/2, width, floatingCapsuleHeight},
		{edgeBottom, 700, 860, 600, 25 + 855 - floatingCapsuleHeight/2, width, floatingCapsuleHeight},
	}
	for _, tc := range cases {
		got := capsuleRect(tc.edge, work, width, tc.tx, tc.ty)
		if got.X != tc.wantX || got.Y != tc.wantY || got.Width != tc.wantWidth || got.Height != tc.wantHeight {
			t.Errorf("%v: got %+v, want x=%d y=%d %dx%d", tc.edge, got, tc.wantX, tc.wantY, tc.wantWidth, tc.wantHeight)
		}
	}
}

// A capsule on a vertical edge slides along it but never past its ends.
func TestCapsuleRectClampsAlongEdge(t *testing.T) {
	work := snapWork()
	high := capsuleRect(edgeLeft, work, 200, 0, -500)
	if high.Y != work.Y {
		t.Errorf("top clamp: y = %d, want %d", high.Y, work.Y)
	}
	low := capsuleRect(edgeLeft, work, 200, 0, 5000)
	if want := work.Y + work.Height - floatingCapsuleHeight; low.Y != want {
		t.Errorf("bottom clamp: y = %d, want %d", low.Y, want)
	}
	wide := capsuleRect(edgeTop, work, 200, -900, 0)
	if wide.X != work.X {
		t.Errorf("left clamp: x = %d, want %d", wide.X, work.X)
	}
}

// Expanding over a corner keeps every edge of the panel inside the work area.
func TestExpandedRectStaysInsideWorkArea(t *testing.T) {
	work := snapWork()
	capsules := []mygo.Rectangle{
		{X: -100, Y: 25, Width: 200, Height: 44},  // the top-left corner
		{X: 1340, Y: 836, Width: 200, Height: 44}, // the bottom-right corner
		{X: -100, Y: -22, Width: 200, Height: 44}, // the left, above the work area
		{X: 620, Y: 400, Width: 200, Height: 44},  // the middle
		{X: 1240, Y: 300, Width: 200, Height: 44}, // the right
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
	got := expandedRect(mygo.Rectangle{X: 100, Y: 200, Width: 200, Height: 44}, work)
	if got.X != work.X || got.Y != work.Y {
		t.Fatalf("got %+v, want the work area's corner", got)
	}
}

func TestCollapseToKeepsThePanelCentered(t *testing.T) {
	work := snapWork()
	expanded := mygo.Rectangle{X: 530, Y: 92, Width: floatingWidth, Height: floatingHeight}
	got := collapseTo(expanded, edgeLeft, work, 200)
	centerY := expanded.Y + expanded.Height/2
	if want := centerY - floatingCapsuleHeight/2; got.Y != want {
		t.Errorf("capsule y = %d, want %d", got.Y, want)
	}
	if got.X != work.X-200/2 {
		t.Errorf("capsule x = %d, want %d", got.X, work.X-100)
	}
}

// Collapsing and expanding again puts the panel back on screen, whichever edge
// it went to.
func TestCollapseThenExpandRoundTrips(t *testing.T) {
	work := snapWork()
	start := mygo.Rectangle{X: 530, Y: 92, Width: floatingWidth, Height: floatingHeight}
	for _, edge := range []floatingEdge{edgeLeft, edgeRight, edgeTop, edgeBottom} {
		capsule := collapseTo(start, edge, work, 200)
		back := expandFrom(capsule, work)
		if back.Width != start.Width || back.Height != start.Height {
			t.Fatalf("%v: size %+v, want %+v", edge, back, start)
		}
		if back.X < work.X || back.Y < work.Y ||
			back.X+back.Width > work.X+work.Width || back.Y+back.Height > work.Y+work.Height {
			t.Errorf("%v: expanded %+v leaves the work area", edge, back)
		}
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

func TestSnapHighlightCoversTheEdge(t *testing.T) {
	work := snapWork()
	for _, edge := range []floatingEdge{edgeLeft, edgeRight, edgeTop, edgeBottom} {
		rect, ok := snapHighlight(edge, work, 4)
		if !ok {
			t.Fatalf("%v: no highlight", edge)
		}
		if rect.Width <= 0 || rect.Height <= 0 {
			t.Fatalf("%v: empty highlight %+v", edge, rect)
		}
	}
	if _, ok := snapHighlight(edgeNone, work, 4); ok {
		t.Fatal("no edge drew a highlight")
	}
}

func TestFloatingEdgeFromStringRoundTrips(t *testing.T) {
	for _, edge := range []floatingEdge{edgeLeft, edgeRight, edgeTop, edgeBottom, edgeNone} {
		if got := floatingEdgeFromString(edge.String()); got != edge {
			t.Errorf("%v round-tripped to %v", edge, got)
		}
	}
	if got := floatingEdgeFromString("diagonal"); got != edgeNone {
		t.Errorf("unknown edge = %v, want none", got)
	}
}

func TestCapsuleWidthGrowsWithItsText(t *testing.T) {
	short := capsuleWidth("Codex", "已完成")
	long := capsuleWidth("Claude Code", "运行中 125s")
	if short < 96 || short > floatingCapsuleMaxWidth {
		t.Errorf("short width = %d, out of range", short)
	}
	if long <= short {
		t.Errorf("long = %d, want more than short = %d", long, short)
	}
	if long > floatingCapsuleMaxWidth {
		t.Errorf("long = %d, past the cap", long)
	}
	if huge := capsuleWidth("A very long agent name indeed", "待确认"); huge != floatingCapsuleMaxWidth {
		t.Errorf("huge = %d, want %d", huge, floatingCapsuleMaxWidth)
	}
}

func TestOneDisplayHelper(t *testing.T) {
	displays := oneDisplay()
	if len(displays) != 1 || displays[0].Work.Y != 25 {
		t.Fatalf("unexpected displays %+v", displays)
	}
}
