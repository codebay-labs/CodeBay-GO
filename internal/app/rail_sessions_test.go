package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// TestPlanRailSessionsMergesRunningIntoHistory checks the rail's one row per
// conversation: a running tab whose history row shows is that row (with its
// green dot), not a row above it; a fresh tab or one folded out of the history
// keeps a row of its own, so nothing running disappears.
func TestPlanRailSessionsMergesRunningIntoHistory(t *testing.T) {
	merged := &Tab{ID: "tab-a", SessionID: "s-1"}
	fresh := &Tab{ID: "tab-b"}
	folded := &Tab{ID: "tab-c", SessionID: "s-2"}
	history := []agentsession.AgentSession{{ID: "s-1"}, {ID: "s-2"}}

	plan := planRailSessions([]*Tab{merged, fresh, folded}, history, 1)
	if len(plan.history) != 1 || plan.history[0].ID != "s-1" {
		t.Fatalf("history = %v, want the one row under the fold", plan.history)
	}
	if len(plan.running) != 2 || plan.running[0] != fresh || plan.running[1] != folded {
		t.Errorf("running rows = %v, want the fresh and the folded tabs", plan.running)
	}
	if plan.runners["s-1"] != merged {
		t.Errorf("the s-1 row runs in %v, want the merged tab", plan.runners["s-1"])
	}

	// Everything under the fold is shown: only the fresh tab is left running.
	all := planRailSessions([]*Tab{merged, fresh, folded}, history, 0)
	if len(all.history) != 2 {
		t.Fatalf("history = %v, want both rows", all.history)
	}
	if len(all.running) != 1 || all.running[0] != fresh {
		t.Errorf("running rows = %v, want the fresh tab alone", all.running)
	}
}

// TestResumeRunningSessionActivatesItsTab checks that restoring a conversation
// that is already live focuses its tab: one transcript never runs twice.
func TestResumeRunningSessionActivatesItsTab(t *testing.T) {
	state := New()
	project := projects.Project{ID: "p1", Name: "P", Path: t.TempDir()}
	tab := &Tab{ID: "tab-1", ProjectID: project.ID, Surface: "main", SessionID: "s-1"}
	state.runs.tabs = append(state.runs.tabs, tab)
	state.activeTab = ""
	session := agentsession.AgentSession{ID: "s-1", Agent: agentsession.ClaudeCode, ProjectID: project.ID, Title: "hi"}

	state.openSession(project, session)
	if state.activeTab != tab.ID {
		t.Errorf("active tab = %q, want the tab already running the conversation", state.activeTab)
	}
	if got := len(state.runs.List()); got != 1 {
		t.Errorf("tabs = %d, want the one tab: no second agent over the same history", got)
	}
}

// railTestState is a rail with one project, one history row and the given tabs.
func railTestState(t *testing.T, session agentsession.AgentSession, tabs ...*Tab) (*App, *ui.Tester) {
	t.Helper()
	state := New()
	state.palette = Light()
	state.railWidth = railWidth
	state.expanded = map[string]bool{"p:p1": true}
	state.projectList = []projects.Project{{ID: "p1", Name: "Proj", Path: t.TempDir()}}
	state.activeProject = "p1"
	state.sessions = map[string][]agentsession.AgentSession{"p1": {session}}
	state.runs.tabs = append(state.runs.tabs, tabs...)
	tt := ui.NewTester(func(c *ui.Context) { state.drawer(c) }, int(railWidth), 800)
	return state, tt
}

func countText(tt *ui.Tester, text string) int {
	n := 0
	for _, got := range tt.Texts() {
		if got == text {
			n++
		}
	}
	return n
}

// TestRailDrawsRunningSessionOnce draws the rail itself: a conversation that
// is running is its history row wearing the running state, and not also a
// running row of its own above it.
func TestRailDrawsRunningSessionOnce(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library: %v", err)
	}
	conn := newTestConn()
	defer conn.Close()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	defer term.Close()

	session := agentsession.AgentSession{
		ID: "s-1", Agent: agentsession.ClaudeCode, ProjectID: "p1",
		Title: "会话标题", LastActiveAt: time.Now(),
	}
	tab := &Tab{ID: "tab-1", ProjectID: "p1", Surface: "main", AgentKind: "claudeCode", SessionID: "s-1", Title: "claude - 会话标题", term: term}
	_, tt := railTestState(t, session, tab)
	tt.Frame()

	if n := countText(tt, "会话标题"); n != 1 {
		t.Errorf("the history title appears %d times, want once: one row per conversation", n)
	}
	if n := countText(tt, "claude - 会话标题"); n != 0 {
		t.Errorf("a running row of its own was drawn %d times for a session with a history row", n)
	}
	if n := countText(tt, tr("运行中", "Running")); n != 1 {
		t.Errorf("the running state appears %d times on the history row, want once", n)
	}

	// A session the index has not caught up with yet keeps a running row, or it
	// would be invisible until the transcript is scanned.
	fresh := &Tab{ID: "tab-2", ProjectID: "p1", Surface: "main", AgentKind: "claudeCode", Title: "新会话", term: term}
	_, tt2 := railTestState(t, session, tab, fresh)
	tt2.Frame()
	if n := countText(tt2, "新会话"); n != 1 {
		t.Errorf("the fresh session's running row appears %d times, want once", n)
	}
	if n := countText(tt2, "会话标题"); n != 1 {
		t.Errorf("the history row appears %d times with a second tab running, want once", n)
	}
}

// TestActivityRailModeButtons checks the permanent rail: clicking a mode
// switches to it and opens a folded drawer, since the click asks for the
// mode's list, not just its middle column.
func TestActivityRailModeButtons(t *testing.T) {
	state := New()
	state.palette = Light()
	state.railWidth = railWidth
	state.projectList = []projects.Project{{ID: "p1", Name: "Proj", Path: t.TempDir()}}
	state.activeProject = "p1"
	state.railCollapsed = true
	tt := ui.NewTester(func(c *ui.Context) { state.activityRail(c) }, int(activityRailWidth)+1, 800)
	tt.Frame()
	if err := tt.Click("Git"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.mode() != workspace.Git {
		t.Fatalf("mode = %v, want Git after its rail button", state.mode())
	}
	if state.railCollapsed {
		t.Fatal("a mode click left the drawer folded")
	}
}

// TestSessionRecordGoneSkipsRemoteStat proves a remote transcript is not stat'ed
// on this host: its file lives over the bridge, so a local miss is not a deletion.
func TestSessionRecordGoneSkipsRemoteStat(t *testing.T) {
	missing := agentsession.FileURLForPath(t.TempDir() + "/gone.jsonl")
	s := agentsession.AgentSession{ID: "s", FileURL: &missing}
	if !sessionRecordGone(projects.Project{ID: "p"}, s) {
		t.Fatal("a local transcript that is gone must read as gone")
	}
	if sessionRecordGone(projects.Project{ID: "p", Remote: "cc"}, s) {
		t.Fatal("a remote transcript must not be stat'ed on this host")
	}
	if !sessionRecordGone(projects.Project{ID: "p", Remote: "cc"}, agentsession.AgentSession{ID: "s"}) {
		t.Fatal("a row without a transcript is gone wherever it lives")
	}
}

// TestResumeRunningACPSessionActivatesExistingTab proves an already-open ACP
// conversation (whose session ID lives in agentSession) is recognized by both
// the rail and openSession, focusing the existing tab instead of opening a
// duplicate tab.
func TestResumeRunningACPSessionActivatesExistingTab(t *testing.T) {
	state := New()
	project := projects.Project{ID: "p1", Name: "base", Path: "/home/dev/base", Remote: "ssh-host"}
	tab := state.runs.OpenAgent(project.ID, project.Path, "antigravity", "Antigravity", "Casual Greeting")
	tab.agentSession = "conv-123"
	tab.agentStatus = "ready"
	state.activeTab = ""
	state.activeMode = workspace.Code

	session := agentsession.AgentSession{
		ID:        "conv-123",
		Agent:     agentsession.Antigravity,
		ProjectID: project.ID,
		Title:     "Casual Greeting",
	}

	plan := planRailSessions([]*Tab{tab}, []agentsession.AgentSession{session}, 10)
	if plan.runners["conv-123"] != tab {
		t.Fatalf("railRunners did not match ACP tab: %v", plan.runners)
	}
	if len(plan.running) != 0 {
		t.Fatalf("ACP tab with matching history row should merge into history row, got %d extra running rows", len(plan.running))
	}

	state.openSession(project, session)
	if state.mode() != workspace.Code || !state.showsAgent() {
		t.Fatalf("mode = %v, want editor with Agent visible", state.mode())
	}
	if state.activeTab != tab.ID {
		t.Fatalf("activeTab = %q, want %q", state.activeTab, tab.ID)
	}
	if got := len(state.runs.List()); got != 1 {
		t.Fatalf("tabs = %d, want 1 (no duplicate ACP tab)", got)
	}
}

func TestActivityRailRightTooltip(tst *testing.T) {
	a := New()
	a.palette = Light()
	tt := ui.NewTester(func(c *ui.Context) { a.activityRail(c) }, 480, 600)
	tt.Frame()
	button, ok := tt.Find("Git")
	if !ok {
		tst.Fatal("missing Git button")
	}
	tt.Move(button.X+button.W/2, button.Y+button.H/2)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	tip, ok := tt.Find(t("Git 工作台", "Git workbench") + " ⌘3")
	if !ok || tip.X <= button.X+button.W || tip.Y > button.Y+button.H || tip.Y+tip.H < button.Y {
		tst.Fatalf("expected a right-side tip, got button %v tip %v texts %v", button, tip, tt.Texts())
	}
}
