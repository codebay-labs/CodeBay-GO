package app

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// TestPermissionPreferencePersistsAcrossCovers verifies that switching
// permissions saves per (remote, agentKind) and pre-selects on the next cover.
func TestPermissionPreferencePersistsAcrossCovers(t *testing.T) {
	a := New()
	cache, err := remotecache.Open(filepath.Join(t.TempDir(), "cache.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	a.remoteCache = cache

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

	tt := ui.NewTester(func(c *ui.Context) { a.agentTabView(c, tab) }, 980, 760)
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "Auto") {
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

// TestGlobalApprovalBannerAndJumpFromCodeMode verifies that working in Code
// mode surfaces a global approval banner and jumping records a return anchor.
func TestGlobalApprovalBannerAndJumpFromCodeMode(t *testing.T) {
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

	tt := ui.NewTester(func(c *ui.Context) { a.globalApprovalBanner(c) }, 980, 120)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "Refactor API") || !strings.Contains(joined, "Edit router.go") {
		t.Fatalf("global approval banner missing session/tool summary: %q", joined)
	}

	// Jump via shortcut helper from Code mode -> switches project + Agent mode + records return anchor.
	a.jumpToPendingApproval(1)
	if a.mode() != workspace.Agent || a.activeProject != "p2" || a.activeTab != tab.ID {
		t.Fatalf("after jump: mode=%v project=%q tab=%q", a.mode(), a.activeProject, a.activeTab)
	}
	if !a.returnTo.active || a.returnTo.mode != workspace.Code {
		t.Fatalf("return anchor = %+v, want active Code anchor", a.returnTo)
	}
	a.returnFromAnchor()
	if a.mode() != workspace.Code {
		t.Fatalf("after returnFromAnchor: mode=%v, want Code", a.mode())
	}
}
