package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// modelTab builds a tab with just the fields the panel reads. Real terminals
// are not needed: the model never draws one.
func modelTab(id, kind, name string, started time.Time) *Tab {
	return &Tab{ID: id, AgentKind: kind, AgentName: name, StartedAt: started, term: &terminal.Terminal{}}
}

func modelNow() time.Time { return time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC) }

func TestBuildFloatingModelGroupsByAgent(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("c1", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
		modelTab("c2", "claudecode", "Claude Code", now.Add(-2*time.Minute)),
		modelTab("d1", "deepseek", "DeepSeek", now.Add(-5*time.Minute)),
		modelTab("x1", "codex", "Codex", now.Add(-7*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "")
	if len(model.agents) != 3 {
		t.Fatalf("agents = %d, want 3", len(model.agents))
	}
	names := []string{model.agents[0].Name, model.agents[1].Name, model.agents[2].Name}
	want := []string{"Claude Code", "Codex", "DeepSeek"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("agent order = %v, want %v", names, want)
		}
	}
	// Newest first inside one agent.
	claude := model.agents[0]
	if len(claude.Tabs) != 2 || claude.Tabs[0].ID != "c2" || claude.Tabs[1].ID != "c1" {
		t.Fatalf("claude tabs = %v", []string{claude.Tabs[0].ID, claude.Tabs[1].ID})
	}
}

// Tabs without a program, which is the window's blank page, are not sessions.
func TestBuildFloatingModelSkipsTablEssTabs(t *testing.T) {
	model := buildFloatingModel([]*Tab{{ID: "blank"}, nil}, "", "")
	if !model.empty() {
		t.Fatalf("model has %d agents, want none", len(model.agents))
	}
	if _, _, ok := model.current(); ok {
		t.Fatal("an empty model reported a current agent")
	}
}

func TestBuildFloatingModelRemembersAgentAndSession(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("c1", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
		modelTab("d1", "deepseek", "DeepSeek", now.Add(-5*time.Minute)),
		modelTab("d2", "deepseek", "DeepSeek", now.Add(-1*time.Minute)),
	}
	// The remembered session wins, and brings its agent with it.
	model := buildFloatingModel(tabs, "claudecode", "d1")
	if got := model.currentAgentKind(); got != "deepseek" {
		t.Fatalf("agent = %q, want deepseek (the remembered session's)", got)
	}
	if tab := model.currentTab(); tab == nil || tab.ID != "d1" {
		t.Fatalf("tab = %v, want d1", tab)
	}
	// A remembered agent alone picks that agent's first session.
	model = buildFloatingModel(tabs, "claudecode", "")
	if got := model.currentAgentKind(); got != "claudecode" {
		t.Fatalf("agent = %q, want claudecode", got)
	}
	// A session that closed falls back to its agent's first.
	model = buildFloatingModel(tabs, "deepseek", "gone")
	if tab := model.currentTab(); tab == nil || tab.ID != "d2" {
		t.Fatalf("tab = %v, want d2 (the newest)", tab)
	}
}

func TestStepAgentWrapsAndShowsFirstSession(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("c1", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
		modelTab("c2", "claudecode", "Claude Code", now.Add(-9*time.Minute)),
		modelTab("d1", "deepseek", "DeepSeek", now.Add(-5*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "")
	model = model.stepSession(1) // c2
	model = model.stepAgent(1)
	if got := model.currentAgentKind(); got != "deepseek" {
		t.Fatalf("agent = %q, want deepseek", got)
	}
	model = model.stepSession(1)
	// Back around to the first agent, on its newest session.
	model = model.stepAgent(1)
	if got := model.currentAgentKind(); got != "claudecode" {
		t.Fatalf("wrapped agent = %q, want claudecode", got)
	}
	if tab := model.currentTab(); tab == nil || tab.ID != "c2" {
		t.Fatalf("wrapped tab = %v, want c2", tab)
	}
}

func TestStepAgentBackwardsWraps(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("c1", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
		modelTab("d1", "deepseek", "DeepSeek", now.Add(-5*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "")
	model = model.stepAgent(-1)
	if got := model.currentAgentKind(); got != "deepseek" {
		t.Fatalf("agent = %q, want deepseek after wrapping back", got)
	}
}

func TestStepSessionWraps(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("a", "claudecode", "Claude Code", now.Add(-30*time.Minute)),
		modelTab("b", "claudecode", "Claude Code", now.Add(-20*time.Minute)),
		modelTab("c", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "")
	seen := []string{}
	for i := 0; i < 4; i++ {
		seen = append(seen, model.currentTab().ID)
		model = model.stepSession(1)
	}
	want := []string{"c", "b", "a", "c"}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("session order = %v, want %v", seen, want)
		}
	}
	// One session on its own: stepping keeps it.
	one := buildFloatingModel(tabs[:1], "", "")
	if tab := one.stepSession(3).currentTab(); tab == nil || tab.ID != "a" {
		t.Fatalf("single session stepped to %v", tab)
	}
}

func TestAgentPositionAndSessionPosition(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("c1", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
		modelTab("c2", "claudecode", "Claude Code", now.Add(-9*time.Minute)),
		modelTab("d1", "deepseek", "DeepSeek", now.Add(-5*time.Minute)),
		modelTab("x1", "codex", "Codex", now.Add(-7*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "")
	if got, total := model.agentPosition(); got != 1 || total != 3 {
		t.Fatalf("agent position = %d/%d, want 1/3", got, total)
	}
	if got, total := model.sessionPosition(); got != 1 || total != 2 {
		t.Fatalf("session position = %d/%d, want 1/2", got, total)
	}
	// Codex has one session, so selecting a second is refused and it stays.
	model = model.stepAgent(1).selectSession(1)
	if got, total := model.sessionPosition(); got != 1 || total != 1 {
		t.Fatalf("codex session position = %d/%d, want 1/1 (one session)", got, total)
	}
}

func TestSelectAgentAndSessionClampToRange(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{modelTab("c1", "claudecode", "Claude Code", now.Add(-10*time.Minute))}
	model := buildFloatingModel(tabs, "", "")
	if got := model.selectAgent(9); got.currentAgentKind() != "claudecode" {
		t.Fatalf("selectAgent(9) moved to %q", got.currentAgentKind())
	}
	if got := model.selectAgent(-1); got.currentAgentKind() != "claudecode" {
		t.Fatalf("selectAgent(-1) moved to %q", got.currentAgentKind())
	}
	if got := model.selectSession(4); got.currentTab().ID != "c1" {
		t.Fatalf("selectSession(4) moved to %v", got.currentTab())
	}
	model = model.selectAgent(0).selectSession(0)
	if got := model.currentTab().ID; got != "c1" {
		t.Fatalf("selectSession(0) = %q", got)
	}
}

func TestDropSessionKeepsTheNeighbor(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("a", "claudecode", "Claude Code", now.Add(-30*time.Minute)),
		modelTab("b", "claudecode", "Claude Code", now.Add(-20*time.Minute)),
		modelTab("c", "claudecode", "Claude Code", now.Add(-10*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "") // current: c (newest)
	model = model.dropSession("c")
	if tab := model.currentTab(); tab == nil || tab.ID != "b" {
		t.Fatalf("after dropping c the panel shows %v, want b", tab)
	}
	model = model.dropSession("a")
	if n := len(model.agents[0].Tabs); n != 1 {
		t.Fatalf("tabs = %d, want 1", n)
	}
	// The last session takes its agent with it.
	model = model.dropSession("b")
	if !model.empty() {
		t.Fatalf("agents = %d, want none", len(model.agents))
	}
	if model.tabID != "" {
		t.Fatalf("remembered tab = %q, want empty", model.tabID)
	}
}

// Dropping a session before the current one keeps the current one on screen.
func TestDropSessionBeforeCurrent(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{
		modelTab("a", "claudecode", "Claude Code", now.Add(-30*time.Minute)),
		modelTab("b", "claudecode", "Claude Code", now.Add(-20*time.Minute)),
	}
	model := buildFloatingModel(tabs, "", "").selectSession(1) // a
	model = model.dropSession("b")
	if tab := model.currentTab(); tab == nil || tab.ID != "a" {
		t.Fatalf("current = %v, want a", tab)
	}
}

func TestStatusOf(t *testing.T) {
	now := modelNow()
	cases := []struct {
		name string
		tab  *Tab
		want sessionStatus
	}{
		{"nil", nil, statusIdle},
		{"fresh", &Tab{StartedAt: now}, statusIdle},
		{"waiting", &Tab{StartedAt: now.Add(-5 * time.Minute), attention: true}, statusWaiting},
		{"working", &Tab{StartedAt: now.Add(-5 * time.Minute), activity: attention.ActivityWorking}, statusRunning},
		{"finished", &Tab{StartedAt: now.Add(-5 * time.Minute), activity: attention.ActivityIdle}, statusFinished},
		{"exited", &Tab{StartedAt: now.Add(-5 * time.Minute), exited: true}, statusExited},
	}
	for _, tc := range cases {
		if got := statusOf(tc.tab, now); got != tc.want {
			t.Errorf("%s: status = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStatusLabel(t *testing.T) {
	cases := []struct {
		status  sessionStatus
		elapsed time.Duration
		want    string
	}{
		{statusRunning, 12 * time.Second, tr("运行中", "Running") + " 12s"},
		{statusRunning, 200 * time.Second, tr("运行中", "Running") + " 3m20s"},
		{statusRunning, 90 * time.Minute, tr("运行中", "Running") + " 1h30m"},
		{statusFinished, time.Minute, tr("已完成", "Done")},
		{statusWaiting, time.Minute, tr("待确认", "Waiting")},
		{statusExited, time.Minute, tr("已退出", "Exited")},
		{statusIdle, time.Minute, tr("空闲", "Idle")},
	}
	for _, tc := range cases {
		if got := statusLabel(tc.status, tc.elapsed); got != tc.want {
			t.Errorf("%v/%v: label = %q, want %q", tc.status, tc.elapsed, got, tc.want)
		}
	}
}

func TestShortDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{-time.Second, "0s"},
		{0, "0s"},
		{12 * time.Second, "12s"},
		{59 * time.Second, "59s"},
		{time.Minute, "1m00s"},
		{200 * time.Second, "3m20s"},
		{time.Hour, "1h00m"},
		{95 * time.Minute, "1h35m"},
	}
	for _, tc := range cases {
		if got := shortDuration(tc.in); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReminderStyle(t *testing.T) {
	cases := []struct {
		waiting, running bool
		want             reminderStyle
	}{
		{true, false, reminderPulse},
		{true, true, reminderPulse},
		{false, true, reminderNone},
		{false, false, reminderTint},
	}
	for _, tc := range cases {
		if got := reminderFor(tc.waiting, tc.running); got != tc.want {
			t.Errorf("reminderFor(%v, %v) = %v, want %v", tc.waiting, tc.running, got, tc.want)
		}
	}
	for _, style := range []reminderStyle{reminderNone, reminderTint, reminderPulse, reminderBubble} {
		if got := reminderStyleFromString(style.String()); got != style {
			t.Errorf("%v round-tripped to %v", style, got)
		}
	}
	if got := reminderStyleFromString("nonsense"); got != reminderNone {
		t.Errorf("unknown style = %v, want none", got)
	}
}

func TestCapsuleText(t *testing.T) {
	now := modelNow()
	tabs := []*Tab{modelTab("c1", "claudecode", "Claude Code", now.Add(-12*time.Second))}
	model := buildFloatingModel(tabs, "", "")
	name, status, style := capsuleText(model, now)
	if name != "Claude Code" {
		t.Fatalf("name = %q", name)
	}
	if status != tr("空闲", "Idle") && status != tr("已完成", "Done") {
		t.Fatalf("status = %q, want a settled one", status)
	}
	if style != reminderNone {
		t.Fatalf("style = %v, want none for a settled session", style)
	}

	// A session waiting on the user pulses.
	tabs[0].attention = true
	model = buildFloatingModel(tabs, "", "")
	_, status, style = capsuleText(model, now)
	if status != tr("待确认", "Waiting") {
		t.Fatalf("status = %q, want waiting", status)
	}
	if style != reminderPulse {
		t.Fatalf("style = %v, want pulse", style)
	}

	// Running counts up.
	model = buildFloatingModel([]*Tab{modelTab("r", "codex", "Codex", now.Add(-12*time.Second))}, "", "")
	model.agents[0].Tabs[0].activity = attention.ActivityWorking
	_, status, style = capsuleText(model, now)
	if status != tr("运行中", "Running")+" 12s" {
		t.Fatalf("running status = %q", status)
	}
	if style != reminderNone {
		t.Fatalf("running style = %v, want none", style)
	}
}

func TestCapsuleTextWhenEmpty(t *testing.T) {
	name, _, style := capsuleText(floatingModel{}, modelNow())
	if name != tr("没有会话", "No session") || style != reminderNone {
		t.Fatalf("empty capsule = %q/%v", name, style)
	}
}

// tr is the interface string helper, under another name so the test functions'
// own t parameter is not shadowed.
func tr(zh, en string) string { return t(zh, en) }
