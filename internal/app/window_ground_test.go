package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestWindowGroundIsThePalettesDesk proves the desk under the cards comes from
// the palette's Canvas: cool slate-lavender in light, deep indigo-slate in dark,
// darker than the cards' own Surface, and unmoved by whatever ground the
// terminal theme asks for.
func TestWindowGroundIsThePalettesDesk(t *testing.T) {
	light := New()
	light.appearance = "light"
	light.palette = PaletteFor("light", false)
	if got := light.windowGround(); got != Light().Canvas {
		t.Fatalf("light desk = %v, want %v", got, Light().Canvas)
	}
	if luminance(light.windowGround()) >= luminance(light.palette.Surface) {
		t.Fatalf("light desk %v is not darker than the cards %v", light.windowGround(), light.palette.Surface)
	}

	dark := New()
	dark.appearance = "dark"
	dark.systemDark = true
	dark.palette = PaletteFor("dark", true)
	if got := dark.windowGround(); got != Dark().Canvas {
		t.Fatalf("dark desk = %v, want %v", got, Dark().Canvas)
	}
	if luminance(dark.windowGround()) >= luminance(dark.palette.Surface) {
		t.Fatalf("dark desk %v is not darker than the cards %v", dark.windowGround(), dark.palette.Surface)
	}

	// A terminal theme moves the terminal's ground, never the desk's.
	acrylic := New()
	acrylic.appearance = "dark"
	acrylic.systemDark = true
	acrylic.palette = PaletteFor("dark", true)
	acrylic.settingsValues = map[string]any{
		"terminal": map[string]any{"themes": map[string]any{"dark": "acrylic-dark"}},
	}
	if acrylic.terminalGround() != hex(0x202020) {
		t.Fatalf("acrylic ground = %v", acrylic.terminalGround())
	}
	if got := acrylic.windowGround(); got != Dark().Canvas {
		t.Fatalf("the terminal theme moved the desk to %v", got)
	}
}

// The unified sidebar starts at the window edge, contains its native title
// row, and leaves a clean splitter gap before the content.
func TestFloatingSidebarAndBackdropArchitecture(t *testing.T) {
	for _, dark := range []bool{false, true} {
		state := homeTestApp(t)
		if dark {
			state.appearance = "dark"
			state.systemDark = true
			state.palette = Dark()
		} else {
			state.appearance = "light"
			state.palette = Light()
		}
		tt := ui.NewTester(state.View, 1280, 820)
		tt.SetDark(dark)
		tt.Frame()
		img := tt.Image()
		if !homeNear(homePixel(img, 6, 600), state.palette.Drawer) {
			t.Fatal("sidebar does not start at window edge")
		}
		if !tt.HasText("Studio") {
			t.Fatal("missing Studio mode header")
		}
		if rect, ok := tt.Find("调整侧边栏宽度"); !ok || rect.X < railWidth-2 || rect.X > railWidth+2 {
			t.Fatalf("unexpected splitter: %+v", rect)
		}
	}
}

// TestDrawerSplitResizesWithinBoundsAndResets verifies that dragging the gap
// between the floating sidebar card and the main workspace card resizes the
// sidebar smoothly, clamps to [railMinWidth, railMaxWidth], and keeps the
// atmospheric backdrop visible without a divider line.
func TestDrawerSplitResizesWithinBoundsAndResets(t *testing.T) {
	state := homeTestApp(t)
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	gapX := railWidth + homeColumnGap/2
	// Drag right past the maximum bound.
	tt.Press(ui.Point{X: gapX, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: gapX + 300, Y: 400})
	tt.Release(ui.Point{X: gapX + 300, Y: 400})
	tt.Frame()
	if state.railWidth != railMaxWidth {
		t.Fatalf("drag right set railWidth = %v, want max %v", state.railWidth, railMaxWidth)
	}

	// Drag left past the minimum bound.
	gapX = state.railWidth + homeColumnGap/2
	tt.Press(ui.Point{X: gapX, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: gapX - 400, Y: 400})
	tt.Release(ui.Point{X: gapX - 400, Y: 400})
	tt.Frame()
	if state.railWidth != railMinWidth {
		t.Fatalf("drag left set railWidth = %v, want min %v", state.railWidth, railMinWidth)
	}

	// Drag to an intermediate width.
	gapX = state.railWidth + homeColumnGap/2
	tt.Press(ui.Point{X: gapX, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: gapX + 80, Y: 400})
	tt.Release(ui.Point{X: gapX + 80, Y: 400})
	tt.Frame()
	if state.railWidth != railMinWidth+80 {
		t.Fatalf("intermediate drag set railWidth = %v, want %v", state.railWidth, railMinWidth+80)
	}

	// Gap still shows the neutral desk cleanly with no solid border line.
	newGapX := int(state.railWidth + homeColumnGap/2)
	img := tt.Image()
	gapPx := homePixel(img, newGapX, 600)
	mainPx := homePixel(img, newGapX+20, 600)
	if homeNear(gapPx, mainPx) {
		t.Fatalf("gap %v after resize matches main card %v", gapPx, mainPx)
	}
}

// TestDiffViewersFollowDarkAppearanceSwitch proves cached editor.DiffState
// instances (main diff viewer, Agent split diff, and Git log inline diff)
// update their theme immediately when toggling light -> dark -> light, instead
// of staying stuck on a white light-mode surface in dark mode.
func TestDiffViewersFollowDarkAppearanceSwitch(t *testing.T) {
	state := New()
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())

	parsed := protocol.ParseGitUnified("AGENTS.md", "@@ -1,1 +1,1 @@\n-old\n+new\n")
	patch := &parsed

	// Seed all three cached DiffStates while in light mode.
	state.diff = patch
	mainDiff := state.diffViewer()
	if luminance(mainDiff.Theme.Background) < 200 {
		t.Fatalf("initial light diff background = %v, want light", mainDiff.Theme.Background)
	}

	tab := &Tab{ID: "t1", agentSplitDiff: patch, agentSplitDiffPath: "AGENTS.md"}
	splitDiff := state.agentSplitDiffViewer(tab)
	if luminance(splitDiff.Theme.Background) < 200 {
		t.Fatalf("initial light split diff background = %v, want light", splitDiff.Theme.Background)
	}

	inlineDiff := &editor.DiffState{Layout: editor.DiffUnified, Theme: state.readOnlyEditorTheme()}
	inlineDiff.SetPatch(editorPatch(patch))
	wb := &workbench{
		log: &wbLog{
			selected: 0,
			entries:  []wbLogEntry{{repo: &wbRepo{}, commit: protocol.GitCommit{Hash: "492e364", Subject: "test"}}},
			detail: &wbCommitDetail{
				hash:        "492e364",
				inlinePath:  "AGENTS.md",
				inlinePatch: patch,
				inlineDiff:  inlineDiff,
			},
		},
	}
	state.workbench = wb

	// Switch to dark mode and verify every cached viewer refreshes to dark ground.
	state.appearance = "dark"
	state.systemDark = true
	state.palette = PaletteFor("dark", true).onGround(state.terminalGround())

	if bg := state.diffViewer().Theme.Background; luminance(bg) > 50 {
		t.Fatalf("main diff viewer stayed light after switching to dark: %v", bg)
	}
	if bg := state.agentSplitDiffViewer(tab).Theme.Background; luminance(bg) > 50 {
		t.Fatalf("agent split diff viewer stayed light after switching to dark: %v", bg)
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(state.palette.Theme())
		state.wbLogDetailsColumn(wb.log)
	}, 420, 600)
	tt.SetDark(true)
	tt.Frame()
	if bg := inlineDiff.Theme.Background; luminance(bg) > 50 {
		t.Fatalf("git log inline diff stayed light after switching to dark: %v", bg)
	}
}

func TestCollapsedRailKeepsCardInset(t *testing.T) {
	state := homeTestApp(t)
	state.railCollapsed = true
	state.appearance = "light"
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	img := tt.Image()
	// The Agent content card now reaches the leftmost usable window edge;
	// only the system titlebar controls are reserved.
	left := homePixel(img, 10, 400)
	card := homePixel(img, 70, 400)
	// A subtle home-ink gradient may vary at these two coordinates, but a
	// separate rail surface has a materially different ground.
	if int(max(left.R, card.R)-min(left.R, card.R)) > 12 || int(max(left.G, card.G)-min(left.G, card.G)) > 12 || int(max(left.B, card.B)-min(left.B, card.B)) > 12 {
		t.Fatalf("collapsed left edge still reserved for a rail: %v != %v", left, card)
	}
	reveal, ok := tt.Find("展开侧边栏")
	if !ok || reveal.X < 60 || reveal.X > 115 {
		t.Error("collapsed mode has no titlebar reveal", reveal)
	}
	if _, ok := tt.Find("Crew · 消息"); ok {
		t.Fatal("legacy rail still present")
	}
}

// TestPaneCollapseKeepsMainSubtreeAndAnimatesSmoothly verifies that collapsing
// and expanding either the left drawer or the right dock animates smoothly over
// time instead of snapping abruptly, and settles cleanly at both endpoints.
func TestPaneCollapseKeepsMainSubtreeAndAnimatesSmoothly(t *testing.T) {
	state := homeTestApp(t)
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()

	// Capture settled card color and backdrop color.
	imgOpen := tt.Image()
	cardColor := homePixel(imgOpen, int(railWidth+homeColumnGap)+40, 600)
	backdropColor := homePixel(imgOpen, int(railWidth+homeColumnGap/2), 600)
	if homeNear(cardColor, backdropColor) {
		t.Fatalf("setup invalid: card %v matches backdrop %v", cardColor, backdropColor)
	}

	// Collapse left drawer and advance halfway through the 180ms slide.
	state.railCollapsed = true
	tt.Frame()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	imgMid := tt.Image()
	// Mid-slide, the main card should have moved left past its expanded left edge,
	// while the collapsed left edge still shows the sliding drawer rather than the card.
	midExpandedEdge := homePixel(imgMid, int(railWidth+homeColumnGap)-4, 600)
	midCollapsedEdge := homePixel(imgMid, int(cardInset+6), 600)
	if !homeNear(midExpandedEdge, cardColor) {
		t.Fatalf("expected main card to slide left during rail collapse; pixel at old edge = %v, card = %v", midExpandedEdge, cardColor)
	}
	if homeNear(midCollapsedEdge, cardColor) {
		t.Fatalf("rail snapped instantly to collapsed instead of animating; pixel at collapsed edge = %v, card = %v", midCollapsedEdge, cardColor)
	}

	// After the slide finishes, the drawer is fully collapsed with cardInset gap.
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	imgCollapsed := tt.Image()
	collapsedCard := homePixel(imgCollapsed, int(cardInset+6), 600)
	if !homeNear(collapsedCard, cardColor) {
		t.Fatalf("settled collapsed card = %v, want %v", collapsedCard, cardColor)
	}

	// Expand left drawer again and confirm it animates back smoothly.
	state.railCollapsed = false
	tt.Frame()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	imgReopenMid := tt.Image()
	reopenNearRail := homePixel(imgReopenMid, int(cardInset+6), 600)
	if homeNear(reopenNearRail, cardColor) {
		t.Fatalf("reopening drawer did not push main card right mid-animation: %v", reopenNearRail)
	}

	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	imgReopenSettled := tt.Image()
	settledGap := homePixel(imgReopenSettled, int(railWidth+homeColumnGap/2), 600)
	if homeNear(settledGap, cardColor) {
		t.Fatalf("reopened drawer did not settle at railWidth: gap = %v, card = %v", settledGap, cardColor)
	}

	// Now collapse and reopen the right dock and verify the 1px separator disappears
	// when collapsed and returns at homeDockEdge when reopened.
	state.dockCollapsed = true
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	imgDockClosed := tt.Image()
	edge := int(homeDockEdge(state.dockWidth))
	closedAtEdge := homePixel(imgDockClosed, edge, 600)
	if !homeNear(closedAtEdge, cardColor) {
		t.Fatalf("collapsed dock left separator at x=%d: got %v, want card %v", edge, closedAtEdge, cardColor)
	}

	state.dockCollapsed = false
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	imgDockOpen := tt.Image()
	openAtEdge := homePixel(imgDockOpen, edge, 600)
	if !homeNear(openAtEdge, state.palette.Separator) {
		t.Fatalf("reopened dock separator at x=%d = %v, want %v", edge, openAtEdge, state.palette.Separator)
	}
}
