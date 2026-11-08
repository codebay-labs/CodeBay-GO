package app

import (
	"math"

	"github.com/egoist/mygo"
)

// The panel's sizes, in DIPs. The window is a phone's, so the view reflows
// inside a fixed height whatever the screen: the constants are the whole
// geometry, and the only place to change it.
const (
	floatingWidth           int     = 380
	floatingHeight          int     = 720
	floatingCorner          float32 = 30
	floatingCapsuleHeight   int     = 44
	floatingCapsuleMaxWidth int     = 320
	floatingCapsuleCorner   float32 = 22
	// capsuleIconRoom is the space the snackbar's glyph and the expand chevron
	// take on the bar's far side.
	capsuleIconRoom float32 = 40
	// floatingDragSlop is how far the pointer must move before a press on the
	// bar counts as a drag rather than a click that opens the card.
	floatingDragSlop         float32 = 4
	floatingSnapThreshold    int     = 48
	floatingDragBarHeight    float32 = 14
	floatingComposerHeight   float32 = 92
	floatingStatusHeight     float32 = 24
	floatingMinExpandedWidth int     = floatingWidth
	floatingMinExpandedH     int     = floatingHeight
)

// floatingEdge names the screen side a capsule is attached to.
type floatingEdge uint8

const (
	edgeNone floatingEdge = iota
	edgeLeft
	edgeRight
	edgeTop
	edgeBottom
)

func (e floatingEdge) String() string {
	switch e {
	case edgeLeft:
		return "left"
	case edgeRight:
		return "right"
	case edgeTop:
		return "top"
	case edgeBottom:
		return "bottom"
	}
	return "none"
}

// floatingEdgeFromString parses a stored edge, edgeNone for anything else.
func floatingEdgeFromString(s string) floatingEdge {
	switch s {
	case "left":
		return edgeLeft
	case "right":
		return edgeRight
	case "top":
		return edgeTop
	case "bottom":
		return edgeBottom
	}
	return edgeNone
}

// floatingPhase is the window's state machine — the one thing that decides
// what the view draws and what a drag means.
type floatingPhase uint8

const (
	// phaseCollapsed is the capsule: a short bar pinned to an edge.
	phaseCollapsed floatingPhase = iota
	// phaseExpanded is the panel, full height.
	phaseExpanded
	// phaseDragging is the capsule under the pointer, not yet released.
	phaseDragging
	// phaseSnapped is the capsule after a drag settled: attached to an edge, or
	// free where it was let go. It behaves as the collapsed one does.
	phaseSnapped
)

// floatingState is everything the panel remembers: the machine, the edge it is
// attached to while collapsed, and where it was last dragged.
type floatingState struct {
	phase floatingPhase
	edge  floatingEdge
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

// floatingCapsuleCorners gives the bar its four corner radii, clockwise from
// the top-left: the side past the screen edge is square, so the capsule reads
// as one piece with that edge.
func floatingCapsuleCorners(edge floatingEdge) [4]float32 {
	r := floatingCapsuleCorner
	// Both ends are round, on every edge: a capsule is a capsule. The side that
	// is past the screen edge is simply not seen, and squaring it there made the
	// bar an olive with a point.
	return [4]float32{r, r, r, r}
}

// capsuleWidth is how wide the capsule is for a name and a status: the bar
// grows with its text up to a cap, so "运行中 12s" is never cut off.
func capsuleWidth(name, status string) int {
	// A CJK glyph is two of the Latin ones it sits beside, so the estimate
	// counts those twice: 9 DIPs a Latin glyph at 13pt bold, 7 for the 12.5pt
	// status, which is the measure the rendered capsules use. The dot, the
	// gaps, the row's padding and the expand button take a fixed 76.
	width := 96 + textEstimate(name, 12) + textEstimate(status, 10)
	if width < 96 {
		width = 96
	}
	if width > floatingCapsuleMaxWidth {
		width = floatingCapsuleMaxWidth
	}
	return width
}

// textEstimate is the rough width of s drawn at perGlyph DIPs a Latin glyph,
// with the wide glyphs of CJK counted twice, which is how they are laid out.
func textEstimate(s string, perGlyph int) int {
	width := 0
	for _, r := range s {
		if r == ' ' {
			width += perGlyph / 2
			continue
		}
		if isWide(r) {
			width += perGlyph * 2
			continue
		}
		width += perGlyph
	}
	return width
}

// isWide reports whether r takes two cells: the CJK blocks and the fullwidth
// forms, which is every wide glyph the panel's text can hold.
func isWide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // Hangul Jamo
		r >= 0x2E80 && r <= 0x303E, // CJK radicals, Kangxi, CJK symbols
		r >= 0x3041 && r <= 0x33FF, // Hiragana, Katakana, CJK compatibility
		r >= 0x3400 && r <= 0x4DBF, // CJK extension A
		r >= 0x4E00 && r <= 0x9FFF, // CJK unified ideographs
		r >= 0xA000 && r <= 0xA4CF, // Yi
		r >= 0xAC00 && r <= 0xD7A3, // Hangul syllables
		r >= 0xF900 && r <= 0xFAFF, // CJK compatibility ideographs
		r >= 0xFE30 && r <= 0xFE6F, // CJK compatibility forms
		r >= 0xFF00 && r <= 0xFF60, // fullwidth forms
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1F64F, // emoji
		r >= 0x1F900 && r <= 0x1F9FF:
		return true
	}
	return false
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

// capsuleRect is where the capsule sits for an edge: half off the screen, its
// long side along the edge and centered on target along that edge. target is
// the point (in screen coordinates) the capsule should center on.
func capsuleRect(edge floatingEdge, display mygo.Rectangle, width int, targetX, targetY int) mygo.Rectangle {
	h := floatingCapsuleHeight
	embedded := width / 2
	switch edge {
	case edgeLeft:
		x := display.X - embedded
		y := clamp(targetY-h/2, display.Y, display.Y+display.Height-h)
		return mygo.Rectangle{X: x, Y: y, Width: width, Height: h}
	case edgeRight:
		x := display.X + display.Width - embedded
		y := clamp(targetY-h/2, display.Y, display.Y+display.Height-h)
		return mygo.Rectangle{X: x, Y: y, Width: width, Height: h}
	case edgeTop:
		y := display.Y - h/2
		x := clamp(targetX-width/2, display.X, display.X+display.Width-width)
		return mygo.Rectangle{X: x, Y: y, Width: width, Height: h}
	case edgeBottom:
		y := display.Y + display.Height - h/2
		x := clamp(targetX-width/2, display.X, display.X+display.Width-width)
		return mygo.Rectangle{X: x, Y: y, Width: width, Height: h}
	}
	// No edge: a free-floating capsule at the pointer.
	x := clamp(targetX-width/2, display.X, display.X+display.Width-width)
	y := clamp(targetY-h/2, display.Y, display.Y+display.Height-h)
	return mygo.Rectangle{X: x, Y: y, Width: width, Height: h}
}

// snapCandidate is the nearest edge within reach of a drag.
type snapCandidate struct {
	Edge floatingEdge
	// Dist is how far the pointer rests from that side, never negative.
	Dist int
	// Inside reports that the pointer itself went past the side, which is what
	// dragging a window half off the screen looks like.
	Inside bool
}

// snapEdgeFor reports which screen edge a dragged capsule would snap to.
//
// Each side is measured twice: from the pointer, and from the capsule body —
// a window dragged by its header is flush against an edge while the pointer
// rests well inside it. The nearer of the two counts, so a body laid against
// a side always reaches it. The nearest side within threshold wins, and none
// when every side is further.
func snapEdgeFor(pointerX, pointerY int, body mygo.Rectangle, work mygo.Rectangle, threshold int) snapCandidate {
	if threshold <= 0 {
		threshold = floatingSnapThreshold
	}
	// distance measures how far in from a side an edge sits: from the pointer
	// and from the body, the nearer of the two. inside says the pointer itself
	// went past the side.
	distance := func(pointerEdge, bodyEdge int) (dist int, inside bool) {
		inside = pointerEdge < 0
		dist = pointerEdge
		if bodyEdge < dist {
			dist = bodyEdge
		}
		if dist < 0 {
			dist = 0
		}
		return dist, inside
	}
	left, leftInside := distance(pointerX-work.X, body.X-work.X)
	right, rightInside := distance(work.X+work.Width-pointerX, work.X+work.Width-(body.X+body.Width))
	top, topInside := distance(pointerY-work.Y, body.Y-work.Y)
	bottom, bottomInside := distance(work.Y+work.Height-pointerY, work.Y+work.Height-(body.Y+body.Height))

	sides := []struct {
		edge   floatingEdge
		dist   int
		inside bool
	}{
		{edgeLeft, left, leftInside},
		{edgeRight, right, rightInside},
		{edgeTop, top, topInside},
		{edgeBottom, bottom, bottomInside},
	}
	best := snapCandidate{Edge: edgeNone, Dist: math.MaxInt32}
	for _, s := range sides {
		if s.dist > threshold {
			continue
		}
		// Ties go to the vertical sides: a corner drag reads as left or right,
		// which keeps the capsule's full width on the screen.
		vertical := s.edge == edgeLeft || s.edge == edgeRight
		bestVertical := best.Edge == edgeLeft || best.Edge == edgeRight
		if s.dist < best.Dist || (s.dist == best.Dist && vertical && !bestVertical) {
			best = snapCandidate{Edge: s.edge, Dist: s.dist, Inside: s.inside}
		}
	}
	return best
}

// snapTarget is where a capsule released at body would land for an edge, given
// the display it belongs to.
func snapTarget(edge floatingEdge, work mygo.Rectangle, width, pointerX, pointerY int) mygo.Rectangle {
	return capsuleRect(edge, work, width, pointerX, pointerY)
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

// collapseTo turns an expanded panel into the capsule of an edge, keeping it
// centered where the panel was: the capsule appears to shrink into the edge.
func collapseTo(expanded mygo.Rectangle, edge floatingEdge, work mygo.Rectangle, width int) mygo.Rectangle {
	centerX := expanded.X + expanded.Width/2
	centerY := expanded.Y + expanded.Height/2
	return capsuleRect(edge, work, width, centerX, centerY)
}

// expandFrom turns a capsule into the panel, over the display it belongs to.
func expandFrom(capsule mygo.Rectangle, work mygo.Rectangle) mygo.Rectangle {
	return expandedRect(capsule, work)
}

// dragBody is the window rectangle a drag shows: the capsule centered under
// the pointer, clamped to the display so it never leaves the screen mid-drag.
func dragBody(pointerX, pointerY int, width int, work mygo.Rectangle) mygo.Rectangle {
	return capsuleRect(edgeNone, work, width, pointerX, pointerY)
}

// snapHighlight is the strip the view paints along the edge a release would
// snap to: the full edge, a few DIPs deep.
func snapHighlight(edge floatingEdge, work mygo.Rectangle, depth int) (mygo.Rectangle, bool) {
	switch edge {
	case edgeLeft:
		return mygo.Rectangle{X: work.X, Y: work.Y, Width: depth, Height: work.Height}, true
	case edgeRight:
		return mygo.Rectangle{X: work.X + work.Width - depth, Y: work.Y, Width: depth, Height: work.Height}, true
	case edgeTop:
		return mygo.Rectangle{X: work.X, Y: work.Y, Width: work.Width, Height: depth}, true
	case edgeBottom:
		return mygo.Rectangle{X: work.X, Y: work.Y + work.Height - depth, Width: work.Width, Height: depth}, true
	}
	return mygo.Rectangle{}, false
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
