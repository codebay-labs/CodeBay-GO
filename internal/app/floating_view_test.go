package app

import (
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
	for _, want := range []string{
		"Claude Code", "1/3", "修复 Swift 版与 GO 版 UI 一致性", "切换 Agent", "切换会话",
	} {
		if !tt.HasText(want) {
			t.Errorf("the card does not show %q; texts: %v", want, tt.Texts())
		}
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

// The capsule names the agent and says what its session is doing.
func TestFloatingCapsuleShowsAgentAndStatus(t *testing.T) {
	state, tabs := floatingTestState(t)
	name, status, _ := capsuleText(state.floating.model, time.Now())
	if name != "Claude Code" {
		t.Fatalf("capsule name = %q", name)
	}
	if status == "" {
		t.Fatal("the capsule says no status")
	}
	width := capsuleWidth(name, status)
	tt := ui.NewTester(state.FloatingForRender("collapsed", tabs), width, floatingCapsuleHeight)
	for range 3 {
		tt.Frame()
	}
	if !tt.HasText("Claude Code") {
		t.Errorf("the capsule does not name its agent; texts: %v", tt.Texts())
	}
	if !tt.HasText(status) {
		t.Errorf("the capsule does not show %q; texts: %v", status, tt.Texts())
	}
	renderPanel(t, "/tmp/codebay-go-floating-capsule.png", state.FloatingForRender("collapsed", tabs), width, floatingCapsuleHeight)
}

// Under the pointer the window covers the work area and paints the snap strip
// and the landing slot, as the design's second frame shows.
func TestFloatingDragShowsSnapZone(t *testing.T) {
	state, tabs := floatingTestState(t)
	work := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 855}
	state.floating.phase = phaseDragging
	state.floating.dragFrame = work
	state.floating.dragPointerX = 30
	state.floating.dragPointerY = 400
	state.floating.snap = snapEdgeFor(30, 400, mygo.Rectangle{X: 0, Y: 378, Width: 240, Height: 44}, work, floatingSnapThreshold)
	if state.floating.snap.Edge != edgeLeft {
		t.Fatalf("drag at the left did not reach the left edge: %+v", state.floating.snap)
	}
	view := func(c *ui.Context) {
		state.stateMu.Lock()
		defer state.stateMu.Unlock()
		a := state
		look := floatingLookFor(a.floating.palette, false, floatingAgentColor(a.floating.model.currentAgentKind()))
		a.floatingSnapZone(c, look, a.floating.model, time.Now(), a.floating.snap, a.floating.dragFrame, a.floating.dragFrame, a.floating.dragPointerX, a.floating.dragPointerY)
	}
	tt := ui.NewTester(view, work.Width, work.Height)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Claude Code") {
		t.Errorf("the landing slot does not name the agent; texts: %v", tt.Texts())
	}
	renderPanel(t, "/tmp/codebay-go-floating-drag.png", view, work.Width, work.Height)
	_ = tabs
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
	width := capsuleWidth(name, status)
	renderPanel(t, "/tmp/codebay-go-floating-capsule-waiting.png", state.FloatingForRender("collapsed", tabs), width, floatingCapsuleHeight)
}
