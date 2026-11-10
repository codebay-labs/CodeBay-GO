package app

import (
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// floatingTestState is an App with three sessions, one per agent, and a panel
// that draws without a window.
func floatingTestState(t *testing.T) (*App, []*Tab) {
	state := New()
	state.runs = NewSessions(func(fn func()) { fn() }, func() terminal.Options { return terminal.Options{} })
	now := time.Now()
	// Real terminals, when the terminal library is there to make them: the
	// view paints nothing for a zero Terminal, so a blank card would pass a test
	// that only reads layout.
	newTerm := func() *terminal.Terminal {
		if err := terminal.Load(); err != nil {
			return nil
		}
		term, err := terminal.New(terminal.Options{Theme: terminal.LightTheme(), DarkTheme: terminal.DarkTheme()})
		if err != nil {
			return nil
		}
		return term
	}
	tabs := []*Tab{
		{ID: "c1", AgentKind: "claudecode", AgentName: "Claude Code", ProjectID: "p", Title: "修复 Swift 版与 GO 版 UI 一致性",
			Prompt: "修复 Swift 版与 GO 版 UI 一致性", StartedAt: now.Add(-12 * time.Second),
			activity: attention.ActivityWorking, term: newTerm()},
		{ID: "c2", AgentKind: "claudecode", AgentName: "Claude Code", ProjectID: "p", Title: "补吸附测试",
			StartedAt: now.Add(-40 * time.Minute), term: newTerm()},
		{ID: "d1", AgentKind: "deepseek", AgentName: "DeepSeek", ProjectID: "p", Title: "写胶囊模型",
			StartedAt: now.Add(-3 * time.Minute), attention: true, term: newTerm()},
		{ID: "x1", AgentKind: "codex", AgentName: "Codex", ProjectID: "p", Title: "Review PR",
			StartedAt: now.Add(-9 * time.Minute), term: newTerm()},
	}
	// Real terminals with a few lines, so the conversation part of the card has
	// something to paint, as a live session would.
	for i, tab := range tabs {
		if tab.Term() != nil {
			tab.Term().Feed([]byte(floatingTestTranscript(i)))
			term := tab.Term()
			t.Cleanup(func() { _ = term.Close() })
		}
	}
	state.floating.model = buildFloatingModel(tabs, "", "")
	return state, tabs
}

// floatingTestTranscript is one session's screen, shaped like an agent's.
func floatingTestTranscript(i int) string {
	lines := [][]string{
		{
			"\x1b[38;5;209m●\x1b[0m 先对照两个版本的侧边栏与会话列表，",
			"  找出间距和选中态的差异。",
			"",
			"\x1b[32m✓\x1b[0m Read   Views/SessionList.swift",
			"\x1b[32m✓\x1b[0m Edit   Views/SidebarView.swift  +12 −4",
			"\x1b[2m$\x1b[0m swift build",
			"  Building for debugging...",
			"\x1b[32mBuild complete!\x1b[0m (4.02s)",
			"",
			"\x1b[38;5;209m●\x1b[0m 构建完成后，我会再核对选中态的圆角是否一致。",
			"",
			"\x1b[2m› 等待输入\x1b[0m",
		},
		{
			"\x1b[2m$\x1b[0m go test ./internal/app/ -run TestSnap",
			"ok  \tgithub.com/codebay-labs/codebay-go/internal/app",
		},
		{
			"\x1b[38;5;39m●\x1b[0m 写了胶囊模型和吸附测试。",
			"\x1b[2m› 需要你确认是否保留气泡提醒。\x1b[0m",
		},
		{
			"\x1b[2m$\x1b[0m gh pr view 42 --json title",
			"\"fix: 悬浮窗吸附\"",
		},
	}
	return strings.Join(lines[i%len(lines)], "\r\n") + "\r\n"
}

// renderPanel saves one frame of the panel so a person can look at it by eye.
func renderPanel(t *testing.T, path string, view func(c *ui.Context), w, h int) {
	t.Helper()
	// The window clips a frameless panel to its own corners, so the capsule is
	// round in its window: the renderer only sees the view, and the shape the
	// window would give it is drawn by the edges themselves.
	writePNG(t, path, ui.Render(view, w, h, 2))
}

func TestFloatingCardDrawsItsParts(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := ui.NewTester(state.FloatingForRender("expanded", tabs), floatingWidth, floatingHeight)
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText("Claude Code") {
		t.Errorf("the card does not name its agent; texts: %v", tt.Texts())
	}
	renderPanel(t, "/tmp/codebay-go-floating-expanded.png", state.FloatingForRender("expanded", tabs), floatingWidth, floatingHeight)
	light := ui.Render(state.FloatingForRender("expanded", tabs), floatingWidth, floatingHeight, 2)
	darkView := func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		state.floatingCardHost(c)
	}
	dark := ui.Render(darkView, floatingWidth, floatingHeight, 2)
	renderPanel(t, "/tmp/codebay-go-floating-expanded-dark.png", darkView, floatingWidth, floatingHeight)
	// The two appearances must differ: a theme that never reached the panel
	// would draw the same pixels twice.
	if light.RGBAAt(4, 4) == dark.RGBAAt(4, 4) {
		t.Fatalf("light and dark draw the same face: %v", light.RGBAAt(4, 4))
	}
}

// The card is the conversation: it carries no strip of titles above it (the
// agent's name and the session's prompt used to sit there) and no footer of
// shortcut chords under it, per the user's request. The chords still work, so
// only the labels went.
func TestFloatingCardHasNoTitlesOrKeyHints(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := ui.NewTester(state.FloatingForRender("expanded", tabs), floatingWidth, floatingHeight)
	for range 3 {
		tt.Frame()
	}
	for _, gone := range []string{
		"切换 Agent", "切换会话", "上一个 Agent", "下一个 Agent",
		"修复 Swift 版与 GO 版 UI 一致性",
	} {
		if tt.HasText(gone) {
			t.Errorf("the card still draws %q: %v", gone, tt.Texts())
		}
	}
	before := state.floating.model.currentAgentKind()
	tt.Key(ui.Cmd, ui.KeyRight)
	tt.Frame()
	if got := state.floating.model.currentAgentKind(); got == before {
		t.Fatalf("⌘→ no longer switches agents: still %q", got)
	}
}

// The panel follows the appearance chosen in the app, not the window's: with
// "dark" chosen, a light system still draws a dark card. Following the window
// left the panel light beside a dark main window, which reads as a different
// app.
func TestPanelFollowsTheAppAppearance(t *testing.T) {
	state, tabs := floatingTestState(t)
	view := state.FloatingForRender("expanded", tabs)

	state.appearance = "dark"
	state.palette = PaletteFor("dark", false)
	darkCard := ui.Render(view, floatingWidth, floatingHeight, 1)
	if !state.floating.palette.Dark {
		t.Fatal("the panel drew the light palette with dark chosen in the app")
	}
	if px := darkCard.RGBAAt(10, 300); px.R > 0x80 || px.G > 0x80 || px.B > 0x80 {
		t.Errorf("the card face is %v, want the dark glass", px)
	}

	state.appearance = "light"
	state.palette = PaletteFor("light", true)
	lightCard := ui.Render(view, floatingWidth, floatingHeight, 1)
	if state.floating.palette.Dark {
		t.Fatal("the panel drew the dark palette with light chosen in the app")
	}
	if px := lightCard.RGBAAt(10, 300); px.R < 0x80 || px.G < 0x80 || px.B < 0x80 {
		t.Errorf("the card face is %v, want the light glass", px)
	}
}

// The collapsed capsule is a small pill wearing only the agent's mark: the
// name, the status and the chevron it used to draw are gone. The words are
// still the pill's label, which is what VoiceOver and the tooltip read.
func TestFloatingCapsuleShowsOnlyTheAgentMark(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := ui.NewTester(state.FloatingForRender("collapsed", tabs), floatingCapsuleWidth, floatingCapsuleHeight)
	for range 3 {
		tt.Frame()
	}
	name, status, _ := capsuleText(state.floating.model, time.Now())
	label := name + " · " + status
	if _, ok := tt.Find(label); !ok {
		t.Errorf("the pill's label %q is missing; labels: %v", label, tt.Texts())
	}
	if texts := tt.Texts(); len(texts) != 1 {
		t.Errorf("the pill shows %v, want only its own label", texts)
	}
	// The mark is the agent's own drawing rather than a generic dot: Claude's
	// pill paints its orange, DeepSeek's its blue.
	pill := ui.Render(state.FloatingForRender("collapsed", tabs), floatingCapsuleWidth, floatingCapsuleHeight, 2)
	if !hasPixelNear(pill, 0xD9, 0x77, 0x57) {
		t.Error("the pill does not paint Claude's mark")
	}
	renderPanel(t, "/tmp/codebay-go-floating-capsule-claude.png", state.FloatingForRender("collapsed", tabs), floatingCapsuleWidth, floatingCapsuleHeight)
	state.floating.model = buildFloatingModel(tabs, "deepseek", "d1")
	other := ui.Render(state.FloatingForRender("collapsed", tabs), floatingCapsuleWidth, floatingCapsuleHeight, 2)
	if !hasPixelNear(other, 0x4D, 0x6B, 0xFE) {
		t.Error("the pill does not paint DeepSeek's mark")
	}
}

// hasPixelNear reports whether img paints a pixel near the colour, which is how
// a test reads an agent's mark without knowing how the drawing is made.
func hasPixelNear(img *image.RGBA, r, g, b uint8) bool {
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			px := img.RGBAAt(x, y)
			if px.A < 0xFC {
				continue
			}
			if absInt(int(px.R)-int(r)) <= 16 && absInt(int(px.G)-int(g)) <= 16 && absInt(int(px.B)-int(b)) <= 16 {
				return true
			}
		}
	}
	return false
}

// A drag moves the bar with the pointer and keeps the bar's own size: growing
// it to the work area painted a full-screen panel over everything. A release
// leaves it where it was let go -- nothing snaps it to a side.
func TestFloatingDragKeepsTheBarSmall(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
	const width = 240
	// Near the left edge the bar follows the pointer, and only the screen stops it.
	body := dragBody(10, 400, width, work)
	if body.Width != width || body.Height != floatingCapsuleHeight {
		t.Fatalf("the dragged body is %dx%d, want the bar's own size", body.Width, body.Height)
	}
	if body.X != work.X || body.Y != 400-floatingCapsuleHeight/2 {
		t.Fatalf("the body is at %+v, want it under the pointer at the left", body)
	}
	// In the middle it sits exactly under the pointer: no side pulls at it.
	middle := dragBody(700, 400, width, work)
	if want := 700 - width/2; middle.X != want || middle.Y != 400-floatingCapsuleHeight/2 {
		t.Fatalf("the body is at %+v, want x=%d under the pointer", middle, want)
	}
}

// A session waiting on the user wears the reminder colour, which is what tells
// a glance at the capsule that something wants an answer.
func TestFloatingCapsuleRemindsWhenWaiting(t *testing.T) {
	state, tabs := floatingTestState(t)
	state.floating.model = buildFloatingModel(tabs, "deepseek", "d1")
	name, status, style := capsuleText(state.floating.model, time.Now())
	if name != "DeepSeek" {
		t.Fatalf("capsule name = %q, want the waiting agent", name)
	}
	if style != reminderPulse {
		t.Fatalf("style = %v, want pulse for a session waiting on the user", style)
	}
	if status != tr("待确认", "Waiting") {
		t.Fatalf("status = %q", status)
	}
	renderPanel(t, "/tmp/codebay-go-floating-capsule-waiting.png", state.FloatingForRender("collapsed", tabs), floatingCapsuleWidth, floatingCapsuleHeight)
}
