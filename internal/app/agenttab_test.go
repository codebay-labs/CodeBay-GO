package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestAgentEventsFoldIntoTheTab(t *testing.T) {
	a := &App{runs: NewSessions(func(f func()) { f() }, func() terminal.Options { return terminal.Options{} })}
	tab := a.runs.OpenAgent("p1", "/tmp", "deepSeek", "DeepSeek", "demo")
	a.activeTab = tab.ID

	emit := func(kind string, payload any) {
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		a.applyAgentEvent(protocol.Event{Type: kind, Payload: body})
	}

	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: tab.ID, Index: 0, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "Hel"},
	})
	emit(protocol.EventAgentAppend, acpservice.AppendEvent{ID: tab.ID, Index: 0, Text: "lo"})
	if got := tab.agentEntries[0].Text; got != "Hello" {
		t.Fatalf("text %q", got)
	}

	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: tab.ID, Status: acpservice.StatusNeedsInput, Title: "Fix login", SessionID: "s1",
	})
	if tab.agentStatus != acpservice.StatusNeedsInput || tab.Title != "Fix login" || tab.agentSession != "s1" {
		t.Fatalf("tab after status: %+v", tab)
	}
	if !tab.NeedsAttention() {
		t.Fatal("a waiting agent must draw attention")
	}

	emit(protocol.EventAgentRequest, acpservice.RequestEvent{
		ID: tab.ID, RequestID: 7,
		Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "Run tests", Kind: "execute"}},
	})
	if tab.agentRequest == nil || tab.agentRequest.ID != 7 {
		t.Fatalf("request %+v", tab.agentRequest)
	}

	emit(protocol.EventAgentExit, acpservice.ExitEvent{ID: tab.ID, Code: 0})
	if tab.agentRequest != nil {
		t.Fatal("an exited session keeps no approval request")
	}
}

// TestAgentDockStacksSessionGit checks the Agent dock drops the face strip and
// both helper captions, keeps the worktrees above, and lists only the active
// session's changes below, each opening the middle diff tab.
func TestAgentDockStacksSessionGit(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	tab.agentSession = "s1"
	tab.agentChanges = []acpservice.FileStat{
		{Path: "a.go", Kind: "modified", Area: "unstaged", Added: 2, Removed: 1},
		{Path: "b.go", Kind: "modified", Area: "unstaged", Added: 3, Removed: 0},
	}
	state.setActiveRun(tab.ID)
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, gone := range []string{"辅助面板", "辅助信息 · 不替代主导航", "终端"} {
		if tt.HasText(gone) {
			t.Fatalf("agent dock still shows %q; texts = %v", gone, tt.Texts())
		}
	}
	if !tt.HasText("工作区") || !tt.HasText("本轮 2 个文件") {
		t.Fatalf("agent dock missing its stacked panes; texts = %v", tt.Texts())
	}
	row, ok := tt.Find("b.go")
	if !ok {
		t.Fatalf("no session file row; texts = %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Frame()
	// Clicking a changed file inside Agent mode opens the right-side Inspector
	// Diff view without leaving the conversation or polluting the tab strip.
	if agentInspectorKind(tab) != agentInspectorDiff || tab.agentSplitDiffPath != "b.go" {
		t.Fatalf("click did not open Agent Inspector Diff: kind=%q path=%q", agentInspectorKind(tab), tab.agentSplitDiffPath)
	}
	if state.mode() != workspace.Agent || state.diffActive != nil {
		t.Fatalf("click left Agent mode or opened Git diff tab: mode=%v diff=%+v", state.mode(), state.diffActive)
	}
}
