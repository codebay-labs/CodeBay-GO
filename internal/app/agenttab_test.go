package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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

// TestModelPickerSearchesAndGroups checks the model popover groups by provider,
// filters by its search field, and closes on a pick.
func TestModelPickerSearchesAndGroups(t *testing.T) {
	state := homeTestApp(t)
	tab := state.runs.OpenAgent("p1", "/Users/wu/Harbor", "openCode", "OpenCode", "OpenCode")
	state.setActiveRun(tab.ID)
	// A resumed session, so the tab draws its own view instead of the cover.
	tab.agentSession = "s1"
	tab.agentConfig = []acp.ConfigOption{{
		ID: "model", Name: "Model", Category: "model", CurrentValue: "opencode-go/GLM-5.4",
		Options: []acp.ConfigValue{
			{Value: "opencode/Big Pickle"},
			{Value: "opencode-go/GLM-5.4"},
			{Value: "opencode-go/Grok 4.7"},
		},
	}}
	tab.modelPickerOpen = true
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	for _, text := range []string{"opencode", "opencode-go", "opencode/Big Pickle", "opencode-go/Grok 4.7"} {
		if !tt.HasText(text) {
			t.Fatalf("picker missing %q; texts = %v", text, tt.Texts())
		}
	}
	field, ok := tt.Find("搜索模型")
	if !ok {
		t.Fatalf("no search field; texts = %v", tt.Texts())
	}
	tt.ClickAt(field.X+field.W/2, field.Y+field.H/2)
	tt.Type("glm")
	tt.Frame()
	if tt.HasText("opencode/Big Pickle") || tt.HasText("opencode-go/Grok 4.7") {
		t.Fatalf("query did not filter; texts = %v", tt.Texts())
	}
	row, ok := tt.Find("opencode-go/GLM-5.4")
	if !ok {
		t.Fatalf("match lost; texts = %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	if tab.modelPickerOpen {
		t.Fatal("pick left the picker open")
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
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	// agentOpenChange reads git off-thread; wait for the middle diff tab.
	deadline := time.Now().Add(2 * time.Second)
	for state.diffActive == nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if state.diffActive == nil || state.diffActive.change.Path != "b.go" {
		t.Fatalf("click did not open the middle diff tab: %+v", state.diffActive)
	}
}
