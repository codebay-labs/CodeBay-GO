package app

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/gitlog"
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

// TestFloatingSidebarAndBackdropArchitecture proves the activity rail sits on
// the bottommost atmospheric backdrop while both the sidebar drawer and the
// main workspace card float above it with top/bottom insets and a clean gap.
func TestFloatingSidebarAndBackdropArchitecture(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := homeTestApp(t)
			if tc.dark {
				state.appearance = "dark"
				state.systemDark = true
				state.palette = PaletteFor("dark", true).onGround(state.terminalGround())
			} else {
				state.appearance = "light"
				state.palette = PaletteFor("light", false).onGround(state.terminalGround())
			}
			tt := ui.NewTester(state.View, 1280, 820)
			if tc.dark {
				tt.SetDark(true)
			}
			tt.Frame()
			img := tt.Image()
			// The same backdrop on its own, with no panels or their shadows,
			// gives the reference colour the rail must show through to.
			backdrop := ui.NewTester(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(state.windowGround()), s.Align(s.Stretch)).
					Draw(func(p *ui.Painter, r ui.Rect) { state.drawWindowBackdrop(p, r) })
			}, 1280, 820)
			if tc.dark {
				backdrop.SetDark(true)
			}
			backdrop.Frame()
			backdropImg := backdrop.Image()

			drawerMidX := int(activityRailWidth + railWidth/2)
			topMargin := homePixel(img, drawerMidX, 2)
			botMargin := homePixel(img, drawerMidX, 817)
			drawerBody := homePixel(img, drawerMidX, 600)
			drawerStart := int(activityRailWidth + railCardGap)
			if got := homePixel(img, drawerStart+2, 600); !homeNear(got, drawerBody) {
				t.Fatalf("drawer at x=%d = %v, want its body %v", drawerStart+2, got, drawerBody)
			}
			if got := homePixel(img, drawerStart-1, 600); homeNear(got, drawerBody) {
				t.Fatalf("drawer begins before x=%d: pixel there = %v matches body", drawerStart, got)
			}
			gapX := int(activityRailWidth + railWidth + homeColumnGap/2)
			gapPx := homePixel(img, gapX, 600)
			mainCard := homePixel(img, int(activityRailWidth+railWidth+homeColumnGap)+20, 600)

			// The activity rail sits directly on the backdrop: its fill matches
			// the ground beside it at every height, with no right border line.
			for _, y := range []int{120, 400, 700} {
				rail := homePixel(img, 6, y)
				behind := homePixel(backdropImg, 6, y)
				if !homeNear(rail, behind) {
					t.Fatalf("rail at y=%d = %v, want backdrop behind it %v", y, rail, behind)
				}
			}
			edge := homePixel(img, int(activityRailWidth)-1, 400)
			inner := homePixel(img, int(activityRailWidth)-3, 400)
			if !homeNear(edge, inner) {
				t.Fatalf("rail right edge %v differs from its surface %v; divider line remains", edge, inner)
			}

			if homeNear(topMargin, drawerBody) {
				t.Fatalf("drawer top margin %v matches drawer body %v; sidebar is not floating", topMargin, drawerBody)
			}
			if homeNear(botMargin, drawerBody) {
				t.Fatalf("drawer bottom margin %v matches drawer body %v; sidebar is not floating", botMargin, drawerBody)
			}
			if homeNear(gapPx, mainCard) {
				t.Fatalf("gap %v matches main card %v; backdrop is not visible between panels", gapPx, mainCard)
			}
			if !tc.dark && luminance(drawerBody) <= luminance(gapPx) {
				t.Fatalf("light frosted drawer %v should lift brighter than backdrop %v", drawerBody, gapPx)
			}
			if !tc.dark && luminance(mainCard) <= luminance(drawerBody) {
				t.Fatalf("light main card %v should read brighter than frosted drawer %v", mainCard, drawerBody)
			}
		})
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

	gapX := activityRailWidth + railWidth + homeColumnGap/2
	// Drag right past the maximum bound.
	tt.Press(ui.Point{X: gapX, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: gapX + 300, Y: 400})
	tt.Release(ui.Point{X: gapX + 300, Y: 400})
	tt.Frame()
	if state.railWidth != railMaxWidth {
		t.Fatalf("drag right set railWidth = %v, want max %v", state.railWidth, railMaxWidth)
	}

	// Drag left past the minimum bound.
	gapX = activityRailWidth + state.railWidth + homeColumnGap/2
	tt.Press(ui.Point{X: gapX, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: gapX - 400, Y: 400})
	tt.Release(ui.Point{X: gapX - 400, Y: 400})
	tt.Frame()
	if state.railWidth != railMinWidth {
		t.Fatalf("drag left set railWidth = %v, want min %v", state.railWidth, railMinWidth)
	}

	// Drag to an intermediate width.
	gapX = activityRailWidth + state.railWidth + homeColumnGap/2
	tt.Press(ui.Point{X: gapX, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: gapX + 80, Y: 400})
	tt.Release(ui.Point{X: gapX + 80, Y: 400})
	tt.Frame()
	if state.railWidth != railMinWidth+80 {
		t.Fatalf("intermediate drag set railWidth = %v, want %v", state.railWidth, railMinWidth+80)
	}

	// Gap still shows the neutral desk cleanly with no solid border line.
	newGapX := int(activityRailWidth + state.railWidth + homeColumnGap/2)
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

	parsed := gitdiff.ParseUnified("AGENTS.md", "@@ -1,1 +1,1 @@\n-old\n+new\n")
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
			entries:  []wbLogEntry{{repo: &wbRepo{}, commit: gitlog.Commit{Hash: "492e364", Subject: "test"}}},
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
	start := int(activityRailWidth + railCardGap)
	edge := homePixel(img, start-1, 400)
	card := homePixel(img, start+4, 400)
	if homeNear(edge, card) {
		t.Fatalf("collapsed card began before x=%d: edge %v matches card %v", start, edge, card)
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
	cardColor := homePixel(imgOpen, int(activityRailWidth+railWidth+homeColumnGap)+40, 600)
	backdropColor := homePixel(imgOpen, int(activityRailWidth+railWidth+homeColumnGap/2), 600)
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
	midExpandedEdge := homePixel(imgMid, int(activityRailWidth+railWidth+homeColumnGap)-4, 600)
	midCollapsedEdge := homePixel(imgMid, int(activityRailWidth+cardInset+6), 600)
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
	collapsedCard := homePixel(imgCollapsed, int(activityRailWidth+cardInset+6), 600)
	if !homeNear(collapsedCard, cardColor) {
		t.Fatalf("settled collapsed card = %v, want %v", collapsedCard, cardColor)
	}

	// Expand left drawer again and confirm it animates back smoothly.
	state.railCollapsed = false
	tt.Frame()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	imgReopenMid := tt.Image()
	reopenNearRail := homePixel(imgReopenMid, int(activityRailWidth+cardInset+6), 600)
	if homeNear(reopenNearRail, cardColor) {
		t.Fatalf("reopening drawer did not push main card right mid-animation: %v", reopenNearRail)
	}

	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	imgReopenSettled := tt.Image()
	settledGap := homePixel(imgReopenSettled, int(activityRailWidth+railWidth+homeColumnGap/2), 600)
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
