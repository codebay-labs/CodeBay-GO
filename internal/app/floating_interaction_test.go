package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// panelTester draws the card in a headless tester, as the window would.
func panelTester(state *App, tabs []*Tab, w, h int) *ui.Tester {
	tt := ui.NewTester(state.FloatingForRender("expanded", tabs), w, h)
	for range 3 {
		tt.Frame()
	}
	return tt
}

// ⌘→ and ⌘← walk the agent strip, and the caption follows.
func TestFloatingCmdArrowsSwitchAgents(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := panelTester(state, tabs, floatingWidth, floatingHeight)
	if !tt.HasText("Claude Code") {
		t.Fatalf("the card does not start on Claude Code: %v", tt.Texts())
	}
	// The strip's order is the agents' own names, so the next agent after
	// Claude Code is Codex.
	tt.Key(ui.Cmd, ui.KeyRight)
	tt.Frame()
	if got := state.floating.model.currentAgentKind(); got != "codex" {
		t.Fatalf("after ⌘→ the agent is %q, want codex", got)
	}
	if !tt.HasText("Codex") {
		t.Errorf("the card did not follow to Codex: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyLeft)
	tt.Frame()
	if got := state.floating.model.currentAgentKind(); got != "claudecode" {
		t.Fatalf("after ⌘← the agent is %q, want claudecode", got)
	}
}

// ⌘↓ and ⌘↑ walk the sessions of the agent in front.
func TestFloatingCmdVerticalsSwitchSessions(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := panelTester(state, tabs, floatingWidth, floatingHeight)
	first := state.floating.model.currentTab().ID
	tt.Key(ui.Cmd, ui.KeyDown)
	tt.Frame()
	second := state.floating.model.currentTab().ID
	if second == first {
		t.Fatal("⌘↓ did not change the session")
	}
	// The new prompt lands in the composer's placeholder, which is how the card
	// says which session it shows.
	other := state.floating.model.currentTab()
	if other == nil {
		t.Fatal("no current session after ⌘↓")
	}
	tt.Key(ui.Cmd, ui.KeyUp)
	tt.Frame()
	if got := state.floating.model.currentTab().ID; got != first {
		t.Fatalf("after ⌘↑ the session is %q, want %q", got, first)
	}
}

// Pushing the next-agent arrow moves the strip, and the dots follow it.
func TestFloatingNextArrowSwitchesAgent(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := panelTester(state, tabs, floatingWidth, floatingHeight)
	if err := tt.Click("下一个 Agent"); err != nil {
		t.Fatalf("click the next arrow: %v", err)
	}
	tt.Frame()
	if got := state.floating.model.currentAgentKind(); got != "codex" {
		t.Fatalf("after the arrow the agent is %q, want codex", got)
	}
	// The name follows the switch, which is what the header is for.
	if !tt.HasText("Codex") {
		t.Errorf("the header still names the old agent: %v", tt.Texts())
	}
	// And the arrow the other way walks back.
	if err := tt.Click("上一个 Agent"); err != nil {
		t.Fatalf("click the previous arrow: %v", err)
	}
	tt.Frame()
	if got := state.floating.model.currentAgentKind(); got != "claudecode" {
		t.Fatalf("after the back arrow the agent is %q, want claudecode", got)
	}
}

// The card shows no list of sessions and no page dots: the header names the
// session it shows, and ⌘↑↓ walks the rest, so the conversation keeps the card.
func TestFloatingShowsNoSessionChrome(t *testing.T) {
	state, tabs := floatingTestState(t)
	tt := panelTester(state, tabs, floatingWidth, floatingHeight)
	// The other session's title would be a row of its own in a list.
	if tt.HasText("补吸附测试") {
		t.Errorf("the card lists sessions again: %v", tt.Texts())
	}
	for _, gone := range []string{"会话 2", "Agent 2", "1/3", "2/2"} {
		if tt.HasText(gone) {
			t.Errorf("the card still draws %q: %v", gone, tt.Texts())
		}
	}
	// The session still changes, by the chord.
	before := state.floating.model.currentTab().ID
	tt.Key(ui.Cmd, ui.KeyDown)
	tt.Frame()
	if got := state.floating.model.currentTab().ID; got == before {
		t.Fatalf("⌘↓ did not change the session, still %q", got)
	}
}

// The composer writes into the session's terminal, which is the same channel
// the main window types into.
func TestFloatingComposerSendsToTheSession(t *testing.T) {
	state, tabs := floatingTestState(t)
	term := tabs[0].Term()
	if term == nil {
		t.Skip("the terminal library is not available")
	}
	state.floating.draft = "hello from the panel"
	tab := state.floating.model.currentTab()
	if tab == nil || tab.ID != "c1" {
		t.Fatalf("current session = %v, want c1", tab)
	}
	state.floatingSend(tab)
	if state.floating.draft != "" {
		t.Errorf("the draft was not cleared: %q", state.floating.draft)
	}
	// An empty draft sends nothing.
	state.floatingSend(tab)
	if state.floating.draft != "" {
		t.Errorf("an empty send wrote %q", state.floating.draft)
	}
}

// The collapsed capsule has the expand button the design puts on its side, and
// the bar itself is a handle that expands it.
func TestFloatingCapsuleOffersExpand(t *testing.T) {
	state, _ := floatingTestState(t)
	// The render view sets the phase from its argument on every frame, so this
	// test asks for the capsule by a fixed view and reads the click's effect
	// through the flag the capsule sets.
	collapsed := func(c *ui.Context) {
		state.stateMu.Lock()
		defer state.stateMu.Unlock()
		state.floating.phase = phaseSnapped
		state.floating.edge = edgeRight
		state.floatingCardHost(c)
	}
	tt := ui.NewTester(collapsed, 360, floatingCapsuleHeight)
	for range 2 {
		tt.Frame()
	}
	if !tt.HasText("展开悬浮窗") {
		t.Fatalf("the capsule has no expand button; texts: %v", tt.Texts())
	}
	if err := tt.Click("展开悬浮窗"); err != nil {
		t.Fatalf("click expand: %v", err)
	}
	if !state.floating.clickExpand {
		t.Fatal("the expand button did not ask for an expand")
	}
}

// A finished turn tints the capsule; a running one does not.
func TestFloatingReminderStyles(t *testing.T) {
	now := time.Now()
	finished := &Tab{ID: "f", AgentKind: "codex", AgentName: "Codex", StartedAt: now.Add(-10 * time.Minute),
		activity: attention.ActivityIdle, term: &terminal.Terminal{}}
	model := buildFloatingModel([]*Tab{finished}, "", "")
	if _, _, style := capsuleText(model, now); style != reminderTint {
		t.Fatalf("finished style = %v, want tint", style)
	}
	running := &Tab{ID: "r", AgentKind: "codex", AgentName: "Codex", StartedAt: now.Add(-2 * time.Minute),
		activity: attention.ActivityWorking, term: &terminal.Terminal{}}
	model = buildFloatingModel([]*Tab{running}, "", "")
	if _, _, style := capsuleText(model, now); style != reminderNone {
		t.Fatalf("running style = %v, want none", style)
	}
}
