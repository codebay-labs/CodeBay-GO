package app

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// homeTestApp is the window on a blank page: one project with a session that
// never got a name and six that did, so "Continue" shows its cap and skips the
// unnamed session.
func homeTestApp(t *testing.T) *App {
	t.Helper()
	settingsTestHome(t)
	state := New()
	state.projectList = []projects.Project{
		{ID: "p1", Name: "Harbor", Path: "/Users/wu/Harbor"},
	}
	state.activeProject = "p1"
	state.sessions["p1"] = []agentsession.AgentSession{
		{
			ID:           "0f1e2d3c-aaaa-bbbb-cccc-0123456789ab",
			ProjectID:    "p1",
			LastActiveAt: time.Now().Add(-30 * time.Minute),
		},
		{
			ID:           "5b5b5b5b-1111-2222-3333-444455556666",
			ProjectID:    "p1",
			Title:        "把首页重做一遍",
			LastActiveAt: time.Now().Add(-time.Hour),
		},
		{
			ID:           "11111111-aaaa-bbbb-cccc-012345678901",
			ProjectID:    "p1",
			Title:        "旧一",
			LastActiveAt: time.Now().Add(-2 * time.Hour),
		},
		{
			ID:           "22222222-aaaa-bbbb-cccc-012345678902",
			ProjectID:    "p1",
			Title:        "旧二",
			LastActiveAt: time.Now().Add(-3 * time.Hour),
		},
		{
			ID:           "33333333-aaaa-bbbb-cccc-012345678903",
			ProjectID:    "p1",
			Title:        "旧三",
			LastActiveAt: time.Now().Add(-4 * time.Hour),
		},
		{
			ID:           "44444444-aaaa-bbbb-cccc-012345678904",
			ProjectID:    "p1",
			Title:        "旧四",
			LastActiveAt: time.Now().Add(-5 * time.Hour),
		},
		{
			ID:           "55555555-aaaa-bbbb-cccc-012345678905",
			ProjectID:    "p1",
			Title:        "旧五",
			LastActiveAt: time.Now().Add(-6 * time.Hour),
		},
	}
	return state
}

// homePixel is one frame pixel, in the window's DIPs.
func homePixel(img *image.RGBA, x, y int) ui.Color {
	p := img.RGBAAt(x, y)
	return ui.RGB(p.R, p.G, p.B)
}

// homeMinIn is the darkest channel value of a patch, so a test can tell ink
// from bare panel without knowing the art's exact tone.
func homeMinIn(img *image.RGBA, x0, y0, x1, y1 int) uint8 {
	min := uint8(255)
	b := img.Bounds()
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
				continue
			}
			if v := img.RGBAAt(x, y).R; v < min {
				min = v
			}
		}
	}
	return min
}

// homeMaxIn is the brightest red channel of a patch, so a dark page can tell
// white ink from its bare ground.
func homeMaxIn(img *image.RGBA, x0, y0, x1, y1 int) uint8 {
	max := uint8(0)
	b := img.Bounds()
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
				continue
			}
			if v := img.RGBAAt(x, y).R; v > max {
				max = v
			}
		}
	}
	return max
}

// homeNear reports whether a pixel matches a colour, allowing for the one or two
// levels an anti-aliased edge can shift.
func homeNear(got ui.Color, want ui.Color) bool {
	diff := func(a, b uint8) int {
		if a > b {
			return int(a - b)
		}
		return int(b - a)
	}
	return diff(got.R, want.R) <= 2 && diff(got.G, want.G) <= 2 && diff(got.B, want.B) <= 2
}

// homeSendPixel is the fill of the round send button, sampled inside its disc
// but clear of the arrow drawn in the middle.
func homeSendPixel(t *testing.T, tt *ui.Tester) ui.Color {
	t.Helper()
	r, ok := tt.Find("发送")
	if !ok {
		t.Fatalf("no send button; texts = %v", tt.Texts())
	}
	return homePixel(tt.Image(), int(r.X)+6, int(r.Y+r.H/2))
}

// TestHomeBlankPageShowsTheCover renders the new-session page in light and dark
// and checks the pieces the spec names, including the controls' accessible names.
func TestHomeBlankPageShowsTheCover(t *testing.T) {
	state := homeTestApp(t)
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	want := []string{
		"一张白纸，从哪儿下笔？",
		"Harbor",
		"/Users/wu/Harbor",
		"主工作区",
		"继续上次",
		"新建工作树",
		"把首页重做一遍",
		"旧四",
	}
	for _, text := range want {
		if !tt.HasText(text) {
			t.Fatalf("light page is missing %q; texts = %v", text, tt.Texts())
		}
	}
	// The unnamed session is left out of both lists. The rail lists every
	// conversation of the project in front, so 旧五 shows there once -- a second
	// time would mean the home list overran its five.
	for _, text := range []string{"本地", "未命名会话"} {
		if tt.HasText(text) {
			t.Fatalf("light page shows %q, which it should leave out; texts = %v", text, tt.Texts())
		}
	}
	if got := countText(tt, "旧五"); got != 1 {
		t.Fatalf("旧五 appears %d times, want once (the rail only); texts = %v", got, tt.Texts())
	}
	for _, label := range []string{"发送", "添加附件", "让 AI 把这段话改写成给 Agent 的提示"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("control %q has no accessible name", label)
		}
	}
	// The desk shows in the gap between the drawer and the middle card; the
	// window's own corner now belongs to the activity rail.
	deskX := int(activityRailWidth + 1 + railWidth + homeColumnGap/2)
	if got := homePixel(tt.Image(), deskX, 400); !homeNear(got, hex(0xEFEFEF)) {
		t.Fatalf("light desk = %v, want #EFEFEF", got)
	}

	// The page has to hold together when the middle card is at its narrowest and
	// widest, the range the spec calls out for the ink wash.
	for _, width := range []int{1220, 1920} {
		tt.SetSize(width, 820)
		tt.Frame()
		if _, ok := tt.Find("一张白纸，从哪儿下笔？"); !ok {
			t.Fatalf("no headline at %d DIPs wide", width)
		}
		if !tt.HasText("/Users/wu/Harbor") {
			t.Fatalf("no path at %d DIPs wide; texts = %v", width, tt.Texts())
		}
	}
	tt.SetSize(1280, 820)
	tt.Frame()

	tt.SetDark(true)
	tt.Frame()
	for _, text := range want {
		if !tt.HasText(text) {
			t.Fatalf("dark page is missing %q; texts = %v", text, tt.Texts())
		}
	}
	if got := homePixel(tt.Image(), deskX, 400); !homeNear(got, hex(0x0F0F0F)) {
		t.Fatalf("dark desk = %v, want #0F0F0F", got)
	}
}

// TestHomeComposerSendButtonFollowsTheDraft types into the composer and watches
// the send button go from quiet grey to ink, in both appearances.
func TestHomeComposerSendButtonFollowsTheDraft(t *testing.T) {
	state := homeTestApp(t)
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if got := homeSendPixel(t, tt); !homeNear(got, hex(0xE5E5E5)) {
		t.Fatalf("light idle send = %v, want #E5E5E5", got)
	}

	chip, ok := tt.Find("主工作区")
	if !ok {
		t.Fatalf("no workspace chip; texts = %v", tt.Texts())
	}
	tt.ClickAt(chip.X+chip.W/2, chip.Y+chip.H+24)
	tt.Type("重做首页")
	if state.draft != "重做首页" {
		t.Fatalf("typed draft = %q; the composer did not take the keystrokes", state.draft)
	}
	tt.Frame()
	if got := homeSendPixel(t, tt); !homeNear(got, hex(0x1A1A1A)) {
		t.Fatalf("light ready send = %v, want #1A1A1A", got)
	}

	// Dark takes its own pair: the quiet disc lifts, the ready disc turns pale.
	state.draft = ""
	tt.SetDark(true)
	tt.Frame()
	if got := homeSendPixel(t, tt); !homeNear(got, hex(0x2A2A2A)) {
		t.Fatalf("dark idle send = %v, want #2A2A2A", got)
	}
	state.draft = "重做首页"
	tt.Frame()
	if got := homeSendPixel(t, tt); !homeNear(got, hex(0xECECEC)) {
		t.Fatalf("dark ready send = %v, want #ECECEC", got)
	}
}

// TestHomeInkOnlyOnTheBlankPageAndFadesWithTheDraft proves the wash is painted
// under the empty page and leaves once the draft has something to say, and that
// it lands on the card's own ground rather than a paper of its own.
func TestHomeInkOnlyOnTheBlankPageAndFadesWithTheDraft(t *testing.T) {
	state := homeTestApp(t)
	if !state.homeShowsInk() {
		t.Fatal("the wash is gone from a blank page")
	}
	if got := state.homeInkTarget(); got != 0 {
		t.Fatalf("ink target = %v with an empty draft, want 0", got)
	}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	// A patch of art clear of every control: the card's left margin, below the
	// top bar and left of the column the controls sit in.
	x0 := int(activityRailWidth+1+cardInset+railWidth+homeColumnGap) + 30
	y0 := int(cardInset) + 192
	ground := state.terminalGround()
	if min := homeMinIn(tt.Image(), x0, y0, x0+120, y0+120); min+20 >= ground.R {
		t.Fatalf("no ink under the blank page: darkest = %d, ground = %d", min, ground.R)
	}

	state.draft = "重做首页"
	if got := state.homeInkTarget(); got != 1 {
		t.Fatalf("ink target = %v with a draft, want 1", got)
	}
	// A frame starts the animation; the clock then runs it out.
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if got := homePixel(tt.Image(), x0+10, y0+10); !homeNear(got, state.terminalGround()) {
		t.Fatalf("light wash did not fade into the card's ground: %v, want %v", got, state.terminalGround())
	}

	// The dark painting is white ink on the same dark ground; the wash needs
	// the clock to fade back in, as it did going out.
	state.draft = ""
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	ground = state.terminalGround()
	if max := homeMaxIn(tt.Image(), x0, y0, x0+120, y0+120); max <= ground.R+20 {
		t.Fatalf("no ink under the dark blank page: brightest = %d, ground = %d", max, ground.R)
	}
	state.draft = "重做首页"
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if got := homePixel(tt.Image(), x0+10, y0+10); !homeNear(got, state.terminalGround()) {
		t.Fatalf("dark wash did not fade into the card's ground: %v, want %v", got, state.terminalGround())
	}
}

// TestMiddleCardKeepsTheTerminalThemesGround proves the middle card is filled
// with the terminal theme's own ground, cover page included: the terminal
// surface and the card around it stay one colour, as they were before the
// redesign, even on a theme whose ground a white panel would frame.
func TestMiddleCardKeepsTheTerminalThemesGround(t *testing.T) {
	state := homeTestApp(t)
	// A solarized light terminal is visibly warmer than the panel: the strip of
	// panel-coloured card left around it was the seam this guards.
	state.settingsValues = map[string]any{
		"terminal": map[string]any{"themes": map[string]any{"light": "solarized-light"}},
	}
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	// A patch of the card's status bar, clear of its texts.
	x := int(activityRailWidth+1+cardInset+railWidth+homeColumnGap) + 8
	y := 820 - int(cardInset) - int(statusBarHeight)/2
	if got := homePixel(tt.Image(), x, y); !homeNear(got, hex(0xFDF6E3)) {
		t.Fatalf("card ground = %v, want the terminal theme's #FDF6E3", got)
	}
	if homeNear(homePixel(tt.Image(), x, y), state.palette.Surface) {
		t.Fatal("the card took the panel colour instead of the terminal's ground")
	}

	// The right column of the merged card is the same ground, not a panel.
	dx := 1280 - int(cardInset) - int(dockWidth)/2
	if got := homePixel(tt.Image(), dx, 400); !homeNear(got, hex(0xFDF6E3)) {
		t.Fatalf("right column ground = %v, want the terminal theme's #FDF6E3", got)
	}
}

// homeDockDivider is the DIP the split's line takes between the columns.
const homeDockDivider = 1

// homeDockArrowStep is the DIP an arrow moves the line by: the split steps 2.5
// units of the theme's spacing, and this app sets the spacing to 4.
const homeDockArrowStep = 10

// homeDockEdge is where the split lays the line between the workspace and a
// dock of the given width in a 1280 DIP window: the card's inner right edge,
// less the dock and the line. It skips the sub-DIP rounding of the card's
// padding and border, so callers scan around it.
func homeDockEdge(dock float32) float32 {
	return 1271 - dock - homeDockDivider
}

// homeLineAt is the column of the split's line near want at y, or -1 when it
// is not there: the palette's separator, within a couple of DIPs, so the ink or
// a text that happens to lie near the line is not mistaken for it.
func homeLineAt(img *image.RGBA, want, y int, line ui.Color) int {
	for x := want - 2; x <= want+2; x++ {
		if homeNear(homePixel(img, x, y), line) {
			return x
		}
	}
	return -1
}

// TestWorkspaceAndDockShareOneCard proves the workspace and the dock are a
// single card: the split's line is all that shows between them, with the card's
// ground rather than the window ground on either side.
func TestWorkspaceAndDockShareOneCard(t *testing.T) {
	state := homeTestApp(t)
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	img := tt.Image()
	edge := homeDockEdge(dockWidth)
	// Below the wash of ink, where the ground is the ground.
	for _, y := range []int{500, 600, 700} {
		x := homeLineAt(img, int(edge), y, state.palette.Separator)
		if x < 0 {
			t.Fatalf("no line between the columns at y=%d (x≈%d)", y, int(edge))
		}
		for _, side := range []int{x - 2, x + 2} {
			if homeNear(homePixel(img, side, y), state.windowGround()) {
				t.Fatalf("window ground shows at %d,%d: the columns are still two cards", side, y)
			}
		}
	}

	// No gutter of window ground a few DIPs wide, the way the old seam strip
	// used to sit between the two cards.
	for _, y := range []int{500, 700} {
		for x := int(edge) - 8; x < int(edge); x++ {
			if homeNear(homePixel(img, x, y), state.windowGround()) {
				t.Fatalf("window ground shows at %d,%d inside the card", x, y)
			}
		}
	}
}

// TestDockSeamStaysOnTheDockEdge proves a drag resizes the dock without carrying
// the line into the page: the line is the split's, laid out between the panes,
// so a drag past the widest dock stops the width at its limit and leaves the
// line on the dock's edge, where it belongs.
func TestDockSeamStaysOnTheDockEdge(t *testing.T) {
	state := homeTestApp(t)
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	edge := homeDockEdge(dockWidth)
	tt.Press(edge, 400)
	tt.Move(edge-400, 400)
	tt.Release(edge-400, 400)
	// The split lays the panes out from the room the frame before it measured,
	// so the card settles one frame after the drag.
	tt.Frame()
	tt.Frame()
	if state.dockWidth != dockMaxWidth {
		t.Fatalf("a 400 DIP drag left set the dock to %v, want its widest %v", state.dockWidth, dockMaxWidth)
	}

	// The line sits where the widened dock ends...
	img := tt.Image()
	want := int(homeDockEdge(dockMaxWidth))
	if homeLineAt(img, want, 400, state.palette.Separator) < 0 {
		t.Fatalf("no line at the dock's edge (x≈%d, y=400)", want)
	}
	// ...and not out in the workspace where the pointer went.
	if x := homeLineAt(img, int(edge)-400, 700, state.palette.Separator); x >= 0 {
		t.Fatalf("the line followed the pointer to x=%d", x)
	}

	// The arrows move the line, and with it the dock, without a drag.
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if got := state.dockWidth; got != dockMaxWidth-homeDockArrowStep {
		t.Fatalf("right arrow set the dock to %v, want %v", got, dockMaxWidth-homeDockArrowStep)
	}
}
