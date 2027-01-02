package app

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// TestPermissionPreferencePersistsAcrossCovers verifies that switching
// permissions saves per (remote, agentKind) and pre-selects on the next cover.
func TestPermissionPreferencePersistsAcrossCovers(t *testing.T) {
	a := New()
	wireTestRPC(t, a)

	cover1 := a.runs.OpenAgent("p1", "/tmp/work", "claudeCode", "Claude Code", "New")
	cover1.cover = true
	cover1.agentModes = []acp.ModeOption{
		{ID: "ask", Name: "Ask"},
		{ID: "auto", Name: "Auto"},
	}
	cover1.agentCurrentMode = "ask"

	a.agentSetConfig(cover1, "mode", "auto")

	pref, ok := a.loadPermissionPref("", "claudeCode")
	if !ok || pref.Kind != "mode" || pref.Value != "auto" {
		t.Fatalf("persisted pref = %+v (ok=%v), want mode=auto", pref, ok)
	}
	if _, ok := a.loadPermissionPref("remote-box", "claudeCode"); ok {
		t.Fatal("local preference leaked into remote host scope")
	}

	// Next cover loads the catalog and automatically inherits "auto".
	cover2 := a.runs.OpenAgent("p1", "/tmp/work", "claudeCode", "Claude Code", "New 2")
	cover2.cover = true
	cover2.agentModes = []acp.ModeOption{
		{ID: "ask", Name: "Ask"},
		{ID: "auto", Name: "Auto"},
	}
	cover2.agentCurrentMode = "ask"
	a.applyPermissionPrefToCover(cover2, "", "claudeCode")
	if cover2.agentCurrentMode != "auto" {
		t.Fatalf("cover2 current mode = %q, want auto", cover2.agentCurrentMode)
	}
	initPerm := a.resolveInitialPermission(cover2, "", "claudeCode")
	if initPerm == nil || initPerm.Kind != "mode" || initPerm.Value != "auto" {
		t.Fatalf("initial permission = %+v, want mode=auto", initPerm)
	}
}

// TestPendingPermissionBarRenders verifies the queued permission switch bar
// shows above the composer with interrupt-and-apply and cancel controls.
func TestPendingPermissionBarRenders(t *testing.T) {
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{{ID: "p1", Name: "Proj", Path: t.TempDir()}}
	a.activeProject = "p1"
	tab := a.runs.OpenAgent("p1", a.projectList[0].Path, "claudeCode", "Claude Code", "Working")
	tab.agentStatus = acpservice.StatusRunning
	tab.agentModes = []acp.ModeOption{{ID: "ask", Name: "Ask"}, {ID: "auto", Name: "Auto"}}
	tab.agentCurrentMode = "ask"
	tab.agentPendingPerm = &acpservice.PendingPermission{Kind: "mode", Value: "auto"}
	a.setActiveRun(tab.ID)

	tt := ui.NewTester(func() { a.agentTabView(tab) }, 980, 760)
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, tr("自动模式", "Auto")) {
		t.Fatalf("pending permission target not shown; texts = %q", joined)
	}
	if _, ok := tt.Find(tr("立即打断生效", "Interrupt & apply")); !ok {
		t.Fatalf("interrupt & apply button missing; texts = %v", tt.Texts())
	}
}

// TestACPNotificationFiresWhenWindowUnfocused verifies background-window
// notifications for tool approvals, elicitations, deduplication, and completion.
func TestACPNotificationFiresWhenWindowUnfocused(t *testing.T) {
	a := New()
	a.projectList = []projects.Project{{ID: "p1", Name: "Harbor", Path: "/tmp/harbor"}}
	a.activeProject = "p1"
	tab := a.runs.OpenAgent("p1", "/tmp/harbor", "claudeCode", "Claude Code", "Fix auth")
	tab.agentStatus = acpservice.StatusRunning
	a.setActiveRun(tab.ID)

	type notice struct {
		title, subtitle, body, tabID string
		urgent                       bool
	}
	var got []notice
	a.notifyHook = func(title, subtitle, body, tabID string, urgent bool) {
		got = append(got, notice{title, subtitle, body, tabID, urgent})
	}

	sendEv := func(kind string, payload any) {
		raw, _ := json.Marshal(payload)
		a.applyAgentEvent(protocol.Event{Type: kind, Payload: raw})
	}

	// Window focused on the active tab: no desktop notification should fire.
	a.windowFocused = true
	sendEv(protocol.EventAgentRequest, acpservice.RequestEvent{
		ID: tab.ID, RequestID: 1, Pending: 1,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{
				Title:    "Run tests",
				Kind:     "execute",
				RawInput: json.RawMessage(`{"command":"go test ./..."}`),
			},
		},
	})
	if len(got) != 0 {
		t.Fatalf("focused active tab fired unexpected notification: %+v", got)
	}

	// Window unfocused: next queued approval (new RequestID) MUST notify with command summary.
	a.windowFocused = false
	sendEv(protocol.EventAgentRequest, acpservice.RequestEvent{
		ID: tab.ID, RequestID: 2, Pending: 1,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{
				Title:    "Run build",
				Kind:     "execute",
				RawInput: json.RawMessage(`{"command":"make build"}`),
			},
		},
	})
	if len(got) != 1 {
		t.Fatalf("unfocused approval fired %d notices, want 1", len(got))
	}
	if !strings.Contains(got[0].body, "make build") || !got[0].urgent || got[0].tabID != tab.ID {
		t.Fatalf("unexpected approval notice: %+v", got[0])
	}
	if !strings.Contains(got[0].subtitle, "Claude Code") || !strings.Contains(got[0].subtitle, "Harbor") {
		t.Fatalf("subtitle = %q, want Agent · Project", got[0].subtitle)
	}

	// Duplicate event for RequestID 2 must be deduplicated.
	sendEv(protocol.EventAgentRequest, acpservice.RequestEvent{
		ID: tab.ID, RequestID: 2, Pending: 1,
		Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "Run build"}},
	})
	if len(got) != 1 {
		t.Fatalf("duplicate RequestID fired again: %+v", got)
	}

	// Elicitation also notifies when unfocused.
	sendEv(protocol.EventAgentElicit, acpservice.ElicitEvent{
		ID: tab.ID, RequestID: 3, Pending: 1,
		Request: acp.ElicitationRequest{Message: "Choose target branch?"},
	})
	if len(got) != 2 || !strings.Contains(got[1].body, "Choose target branch?") {
		t.Fatalf("elicitation notice = %+v", got)
	}

	// Pending summary reflects both approval and elicitation, then clears when Ready.
	if _, n := a.pendingApprovalSummary(); n != 2 {
		t.Fatalf("pending count = %d, want 2", n)
	}
	sendEv(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: tab.ID, Status: acpservice.StatusReady,
	})
	if _, n := a.pendingApprovalSummary(); n != 0 {
		t.Fatalf("pending count after Ready = %d, want 0", n)
	}
	if len(got) != 3 || got[2].urgent {
		t.Fatalf("completion notice missing or urgent: %+v", got)
	}
}

// TestApprovalSnackbarAndJumpFromCodeMode verifies that working in Code mode
// surfaces a bottom-right approval snackbar with direct actions, and viewing
// the pending session records a return anchor.
func TestApprovalSnackbarAndJumpFromCodeMode(t *testing.T) {
	a := New()
	a.palette = Light()
	a.projectList = []projects.Project{
		{ID: "p1", Name: "Alpha", Path: t.TempDir()},
		{ID: "p2", Name: "Beta", Path: t.TempDir()},
	}
	a.activeProject = "p1"
	a.activeMode = workspace.Code

	tab := a.runs.OpenAgent("p2", a.projectList[1].Path, "codex", "Codex", "Refactor API")
	tab.agentStatus = acpservice.StatusNeedsInput
	tab.agentRequest = &agentPendingRequest{
		ID: 10,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: "Edit router.go", Kind: "edit"},
			Options: []acp.PermissionOption{
				{OptionID: "once", Name: "Allow once", Kind: "allow_once"},
				{OptionID: "always", Name: "Always allow", Kind: "allow_always"},
			},
		},
	}
	tab.agentRequestPending = 1

	tt := ui.NewTester(func() { a.appNotifications() }, 980, 600)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"需要你的审批", "Refactor API", "Edit router.go", "允许一次", "拒绝", "查看"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("approval snackbar missing %q: %q", want, joined)
		}
	}
	if err := tt.Click("查看"); err != nil {
		t.Fatalf("view button: %v", err)
	}
	if a.mode() != workspace.Agent || a.activeProject != "p2" || a.activeTab != tab.ID {
		t.Fatalf("after view: mode=%v project=%q tab=%q", a.mode(), a.activeProject, a.activeTab)
	}
	if !a.returnTo.active || a.returnTo.mode != workspace.Code {
		t.Fatalf("return anchor = %+v, want active Code anchor", a.returnTo)
	}
	a.returnFromAnchor()
	if a.mode() != workspace.Code {
		t.Fatalf("after returnFromAnchor: mode=%v, want Code", a.mode())
	}

	// The shortcut helper still jumps to the pending tab and records the anchor.
	a.activeProject = "p1"
	a.activeTab = ""
	a.jumpToPendingApproval(1)
	if a.mode() != workspace.Agent || a.activeProject != "p2" || a.activeTab != tab.ID {
		t.Fatalf("after jump: mode=%v project=%q tab=%q", a.mode(), a.activeProject, a.activeTab)
	}
}

// TestChannelApprovalSnackbarDirectApprove verifies channel member approvals
// appear as a snackbar and allow/reject directly without navigating to the topic.
func TestChannelApprovalSnackbarDirectApprove(t *testing.T) {
	a := New()
	// Approval commands now require a live daemon link; attach a stub client so
	// the direct approve action can reach the RPC boundary.
	a.agentRPC = fakeControlAgent(t)
	a.palette = Light()
	a.activeMode = workspace.Code
	ch := channels.Channel{
		ID:   "ch1",
		Name: "研发频道",
		Members: []channels.Member{
			{ID: "m1", Handle: "dev", DisplayName: "开发", AgentKind: "claudeCode"},
		},
		Topics: []channels.Topic{{ID: "t1", Title: "新增报表导出"}},
	}
	key := channels.SessionKey(ch.ID, "t1", "m1")
	a.channels = &channelsState{
		list: []channels.Channel{ch},
		sessions: map[string]*channelMemberSession{
			key: {
				channelID: ch.ID,
				topicID:   "t1",
				memberID:  "m1",
				request: &agentPendingRequest{
					ID: 7,
					Request: acp.PermissionRequest{
						ToolCall: acp.ToolCall{Title: "Run command", RawInput: json.RawMessage(`{"command":"make test"}`)},
						Options: []acp.PermissionOption{
							{OptionID: "allow_once", Name: "允许一次", Kind: "allow_once"},
							{OptionID: "reject_once", Name: "拒绝", Kind: "reject_once"},
						},
					},
				},
				requestPending: 1,
			},
		},
	}
	tt := ui.NewTester(func() { a.appNotifications() }, 980, 600)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"群聊成员需要审批", "开发", "#研发频道 / 新增报表导出", "$ make test", "允许一次", "拒绝", "查看"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("channel approval snackbar missing %q: %q", want, joined)
		}
	}
	if err := tt.Click("允许一次"); err != nil {
		t.Fatalf("allow button: %v", err)
	}
	// The stub returns an RPC error. A failed click must not erase the
	// permission request or falsely represent it as accepted.
	waitForCondition(t, tt, func() bool { return tt.HasText("stub control plane") }, "failed approval response")
	if n := len(a.channelApprovalsForTopic(ch.ID, "t1")); n != 1 {
		t.Fatalf("failed snackbar approval was lost: %d", n)
	}
}

// TestPermissionLabelsLocalizeEnglishAgentText verifies known English permission
// options and modes from ACP agents render in the app language.
func TestPermissionLabelsLocalizeEnglishAgentText(t *testing.T) {
	optionCases := []struct {
		opt  acp.PermissionOption
		want string
	}{
		{acp.PermissionOption{Name: "Yes", Kind: "allow_once"}, tr("允许", "Yes")},
		{acp.PermissionOption{Name: "Allow once", Kind: "allow_once"}, tr("允许一次", "Allow once")},
		{acp.PermissionOption{Name: "Yes, and don't ask again for rtk ls * commands", Kind: "allow_always"},
			tr("允许，且不再询问 rtk ls * 命令", "Yes, and don't ask again for rtk ls * commands")},
		{acp.PermissionOption{Name: "No", Kind: "reject_once"}, tr("拒绝", "No")},
		{acp.PermissionOption{Name: "Run custom", Kind: "allow_once"}, "Run custom"},
		{acp.PermissionOption{Kind: "allow_once"}, tr("允许一次", "Allow once")},
	}
	for _, tc := range optionCases {
		if got := permissionOptionLabel(tc.opt); got != tc.want {
			t.Fatalf("permissionOptionLabel(%+v) = %q, want %q", tc.opt, got, tc.want)
		}
	}
	modeCases := []struct {
		id, name, want string
	}{
		{"manual", "Manual", tr("手动确认", "Manual")},
		{"acceptEdits", "Accept edits", tr("接受编辑", "Accept edits")},
		{"plan", "Plan", tr("计划模式", "Plan")},
		{"auto", "Auto", tr("自动模式", "Auto")},
		{"bypassPermissions", "Bypass permissions", tr("绕过权限", "Bypass permissions")},
		{"custom", "自动改代码", "自动改代码"},
	}
	for _, tc := range modeCases {
		if got := permissionModeLabel(tc.id, tc.name); got != tc.want {
			t.Fatalf("permissionModeLabel(%q, %q) = %q, want %q", tc.id, tc.name, got, tc.want)
		}
	}
}

// TestAgentApprovalBarLocalizesOptions verifies the inline approval bar uses
// localized labels and does not append a duplicate reject button.
func TestAgentApprovalBarLocalizesOptions(t *testing.T) {
	a := New()
	a.palette = Light()
	tab := a.runs.OpenAgent("p1", "/tmp/work", "claudeCode", "Claude Code", "Approve")
	tab.agentRequest = &agentPendingRequest{
		ID: 1,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: "Run rtk ls", Kind: "execute"},
			Options: []acp.PermissionOption{
				{OptionID: "yes", Name: "Yes", Kind: "allow_once"},
				{OptionID: "always", Name: "Yes, and don't ask again for rtk ls * commands", Kind: "allow_always"},
				{OptionID: "no", Name: "No", Kind: "reject_once"},
			},
		},
	}
	tt := ui.NewTester(func() { a.agentComposerApprovalBar(tab) }, 900, 400)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{tr("允许", "Yes"), tr("允许，且不再询问 rtk ls * 命令", "Yes, and don't ask again for rtk ls * commands"), tr("拒绝", "No")} {
		if !strings.Contains(joined, want) {
			t.Fatalf("approval bar missing %q: %q", want, joined)
		}
	}
	for _, unwanted := range []string{"Yes, and don't ask again", "\nYes\n", "\nNo\n"} {
		if strings.Contains(joined, unwanted) {
			t.Fatalf("approval bar kept English label %q: %q", unwanted, joined)
		}
	}
}

// TestAgentPermissionButtonOnlyRendersForNativeChoices verifies an ACP agent
// without permission modes/config (DeepSeek Harness) gets no footer control,
// while agents advertising config or session modes still show their picker.
func TestAgentPermissionButtonOnlyRendersForNativeChoices(t *testing.T) {
	a := New()
	a.palette = Light()
	tab := a.runs.OpenAgent("p1", "/tmp/work", "deepSeek", "DeepSeek", "DSH")
	render := func() *ui.Tester {
		tt := ui.NewTester(func() {
			ui.Row().Children(func() { a.agentPermissionButton(tab) })
		}, 420, 80)
		tt.Frame()
		return tt
	}
	if tt := render(); len(tt.Texts()) != 0 {
		t.Fatalf("agent without permission options rendered controls: %v", tt.Texts())
	}

	tab.agentModes = []acp.ModeOption{{ID: "auto", Name: "Auto"}}
	tab.agentCurrentMode = "auto"
	if tt := render(); !strings.Contains(strings.Join(tt.Texts(), "\n"), tr("自动模式", "Auto")) {
		t.Fatalf("native session mode control missing: %v", tt.Texts())
	}

	tab.agentModes = nil
	tab.agentCurrentMode = ""
	tab.agentConfig = []acp.ConfigOption{{
		ID: "mode", Name: "Mode", Category: "mode", CurrentValue: "ask",
		Options: []acp.ConfigValue{{Value: "ask", Name: "Ask"}, {Value: "plan", Name: "Plan"}},
	}}
	if tt := render(); !strings.Contains(strings.Join(tt.Texts(), "\n"), tr("逐次确认", "Ask each time")) {
		t.Fatalf("native mode config control missing: %v", tt.Texts())
	}
}

// TestAgentApprovalBarOmitsSyntheticAlwaysAllow verifies the approval bar only
// shows options the agent actually offered, without a client-side Always allow
// fallback for agents lacking native permission modes.
func TestAgentApprovalBarOmitsSyntheticAlwaysAllow(t *testing.T) {
	a := New()
	a.palette = Light()
	tab := a.runs.OpenAgent("p1", "/tmp/work", "deepSeek", "DeepSeek", "DSH")
	tab.agentRequest = &agentPendingRequest{
		ID: 1,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: "Run tests", Kind: "execute"},
			Options: []acp.PermissionOption{
				{OptionID: "yes", Name: "Yes", Kind: "allow_once"},
				{OptionID: "no", Name: "No", Kind: "reject_once"},
			},
		},
	}
	tt := ui.NewTester(func() { a.agentComposerApprovalBar(tab) }, 900, 400)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, unwanted := range []string{tr("始终允许", "Always allow"), "Always allow"} {
		if strings.Contains(joined, unwanted) {
			t.Fatalf("approval bar synthesized %q for agent without allow_always: %q", unwanted, joined)
		}
	}
	for _, want := range []string{tr("允许", "Yes"), tr("拒绝", "No")} {
		if !strings.Contains(joined, want) {
			t.Fatalf("approval bar missing offered option %q: %q", want, joined)
		}
	}
}
