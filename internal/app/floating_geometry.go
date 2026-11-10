package app

import (
	"github.com/egoist/mygo"
)

// The panel's sizes, in DIPs. The window is a phone's, so the view reflows
// inside a fixed height whatever the screen: the constants are the whole
// geometry, and the only place to change it.
const (
	floatingWidth  int     = 380
	floatingHeight int     = 720
	floatingCorner float32 = 30
	// The collapsed window is a small pill that holds one agent's mark and no
	// words: 60 by 36, with the corner half the height, so both of its ends are
	// round and the mark sits in the middle of the plate.
	floatingCapsuleWidth  int     = 60
	floatingCapsuleHeight int     = 36
	floatingCapsuleCorner float32 = 18
	// floatingCapsuleMark is the size of the agent's icon inside the pill.
	floatingCapsuleMark float32 = 20
	// floatingDragSlop is how far the pointer must move before a press on the
	// bar counts as a drag rather than a click that opens the card.
	floatingDragSlop         float32 = 4
	floatingDragBarHeight    float32 = 14
	floatingComposerHeight   float32 = 92
	floatingStatusHeight     float32 = 24
	floatingMinExpandedWidth int     = floatingWidth
	floatingMinExpandedH     int     = floatingHeight
)

// floatingPhase is the window's state machine — the one thing that decides
// what the view draws and what a drag means.
type floatingPhase uint8

const (
	// phaseCollapsed is the capsule: a small pill that floats where it was left.
	phaseCollapsed floatingPhase = iota
	// phaseExpanded is the panel, full height.
	phaseExpanded
	// phaseDragging is the capsule under the pointer, not yet released.
	phaseDragging
	// phaseSettled is the capsule after a drag settled: it stays where it was
	// let go. It behaves as the collapsed one does.
	phaseSettled
)

// floatingState is everything the panel remembers: the machine and where it was
// last drawn.
type floatingState struct {
	phase floatingPhase
	// x, y are the anchor the view uses: a top-left corner while expanded, and
	// the capsule's top-left while collapsed. Both live in screen DIPs.
	x, y int
}

// rectangle is a display's bounds or work area, in mygo's screen space.
func rectangle(r mygo.Rectangle) (x, y, w, h int) {
	return r.X, r.Y, r.Width, r.Height
}

// floatingDisplay is one screen the panel can live on.
type floatingDisplay struct {
	// Frame is the whole screen; Work is what the Dock and menu bar leave.
	Frame mygo.Rectangle
	Work  mygo.Rectangle
	// Scale is the backing scale, kept for hit tests in pixels if needed.
	Scale float64
}

// clamp returns v held between lo and hi, with lo winning an empty range so a
// screen smaller than the window still yields a usable origin.
func clamp(v, lo, hi int) int {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// expandedSize is the panel's size.
func expandedSize() (w, h int) { return floatingWidth, floatingHeight }

// expandedRect centers the panel over anchor — the capsule feeding it — and
// keeps every edge inside the display's work area, so expanding next to a
// screen corner never puts half the panel off-screen.
func expandedRect(anchor mygo.Rectangle, display mygo.Rectangle) mygo.Rectangle {
	w, h := expandedSize()
	x := anchor.X + (anchor.Width-w)/2
	y := anchor.Y + (anchor.Height-h)/2
	maxX := display.X + display.Width - w
	maxY := display.Y + display.Height - h
	return mygo.Rectangle{X: clamp(x, display.X, maxX), Y: clamp(y, display.Y, maxY), Width: w, Height: h}
}

// capsuleRect is where the capsule sits: centered on the point given, in screen
// coordinates, and kept inside the work area so it never leaves the screen. It
// floats free — nothing pulls it to a screen edge.
func capsuleRect(display mygo.Rectangle, width, targetX, targetY int) mygo.Rectangle {
	h := floatingCapsuleHeight
	x := clamp(targetX-width/2, display.X, display.X+display.Width-width)
	y := clamp(targetY-h/2, display.Y, display.Y+display.Height-h)
	return mygo.Rectangle{X: x, Y: y, Width: width, Height: h}
}

// displayForRect picks the display a window belongs to: the one its center
// falls in, else the one it overlaps most, else the first.
func displayForRect(rect mygo.Rectangle, displays []floatingDisplay) (floatingDisplay, bool) {
	if len(displays) == 0 {
		return floatingDisplay{}, false
	}
	cx := rect.X + rect.Width/2
	cy := rect.Y + rect.Height/2
	for _, d := range displays {
		if cx >= d.Frame.X && cx < d.Frame.X+d.Frame.Width && cy >= d.Frame.Y && cy < d.Frame.Y+d.Frame.Height {
			return d, true
		}
	}
	best, bestArea := displays[0], 0
	for _, d := range displays {
		if area := overlapArea(rect, d.Frame); area > bestArea {
			best, bestArea = d, area
		}
	}
	return best, true
}

// overlapArea is the area two rectangles share; zero when they do not meet.
func overlapArea(a, b mygo.Rectangle) int {
	x := minInt(a.X+a.Width, b.X+b.Width) - maxInt(a.X, b.X)
	y := minInt(a.Y+a.Height, b.Y+b.Height) - maxInt(a.Y, b.Y)
	if x <= 0 || y <= 0 {
		return 0
	}
	return x * y
}

// clampToDisplay moves rect inside display if it fits, and otherwise pins its
// top-left corner to the display's, so a window captured on a screen that is
// gone comes back where the user can see it.
func clampToDisplay(rect, display mygo.Rectangle) mygo.Rectangle {
	maxX := display.X + display.Width - rect.Width
	maxY := display.Y + display.Height - rect.Height
	rect.X = clamp(rect.X, display.X, maxX)
	rect.Y = clamp(rect.Y, display.Y, maxY)
	return rect
}

// collapseTo turns an expanded panel into the capsule, centered where the panel
// was: the capsule appears to shrink in place, and expanding it again lands the
// card back over the same spot.
func collapseTo(expanded mygo.Rectangle, work mygo.Rectangle, width int) mygo.Rectangle {
	centerX := expanded.X + expanded.Width/2
	centerY := expanded.Y + expanded.Height/2
	return capsuleRect(work, width, centerX, centerY)
}

// expandFrom turns a capsule into the panel, over the display it belongs to.
func expandFrom(capsule mygo.Rectangle, work mygo.Rectangle) mygo.Rectangle {
	return expandedRect(capsule, work)
}

// dragBody is the window rectangle a drag shows: the capsule centered under
// the pointer, clamped to the display so it never leaves the screen mid-drag.
// Nothing else happens on release: it stays where it was let go.
func dragBody(pointerX, pointerY int, width int, work mygo.Rectangle) mygo.Rectangle {
	return capsuleRect(work, width, pointerX, pointerY)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
