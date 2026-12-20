package app

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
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
func homePixel(img *image.RGBA, x, y int) s.Color {
	p := img.RGBAAt(x, y)
	return s.RGB(p.R, p.G, p.B)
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
func homeNear(got s.Color, want s.Color) bool {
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
func homeSendPixel(t *testing.T, tt *ui.Tester) s.Color {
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
	// The unified neutral canvas shows in the gap between the floating
	// drawer and the middle card, visibly darker than the white surface card.
	deskX := int(activityRailWidth + railWidth + homeColumnGap/2)
	if got := homePixel(tt.Image(), deskX, 400); luminance(got) >= luminance(state.palette.Surface)-10 {
		t.Fatalf("light backdrop in gap = %v, expected neutral desk darker than card surface", got)
	}

	// The page has to hold together when the middle card is at its narrowest and
	// widest, the range the spec calls out for the ink wash.
	for _, width := range []int{1220, 1920} {
		tt.Resize(float32(width), 820)
		tt.Frame()
		if _, ok := tt.Find("一张白纸，从哪儿下笔？"); !ok {
			t.Fatalf("no headline at %d DIPs wide", width)
		}
		if !tt.HasText("/Users/wu/Harbor") {
			t.Fatalf("no path at %d DIPs wide; texts = %v", width, tt.Texts())
		}
	}
	tt.Resize(1280, 820)
	tt.Frame()

	tt.SetDark(true)
	tt.Frame()
	for _, text := range want {
		if !tt.HasText(text) {
			t.Fatalf("dark page is missing %q; texts = %v", text, tt.Texts())
		}
	}
	if got := homePixel(tt.Image(), deskX, 400); luminance(got) > 40 {
		t.Fatalf("dark backdrop in gap = %v, expected dark atmospheric backdrop", got)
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
	tt.ClickAt(ui.Point{X: chip.X + chip.W/2, Y: chip.Y + chip.H + 24})
	tt.Type("重做首页")
	if state.draft != "重做首页" {
		t.Fatalf("typed draft = %q; the composer did not take the keystrokes", state.draft)
	}
	tt.Frame()
	if got := homeSendPixel(t, tt); !homeNear(got, hex(0x1A1A1A)) {
		t.Fatalf("light ready send = %v, want #1A1A1A", got)
	}

	// Dark takes its own pair: the quiet disc lifts, the ready disc turns pale.
	state.setDraft("")
	tt.SetDark(true)
	tt.Frame()
	if got := homeSendPixel(t, tt); !homeNear(got, hex(0x2A2A2A)) {
		t.Fatalf("dark idle send = %v, want #2A2A2A", got)
	}
	state.setDraft("重做首页")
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
	x0 := int(activityRailWidth+railWidth+homeColumnGap) + 30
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
	state.setDraft("")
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
	x := int(activityRailWidth+railWidth+homeColumnGap) + 8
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
func homeLineAt(img *image.RGBA, want, y int, line s.Color) int {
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
	tt.Press(ui.Point{X: edge, Y: 400}, 0)
	tt.MoveTo(ui.Point{X: edge - 400, Y: 400})
	tt.Release(ui.Point{X: edge - 400, Y: 400})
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

// TestCoverComposesIntoOnePreStartedAgent checks the empty page's agent choice
// is single, and the cover binds only a fresh living ACP tab: a resumed or
// failed tab must draw its own view so its history or error stays visible.
func TestCoverComposesIntoOnePreStartedAgent(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("claudeCode")
	state.toggleAgent("openCode")
	if len(state.draftAgents) != 1 || state.draftAgents[0] != "openCode" {
		t.Fatalf("picker accumulated %v, want exactly one agent", state.draftAgents)
	}
	tab := state.runs.AddBlank("p1", "/Users/wu/Harbor", "新会话 1")
	state.setActiveRun(tab.ID)
	state.runs.AttachCover(tab, "openCode", "OpenCode")
	if state.coverTab() != tab {
		t.Fatal("the blank tab carrying a pre-start is not the cover's session")
	}
	if state.homeDraft() != &tab.agentDraft {
		t.Fatal("the cover must edit the live session's draft")
	}
	tab.agentDraft = "重做首页"
	if state.homeInkTarget() != 1 {
		t.Fatal("the cover's draft must fade the wash")
	}
	tab.agentSession = "ses_live"
	if state.coverTab() != tab {
		t.Fatal("the pre-started session id must keep the cover until send")
	}
	tab.agentStatus = acpservice.StatusFailed
	if state.coverTab() != nil {
		t.Fatal("a failed tab must show its error, not the cover")
	}
	resumed := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(resumed.ID)
	if state.coverTab() != nil {
		t.Fatal("a resumed tab must draw its own view, not the cover")
	}
}

// TestCoverFollowsProjectSwitch pins that the blank page does not keep the old
// project's agent, model menus or workspace pick after the project changes.
func TestCoverFollowsProjectSwitch(t *testing.T) {
	state := homeTestApp(t)
	state.projectList = append(state.projectList, projects.Project{ID: "p2", Name: "Dock", Path: "/Users/wu/Dock"})
	tab := state.runs.AddBlank("p1", "/Users/wu/Harbor", "新会话 1")
	state.setActiveRun(tab.ID)
	state.runs.AttachCover(tab, "openCode", "OpenCode")
	tab.agentConfig = []acp.ConfigOption{{ID: "model", Category: "model", CurrentValue: "old-model"}}
	state.draftWorkspace = "/Users/wu/Harbor-wt"
	state.draftNewWorktree = true

	state.switchProject("p2")
	if state.draftWorkspace != "" || state.draftNewWorktree {
		t.Fatal("a worktree pick must not leak into another project")
	}
	state.retargetCover()
	if tab.ProjectID != "p2" || tab.WorkspacePath != "/Users/wu/Dock" {
		t.Fatalf("cover stayed on %s %s, want p2 /Users/wu/Dock", tab.ProjectID, tab.WorkspacePath)
	}
	if len(tab.agentConfig) != 0 || tab.cover {
		t.Fatal("the old project's menus and pre-start must be dropped")
	}

	// A conversation keeps the project it started in.
	conv := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "x")
	state.setActiveRun(conv.ID)
	state.retargetCover()
	if conv.ProjectID != "p1" {
		t.Fatal("a conversation must not be retargeted")
	}
}

// TestCoverPreStartsInPlaceWithoutNewTab pins the cover contract: the blank
// page pre-starts its agent into its own tab, typing adds no chip, and send
// turns that same tab into the conversation.
func TestCoverPreStartsInPlaceWithoutNewTab(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	state.settingsValues = map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}
	dir, err := os.MkdirTemp("/tmp", "codebay-cover-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 1)}
	listener, err := ipc.Listen(filepath.Join(dir, "daemon.sock"), server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "daemon.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	state.agentRPC = client
	state.ensureCoverSession()
	waitDeadline := time.Now().Add(3 * time.Second)
	for state.coverTab() == nil && time.Now().Before(waitDeadline) {
		state.ensureCoverSession()
		time.Sleep(10 * time.Millisecond)
	}
	tabs := state.runs.List()
	if len(tabs) != 1 {
		t.Fatalf("blank page holds %d tabs, want its one blank tab", len(tabs))
	}
	tab := tabs[0]
	if !tab.cover || !tab.IsAgent() {
		t.Fatal("the blank tab must carry the pre-started session in place")
	}
	if state.coverTab() != tab {
		t.Fatal("the pre-started blank tab is not the cover")
	}
	state.ensureCoverSession()
	*state.homeDraft() = "/"
	state.ensureCoverSession()
	if got := len(state.runs.List()); got != 1 {
		t.Fatalf("typing on the cover made %d tabs, want the same one", got)
	}
	tab.agentStatus = acpservice.StatusReady
	tab.agentSession = "ses_cover_test"
	state.sendCover(tab)
	if tab.cover {
		t.Fatal("send must turn the cover into the conversation")
	}
	if got := len(state.runs.List()); got != 1 {
		t.Fatalf("send opened %d tabs, want the same one", got)
	}
	<-server.started
}

// TestNewSessionButtonsOpenTheBlankPage pins the strip plus and the rail
// pencil: a bare new session lands on the cover, not a conversation.
func TestNewSessionButtonsOpenTheBlankPage(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	state.settingsValues = map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}
	state.newSession(state.projectList[0], "")
	tab := state.runs.Get(state.activeTab)
	if tab == nil || tab.IsAgent() || tab.Term() != nil {
		t.Fatal("a bare new session must land on the blank page")
	}
	if got := len(state.runs.List()); got != 1 {
		t.Fatalf("new session made %d tabs, want one blank", got)
	}
}

// TestRemoteInstalledReconnectsBehindWorkspace pins the remote loading rule:
// a host the daemon was shipped to keeps the workspace (footer progress bar)
// while reconnecting; a first connect or a failure takes the whole page.
func TestRemoteInstalledReconnectsBehindWorkspace(t *testing.T) {
	state := homeTestApp(t)
	state.projectList[0].Remote = "testhost"
	cache, err := remotecache.Open(filepath.Join(t.TempDir(), "cache.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	state.remoteCache = cache
	state.remoteStates = map[string]*remoteConnState{"testhost": {connecting: true, step: "建立隧道", frac: 0.85}}
	// A boot in flight keeps kickRemoteConnect from dialing a real ssh.
	state.remoteBoots = map[string]*remoteBoot{"testhost": {done: make(chan struct{})}}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if _, ok := tt.Find("远程项目"); !ok {
		t.Fatal("a first connect must show the connection page")
	}
	cache.Put("boot", "testhost", "1")
	tt.Frame()
	if _, ok := tt.Find("远程项目"); ok {
		t.Fatal("an installed host must keep the workspace while connecting")
	}
	if _, ok := tt.Find("建立隧道"); !ok {
		t.Fatal("the footer must show the connect progress")
	}
	state.remoteStates["testhost"].err = "boom"
	state.remoteStates["testhost"].connecting = false
	tt.Frame()
	if _, ok := tt.Find("连接失败"); !ok {
		t.Fatal("a failure must bring the connection page back")
	}
}

// TestRemoteProgressOnFreshApp pins the startup crash: a restored remote
// project writes connect state on the first frame, before any bootstrap
// created the host maps.
func TestRemoteProgressOnFreshApp(t *testing.T) {
	a := &App{}
	a.remoteProgress("h", 0.5, "建立隧道")
	if st := a.remoteStates["h"]; st == nil || st.frac != 0.5 || st.step != "建立隧道" {
		t.Fatalf("state = %+v, want the step recorded", st)
	}
}

// TestSessionListsOpenOnDoubleClick checks both conversation lists -- the rail
// and the home's "继续上次" -- stay inert on a single click and open on the
// second: a stray click must not resume a conversation.
func TestSessionListsOpenOnDoubleClick(t *testing.T) {
	state := homeTestApp(t)
	state.settingsValues = map[string]any{"agents": []any{
		"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true},
	}}
	dir, err := os.MkdirTemp("/tmp", "codebay-dbl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 4)}
	listener, err := ipc.Listen(filepath.Join(dir, "daemon.sock"), server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "daemon.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	state.agentRPC = client
	const sesID = "66666666-aaaa-bbbb-cccc-012345678906"
	record := filepath.Join(t.TempDir(), "old-six.jsonl")
	if err := os.WriteFile(record, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileURL := agentsession.FileURLForPath(record)
	// Newest first in the rail, and inside the home's five-row cap: prepend.
	state.sessions["p1"] = append([]agentsession.AgentSession{{
		ID: sesID, ProjectID: "p1", Agent: agentsession.DeepSeek,
		Title: "旧六", LastActiveAt: time.Now(), FileURL: &fileURL,
	}}, state.sessions["p1"]...)
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	// The cover pre-starts into the blank tab, so "nothing opened" means the
	// active tab is still that blank one, not that no tab exists.
	base := state.activeTab
	sesTabs := func() int {
		n := 0
		for _, tab := range state.runs.List() {
			if tab.SessionID == sesID {
				n++
			}
		}
		return n
	}
	rail, ok := tt.Find("旧六")
	if !ok {
		t.Fatalf("no rail row; texts = %v", tt.Texts())
	}
	// The rail row first: nothing runs it yet, so opening it starts a tab.
	tt.ClickAt(ui.Point{X: rail.X + rail.W/2, Y: rail.Y + rail.H/2})
	tt.Frame()
	if state.activeTab != base || sesTabs() != 0 {
		t.Fatalf("single click opened the rail session (active=%q tabs=%d)", state.activeTab, sesTabs())
	}
	// beta.14 ClickAt always sends clicks=1; the second press of a real double
	// click arrives with clicks=2.
	doubleClick(tt, ui.Point{X: rail.X + rail.W/2, Y: rail.Y + rail.H/2})
	if state.activeTab == base || sesTabs() != 1 {
		t.Fatalf("double click did not open the rail session (active=%q tabs=%d)", state.activeTab, sesTabs())
	}
	// The home row opens the same conversation once its tab is closed: still
	// double-click only.
	for _, tab := range state.runs.List() {
		state.closeTab(tab.ID)
	}
	// Closing the last tab collapses the drawer; let its 180ms slide settle
	// before measuring the home row that moves with the card.
	tt.Advance(paneSlideDuration)
	base = state.activeTab
	// Opening the rail session expanded the drawer and moved the card right;
	// measure the home row again after the layout has settled.
	head, ok := tt.Find("继续上次")
	if !ok {
		t.Fatalf("no recent header; texts = %v", tt.Texts())
	}
	homeX := head.X + 60
	homeY := head.Y + head.H + homeRecentHeadPad + homeRecentListGap + homeRecentRow/2
	tt.ClickAt(ui.Point{X: homeX, Y: homeY})
	tt.Frame()
	if state.activeTab != base {
		t.Fatalf("single click opened the home session (active=%q)", state.activeTab)
	}
	doubleClick(tt, ui.Point{X: homeX, Y: homeY})
	if state.activeTab == base || sesTabs() != 1 {
		t.Fatalf("double click did not focus the home session (active=%q tabs=%d)", state.activeTab, sesTabs())
	}
}

func doubleClick(tt *ui.Tester, p ui.Point) {
	// ClickCount dispatches the whole gesture before a frame can remount the
	// row; pressing and framing separately lets mygo renumber the click to 1
	// when the view refreshes between press and release.
	tt.ClickCount(p, 2)
}

func TestCoverAttachDoesNotRemountRailDuringDoubleClick(t *testing.T) {
	state := homeTestApp(t)
	state.settingsValues = map[string]any{"agents": []any{
		"deepSeek", map[string]any{"kind": "deepSeek", "isEnabled": true},
	}}
	dir, err := os.MkdirTemp("/tmp", "codebay-cover-dbl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 4)}
	listener, err := ipc.Listen(filepath.Join(dir, "daemon.sock"), server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "daemon.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	state.agentRPC = client
	const sesID = "77777777-aaaa-bbbb-cccc-012345678907"
	record := filepath.Join(t.TempDir(), "old-six.jsonl")
	if err := os.WriteFile(record, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileURL := agentsession.FileURLForPath(record)
	state.sessions["p1"] = append([]agentsession.AgentSession{{
		ID: sesID, ProjectID: "p1", Agent: agentsession.DeepSeek,
		Title: "旧六", LastActiveAt: time.Now(), FileURL: &fileURL,
	}}, state.sessions["p1"]...)
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	base := state.activeTab
	baseTab := state.runs.Get(base)
	if baseTab == nil {
		t.Fatal("expected initial blank tab")
	}
	rail, ok := tt.Find("旧六")
	if !ok {
		t.Fatalf("no rail row; texts = %v", tt.Texts())
	}
	point := ui.Point{X: rail.X + rail.W/2, Y: rail.Y + rail.H/2}
	tt.ClickAt(point)
	tt.Frame()
	if state.activeTab != base {
		t.Fatalf("single click opened session (active=%q)", state.activeTab)
	}
	// Simulate async cover attach and background panel scan error landing
	// between the first click and the double click.
	state.runs.AttachCover(baseTab, "deepSeek", "DeepSeek")
	state.panelsFor("p1").err = "不是 git 仓库。"
	tt.Frame()
	doubleClick(tt, point)
	if state.activeTab == base {
		t.Fatalf("double click lost across cover attach/panel err (active=%q err=%q)", state.activeTab, state.err)
	}
	opened := 0
	for _, tab := range state.runs.List() {
		if tab.SessionID == sesID {
			opened++
		}
	}
	if opened != 1 {
		t.Fatalf("expected 1 opened tab for %s, got %d", sesID, opened)
	}
	// Switching back to the cover shows the blank page; once cover promotes to
	// a real conversation, workspacePage must leave the blank page.
	state.setActiveRun(base)
	tt.Frame()
	if !tt.HasText("一张白纸，从哪儿下笔？") {
		t.Fatalf("expected cover headline; texts = %v", tt.Texts())
	}
	baseTab.cover = false
	tt.Frame()
	if tt.HasText("一张白纸，从哪儿下笔？") {
		t.Fatal("cover headline remained after cover promoted to conversation")
	}
}

// coverRemoteFake answers the daemon handshake, then delegates RPCs to the
// start recorder: the remote cover needs both a transport and an agent client.
type coverRemoteFake struct{ inner *startServer }

func (f coverRemoteFake) Handle(conn string, fr ipc.Frame) ([]ipc.Frame, error) {
	if fr.Type == ipc.TypeHello {
		welcome, _ := json.Marshal(map[string]any{"version": ipc.ProtocolVersion, "epoch": 1})
		return []ipc.Frame{{Type: ipc.TypeWelcome, Payload: welcome}}, nil
	}
	return f.inner.Handle(conn, fr)
}

// TestRemoteCoverPrestarts pins the remote blank page to the local contract:
// once the host backend is up, the cover pre-starts into the blank tab so the
// model, effort and permission menus exist before the first message.
func TestRemoteCoverPrestarts(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	dir, err := os.MkdirTemp("/tmp", "codebay-rcov-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 1)}
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), coverRemoteFake{inner: server})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	backend := &remoteBackend{
		host:  "cc",
		agent: client,
		transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
			return dialDaemon(ctx, filepath.Join(dir, "d.sock"))
		}),
	}
	backend.cacheSettings(map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}, nil)
	state.remotes = map[string]*remoteBackend{"cc": backend}
	state.projectList = []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/wk", Remote: "cc"}}
	state.ensureCoverSession()
	waitDeadline := time.Now().Add(3 * time.Second)
	for state.coverTab() == nil && time.Now().Before(waitDeadline) {
		state.ensureCoverSession()
		time.Sleep(10 * time.Millisecond)
	}
	tab := state.coverTab()
	if tab == nil || !tab.cover || tab.remote != "cc" {
		t.Fatal("the remote blank page must pre-start its cover like the local one")
	}
	select {
	case <-server.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the remote cover never sent agent.start")
	}
}

// TestRemoteCoverWaitsForSettings pins the project-switch false negative: a
// remote cover must not choose an agent before the server's settings arrive,
// because every scope is empty (and every agent "disabled") until then.
func TestRemoteCoverWaitsForSettings(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	dir, err := os.MkdirTemp("/tmp", "codebay-rcovwait-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 1)}
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), coverRemoteFake{inner: server})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	backend := &remoteBackend{
		host:  "cc",
		agent: client,
		transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
			return dialDaemon(ctx, filepath.Join(dir, "d.sock"))
		}),
	}
	state.remotes = map[string]*remoteBackend{"cc": backend}
	state.projectList = []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/wk", Remote: "cc"}}
	state.ensureCoverSession()
	select {
	case <-server.started:
		t.Fatal("the cover chose an agent before the remote settings loaded")
	case <-time.After(150 * time.Millisecond):
	}
	backend.cacheSettings(map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}, nil)
	state.ensureCoverSession()
	select {
	case <-server.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the cover never started after settings loaded")
	}
}

// TestCoverFailureRetriesOnReselect pins the recovery path: a refused cover
// pre-start says why, retries a bounded number of times, and an explicit agent
// reselect always earns a fresh try instead of sticking at defaults forever.
func TestCoverFailureRetriesOnReselect(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	dir, err := os.MkdirTemp("/tmp", "codebay-rcovfail-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 8)}
	server.failStarts.Store(3)
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), coverRemoteFake{inner: server})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	backend := &remoteBackend{
		host:  "cc",
		agent: client,
		transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
			return dialDaemon(ctx, filepath.Join(dir, "d.sock"))
		}),
	}
	backend.cacheSettings(map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}, nil)
	state.remotes = map[string]*remoteBackend{"cc": backend}
	state.projectList = []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/wk", Remote: "cc"}}
	waitFor := func(cond func() bool, msg string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !cond() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !cond() {
			t.Fatal(msg)
		}
	}
	state.ensureCoverSession()
	waitFor(func() bool { state.ensureCoverSession(); return state.coverFails >= 1 }, "the refused pre-start must be counted")
	if state.err != "" {
		t.Fatal("a transient refusal must stay silent while retries remain")
	}
	waitFor(func() bool { state.ensureCoverSession(); return state.coverFails >= 2 }, "the second try must run")
	waitFor(func() bool { state.ensureCoverSession(); return state.coverFails >= 3 }, "the third try must run")
	if state.err == "" {
		t.Fatal("a stuck cover must say why once the retries are exhausted")
	}
	state.ensureCoverSession()
	time.Sleep(50 * time.Millisecond)
	if state.coverTab() != nil {
		t.Fatal("past the cap the cover must not respawn on every frame")
	}
	// Reselecting the same agent is an explicit choice: fresh try, cover back.
	state.toggleAgent("openCode")
	state.syncCoverSession()
	waitFor(func() bool { state.ensureCoverSession(); return state.coverTab() != nil }, "an agent reselect must retry the cover")
}

// TestCoverRetryClosesDaemonSession pins the busy collision: a cover reverted
// while the daemon still holds its session (pipe died mid-handshake, sleep)
// must close that session, or the retry answers "already running" forever.
func TestCoverRetryClosesDaemonSession(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	dir, err := os.MkdirTemp("/tmp", "codebay-rcovbusy-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 4), closed: make(chan string, 4)}
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), coverRemoteFake{inner: server})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	backend := &remoteBackend{
		host:  "cc",
		agent: client,
		transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
			return dialDaemon(ctx, filepath.Join(dir, "d.sock"))
		}),
	}
	backend.cacheSettings(map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}, nil)
	state.remotes = map[string]*remoteBackend{"cc": backend}
	state.projectList = []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/wk", Remote: "cc"}}
	state.ensureCoverSession()
	waitDeadline := time.Now().Add(3 * time.Second)
	for state.coverTab() == nil && time.Now().Before(waitDeadline) {
		state.ensureCoverSession()
		time.Sleep(10 * time.Millisecond)
	}
	tab := state.coverTab()
	if tab == nil {
		t.Fatal("the cover must pre-start")
	}
	select {
	case <-server.started:
	case <-time.After(3 * time.Second):
		t.Fatal("the cover never sent agent.start")
	}
	// The pipe dies while the daemon keeps the session: local revert alone
	// would leave the retry colliding with a live id.
	state.failAgentTab(tab, "the daemon connection is closed")
	select {
	case id := <-server.closed:
		if id != tab.ID {
			t.Fatalf("closed %q, want the cover's session %q", id, tab.ID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reverting a cover must close its daemon session")
	}
	deadline := time.Now().Add(3 * time.Second)
	for state.coverTab() == nil && time.Now().Before(deadline) {
		state.ensureCoverSession()
		time.Sleep(10 * time.Millisecond)
	}
	if state.coverTab() == nil {
		t.Fatalf("the retry must start clean, not busy: %s", state.err)
	}
}

// TestCoverStartClearsStaleDaemonSession pins the startup collision: the daemon
// outlives app runs, so last run's cover session sits under the same tab id.
// The first pre-start must close it and heal silently, not toast busy.
func TestCoverStartClearsStaleDaemonSession(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	dir, err := os.MkdirTemp("/tmp", "codebay-rcovstale-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 4), closed: make(chan string, 4)}
	server.running = map[string]bool{"tab-1": true}
	listener, err := ipc.Listen(filepath.Join(dir, "d.sock"), coverRemoteFake{inner: server})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "d.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	backend := &remoteBackend{
		host:  "cc",
		agent: client,
		transport: newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
			return dialDaemon(ctx, filepath.Join(dir, "d.sock"))
		}),
	}
	backend.cacheSettings(map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}, nil)
	state.remotes = map[string]*remoteBackend{"cc": backend}
	state.projectList = []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/wk", Remote: "cc"}}
	state.ensureCoverSession()
	select {
	case id := <-server.closed:
		if id != "tab-1" {
			t.Fatalf("closed %q, want the stale cover session tab-1", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("startup must close the stale cover session before starting")
	}
	deadline := time.Now().Add(3 * time.Second)
	for state.coverTab() == nil && time.Now().Before(deadline) {
		state.ensureCoverSession()
		time.Sleep(10 * time.Millisecond)
	}
	if state.coverTab() == nil {
		t.Fatal("the cover must start after the stale session is closed")
	}
	if state.err != "" {
		t.Fatalf("startup must heal silently, got: %s", state.err)
	}
}

// TestComposerHidesPermissionWithoutNativeModes pins the blank page's foot:
// before a session reports native permission options, no fake permission chip
// is drawn; the selected agent still shows.
func TestComposerHidesPermissionWithoutNativeModes(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if state.coverTab() != nil {
		t.Fatal("no daemon: the blank page must have no pre-started session")
	}
	// The capsule shows the chosen agent; no fake permission control or
	// "default" segments appear before a session reports its options.
	if _, ok := tt.Find("OpenCode"); !ok {
		t.Fatalf("foot missing agent capsule; texts = %v", tt.Texts())
	}
	for _, unwanted := range []string{"逐次确认", "自动允许"} {
		if _, ok := tt.Find(unwanted); ok {
			t.Fatalf("permission control %q must not render without native modes", unwanted)
		}
	}
	if _, ok := tt.Find("默认"); ok {
		t.Fatal("default segments shown before any agent session reports options")
	}
}

// TestHomeStatusNoteOwnLine pins the foot fix: a status note ("remote component
// updated") sits on its own line above the foot instead of stealing foot width
// and wrapping the send button onto a second row.
func TestHomeStatusNoteOwnLine(t *testing.T) {
	state := homeTestApp(t)
	state.status = "远程组件已更新，空闲时重启 daemon"
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	note, ok := tt.Find("远程组件已更新，空闲时重启 daemon")
	if !ok {
		t.Fatalf("status note missing; texts = %v", tt.Texts())
	}
	send, ok := tt.Find("发送")
	if !ok {
		t.Fatal("send button missing")
	}
	// Plan 3: the worktree chip sits in the top bar beside the workspace
	// picker (the header carries one too; the top bar's is the lower one).
	var work ui.Rect
	found := false
	for _, el := range tt.AccessAll() {
		if el.Name == "新建工作树" && el.Bounds.H > 0 && (!found || el.Bounds.Y > work.Y) {
			work, found = el.Bounds, true
		}
	}
	if !found || work.Y >= send.Y {
		t.Fatalf("worktree chip not in the top bar above the foot")
	}
	// AlignItems(Center) gives same-row children different Y but equal centers.
	chip, ok := tt.Find("没有可用 Agent")
	if !ok {
		t.Fatal("identity capsule missing from the foot")
	}
	if send.Y+send.H/2 != chip.Y+chip.H/2 {
		t.Fatalf("send center=%.0f capsule center=%.0f: the foot wrapped", send.Y+send.H/2, chip.Y+chip.H/2)
	}
	if note.Y < send.Y+send.H {
		t.Fatalf("note Y=%.0f not below the foot bottom=%.0f", note.Y, send.Y+send.H)
	}
}

// TestComposerCascaderOpensAgentFirst pins the cascade: the capsule popover
// leads with the agent column; model/thought columns wait for a session's
// options, and an outside click dismisses.
func TestComposerCascaderOpensAgentFirst(t *testing.T) {
	state := homeTestApp(t)
	state.toggleAgent("openCode")
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	cap, ok := tt.AccessByRole(ui.RoleButton, "OpenCode")
	if !ok {
		t.Fatal("identity capsule missing")
	}
	tt.ClickAt(ui.Point{X: cap.Bounds.X + cap.Bounds.W/2, Y: cap.Bounds.Y + cap.Bounds.H/2})
	tt.Frame()
	if _, ok := tt.Find("Routing: openCode"); !ok {
		t.Fatal("cascader agent column missing")
	}
	if _, ok := tt.Find("模型"); !ok {
		t.Fatal("model column must show a loading state before config arrives")
	}
	if !tt.HasText("正在加载 OpenCode 的模型…") {
		t.Fatal("loading hint missing while the agent reports models")
	}
	if _, ok := tt.Find("未加载"); ok {
		t.Fatal("placeholder crumb shown before config arrives")
	}
	if tt.HasText("模型加载后可选") == false {
		t.Fatal("thinking column must wait on the models")
	}
	// The panel hangs below the card at the card's width; the far right of
	// the window stays outside it.
	tt.ClickAt(ui.Point{X: 1200, Y: 750})
	tt.Frame()
	if _, ok := tt.Find("Routing: openCode"); ok {
		t.Fatal("cascader stayed open after an outside click")
	}
}

// TestAgentLiveRowShowsProgress pins the DSH-style working line: while a turn
// runs the timeline tail names the phase and counts seconds; idle hides it.
func TestAgentLiveRowShowsProgress(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "live")
	state.setActiveRun(tab.ID)
	tab.agentStatus = acpservice.StatusRunning
	tab.agentTurnMs = time.Now().UnixMilli() - 12000
	tab.agentEntries = []acp.Entry{{Kind: acp.EntryUser, Text: "问"}, {Kind: acp.EntryThought, Text: "想"}}
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, want := range []string{"正在思考", "用时 12 秒"} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("live row missing %q while running", want)
		}
	}
	tab.agentStatus = ""
	tt.Frame()
	if _, ok := tt.Find("正在思考"); ok {
		t.Fatal("live row still shown after the turn ended")
	}
}

// TestRunningCaretBreathesWithoutMovingTheTimeline pins the jump fix: the
// breathing caret stays mounted across both blink phases, so a bottom-following
// timeline holds its scroll instead of hopping twice a second.
func TestRunningCaretBreathesWithoutMovingTheTimeline(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "jump")
	state.setActiveRun(tab.ID)
	tab.agentStatus = acpservice.StatusRunning
	for i := 0; i < 12; i++ {
		tab.agentEntries = append(tab.agentEntries,
			acp.Entry{Kind: acp.EntryUser, Text: fmt.Sprintf("问题 %d", i)},
			acp.Entry{Kind: acp.EntryAgent, Text: fmt.Sprintf("回答 %d：一段足够长的回答文本，把时间线撑过一屏。", i)})
	}
	tt := ui.NewTester(state.View, 1280, 820)
	// The caret must stay mounted in BOTH blink phases: unmounting it shrinks
	// the last row and the bottom-following timeline hops twice a second.
	for phase := 0; phase < 2; phase++ {
		tt.Frame()
		if _, ok := tt.Find("正在写入"); !ok {
			t.Fatalf("blink phase %d unmounted the caret; the timeline would hop", phase)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// A set_configOption answer carries no configOptions of its own and adapters
// may never re-emit them, so the capsule must settle on the RPC success alone.
func TestAgentSetConfigSettlesWithoutMetaEvent(t *testing.T) {
	state := homeTestApp(t)
	state.settingsValues = map[string]any{"agents": []any{
		"openCode", map[string]any{"kind": "openCode", "isEnabled": true, "acpMode": true},
	}}
	dir, err := os.MkdirTemp("/tmp", "codebay-setcfg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	server := &startServer{started: make(chan map[string]any, 1)}
	listener, err := ipc.Listen(filepath.Join(dir, "daemon.sock"), server)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := dialAgentClient(filepath.Join(dir, "daemon.sock"), func(protocol.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	state.agentRPC = client
	deadline := time.Now().Add(3 * time.Second)
	for state.coverTab() == nil && time.Now().Before(deadline) {
		state.ensureCoverSession()
		time.Sleep(10 * time.Millisecond)
	}
	tab := state.coverTab()
	if tab == nil {
		t.Fatal("cover session never came up")
	}
	tab.agentConfig = []acp.ConfigOption{{ID: "model", CurrentValue: "old", Options: []acp.ConfigValue{
		{Value: "old", Name: "Old"}, {Value: "new", Name: "New"},
	}}}
	state.agentSetConfig(tab, "model", "new")
	deadline = time.Now().Add(3 * time.Second)
	for tab.agentConfig[0].CurrentValue != "new" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := tab.agentConfig[0].CurrentValue; got != "new" {
		t.Fatalf("capsule value stayed %q after a successful set", got)
	}
}

// A live session's agent is fixed, so its cascader is the model+thinking pair
// without the agent column the empty page needs.
func TestSessionCascaderHasTwoColumns(t *testing.T) {
	state := homeTestApp(t)
	state.enableAgents([]string{"claude", "codex"})
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(tab.ID)
	tab.agentSession = "s1"
	tab.agentConfig = []acp.ConfigOption{
		{ID: "model", Category: "model", CurrentValue: "b", Options: []acp.ConfigValue{{Value: "a"}, {Value: "b"}}},
		{ID: "effort", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{{Value: "high"}}},
	}
	state.cascaderOpen = true
	tt := ui.NewTester(state.View, 1280, 900)
	tt.Frame()
	for _, head := range []string{"模型", "思考等级"} {
		if _, ok := tt.Find(head); !ok {
			t.Fatalf("session cascader missing column %q", head)
		}
	}
	if tt.HasText("Claude Code") || tt.HasText("Codex") {
		t.Fatal("session cascader grew an agent column")
	}
	if !tt.HasText("Routing: openCode") {
		t.Fatal("footer routing must name the session's agent")
	}
}

// DeepSeek Harness groups model values by provider and sends an array id. The
// picker must show that provider bucket, not the raw JSON id, as the subtitle.
func TestSessionCascaderShowsProviderBucketsNotRawIDs(t *testing.T) {
	state := homeTestApp(t)
	state.enableAgents([]string{"deepSeek"})
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "deepSeek", "DeepSeek", "DSH")
	state.setActiveRun(tab.ID)
	tab.agentSession = "s1"
	tab.agentConfig = []acp.ConfigOption{
		{ID: "model", Category: "model", CurrentValue: `["xiaoduo","qwen4-max"]`, Options: []acp.ConfigValue{
			{Value: `["xiaoduo","qwen4-max"]`, Name: "qwen4-max", Group: "xiaoduo", GroupName: "晓多"},
			{Value: `["magpie","xiaoduo/qwen4-max"]`, Name: "Qwen4 Max · 晓多国内", Group: "magpie", GroupName: "Magpie"},
		}},
		{ID: "effort", Category: "thought_level", CurrentValue: "high", Options: []acp.ConfigValue{
			{Value: "high", Name: "High"},
		}},
	}
	state.cascaderOpen = true
	tt := ui.NewTester(state.View, 1280, 900)
	tt.Frame()
	for _, want := range []string{"晓多", "Magpie"} {
		if !tt.HasText(want) {
			t.Fatalf("model picker does not show the provider %q", want)
		}
	}
	if tt.HasText(`["xiaoduo","qwen4-max"]`) {
		t.Fatal("model picker shows the raw JSON value as a label")
	}
}

// The panel anchors to the whole card, so mygo treats a press on the draft
// field as inside the popover; typing must still dismiss the menu.
func TestCascaderClosesOnDraftPress(t *testing.T) {
	state := homeTestApp(t)
	state.enableAgents([]string{"openCode"})
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(tab.ID)
	tab.agentSession = "s1"
	tab.agentConfig = []acp.ConfigOption{
		{ID: "model", Category: "model", CurrentValue: "b", Options: []acp.ConfigValue{{Value: "a"}, {Value: "b"}}},
	}
	state.cascaderOpen = true
	tt := ui.NewTester(state.View, 1280, 900)
	tt.Frame()
	if !tt.HasText("Routing: openCode") {
		t.Fatal("cascader did not open")
	}
	var field ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder == "给 Agent 发消息，/ 命令，@ 文件…" {
			field, found = info.Bounds, true
		}
	}
	if !found {
		t.Fatal("draft field missing")
	}
	tt.ClickAt(ui.Point{X: field.X + field.W/2, Y: field.Y + field.H/2})
	tt.Frame()
	if tt.HasText("Routing: openCode") {
		t.Fatal("press on the draft field must close the cascader")
	}
}

func TestCascaderBodyHFollowsTheFlip(t *testing.T) {
	cases := []struct{ winH, y, h, want float32 }{
		{1200, 300, 120, 256}, // roomy below: design cap
		{900, 500, 120, 188},  // below fits partly: 270 - 82 chrome
		{800, 650, 120, 256},  // below 20 -> panel flips above the card
		{300, 150, 100, 120},  // tiny window either side: floor
	}
	for _, c := range cases {
		if got := cascaderBodyH(c.winH, c.y, c.h); got != c.want {
			t.Fatalf("cascaderBodyH(%v,%v,%v)=%v want %v", c.winH, c.y, c.h, got, c.want)
		}
	}
}

// TestHostOrderGroupsLocalFirstThenHosts pins the project switcher's grouping:
// local projects form one group, each SSH host another, listed alphabetically.
func TestHostOrderGroupsLocalFirstThenHosts(t *testing.T) {
	got := hostOrder([]string{"keban", "", "base", "keban", "", "DSH"})
	want := []string{"", "base", "DSH", "keban"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("hostOrder = %q, want %q", got, want)
	}
	if hostOrder(nil) != nil {
		t.Fatal("no projects must give no groups")
	}
}
