package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestTrayFlyoutSnapshotSortingAndTitle(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Light()
	a.channels = &channelsState{
		loaded:   true,
		activeID: "ch-1",
		list: []channels.Channel{
			{
				ID:         "ch-1",
				ProjectKey: "CodeBay-GO",
				Name:       "研发群",
				Members: []channels.Member{
					{ID: "m1", DisplayName: "Claude", AgentKind: "claudeCode"},
					{ID: "m2", DisplayName: "Codex", AgentKind: "codex"},
				},
				Topics: []channels.Topic{
					{ID: "top-resolved", ChannelID: "ch-1", Title: "旧需求", Kind: channels.TopicFeature, Status: channels.TopicResolved, UpdatedAt: time.Now().Add(-time.Hour)},
					{ID: "top-open", ChannelID: "ch-1", Title: "普通开放话题", Kind: channels.TopicGeneral, Status: channels.TopicOpen, Verify: channels.Verify{State: channels.VerifyPass}, UpdatedAt: time.Now().Add(-10 * time.Minute)},
					{ID: "top-approval", ChannelID: "ch-1", Title: "登录态偶发失效", Kind: channels.TopicBug, Status: channels.TopicOpen, UpdatedAt: time.Now().Add(-30 * time.Minute)},
					{ID: "top-running", ChannelID: "ch-1", Title: "额度卡片改版", Kind: channels.TopicFeature, Status: channels.TopicOpen, UpdatedAt: time.Now().Add(-20 * time.Minute)},
				},
			},
		},
		daemonBacked: true,
		daemonRuntime: channelRuntimeSnapshot{
			Topics: map[string]channelTopicRuntimeSnapshot{
				"top-running": {
					Members: map[string]channels.MemberRuntime{
						"m1": {State: channels.MemberRunning},
					},
				},
			},
		},
		sessions: map[string]*channelMemberSession{
			"ch-1:top-approval:m2": {
				channelID: "ch-1",
				topicID:   "top-approval",
				memberID:  "m2",
				agentKind: "codex",
				request: &agentPendingRequest{
					ID: 7,
					Request: acp.PermissionRequest{
						ToolCall: acp.ToolCall{Title: "git status"},
					},
				},
				requestPending: 1,
			},
		},
	}

	// Quota snapshot picks the highest window.
	qst := a.quotaState()
	qst.snapshots[""] = quota.SnapshotResult{
		UpdatedAt: time.Now().Unix(),
		Providers: []quota.ProviderSnapshot{
			{
				ID: quota.KindCodex, Kind: quota.KindCodex, Name: "Codex", Status: quota.StatusOK,
				Windows: []quota.QuotaWindow{
					{Label: "5h", UsedPercent: 98, ResetAt: time.Now().Add(time.Hour).Unix()},
					{Label: "7d", UsedPercent: 46, ResetAt: time.Now().Add(48 * time.Hour).Unix()},
				},
			},
		},
	}

	snap := a.buildTrayFlyoutSnapshot()
	if len(snap.Approvals) != 1 {
		tst.Fatalf("approvals = %d, want 1", len(snap.Approvals))
	}
	if !strings.Contains(snap.Approvals[0].Summary, "git status") {
		tst.Fatalf("unexpected approval summary: %q", snap.Approvals[0].Summary)
	}
	if len(snap.Topics) != 3 {
		tst.Fatalf("topics = %d, want 3 (resolved excluded): %+v", len(snap.Topics), snap.Topics)
	}
	if snap.Topics[0].TopicID != "top-running" || snap.Topics[1].TopicID != "top-approval" || snap.Topics[2].TopicID != "top-open" {
		tst.Fatalf("unexpected topic order: %s, %s, %s", snap.Topics[0].TopicID, snap.Topics[1].TopicID, snap.Topics[2].TopicID)
	}
	if !snap.Quota.Known || snap.Quota.Label != "Codex 5h" || snap.Quota.Percent != 98 {
		tst.Fatalf("unexpected quota peak: %+v", snap.Quota)
	}
	if got := a.trayStatusTitle(); !strings.Contains(got, "1") || !strings.Contains(got, t("待审批", "pending")) {
		tst.Fatalf("trayStatusTitle (approval) = %q", got)
	}

	// Clear approvals -> shows running count.
	a.channels.sessions = nil
	if got := a.trayStatusTitle(); got != "1" {
		tst.Fatalf("trayStatusTitle (running) = %q, want 1", got)
	}

	// Clear running -> empty title.
	a.channels.daemonRuntime = channelRuntimeSnapshot{}
	if got := a.trayStatusTitle(); got != "" {
		tst.Fatalf("trayStatusTitle (idle) = %q, want empty", got)
	}
}

func TestTrayFlyoutViewRendersBusyAndIdle(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.palette = Light()
	a.channels = &channelsState{
		loaded:   true,
		activeID: "ch-1",
		list: []channels.Channel{
			{
				ID:         "ch-1",
				ProjectKey: "CodeBay-GO",
				Name:       "研发群",
				Topics: []channels.Topic{
					{ID: "t-ap", ChannelID: "ch-1", Title: "登录态偶发失效", Kind: channels.TopicBug, Status: channels.TopicOpen},
					{ID: "t-run", ChannelID: "ch-1", Title: "额度卡片改版", Kind: channels.TopicFeature, Status: channels.TopicOpen},
				},
			},
		},
	}

	busy := trayFlyoutSnapshot{
		DefaultChannelID: "ch-1",
		RunningTopics:    1,
		TotalOpenTopics:  2,
		TerminalCount:    1,
		Quota:            trayQuotaPeak{Known: true, Label: "Codex 5h", Percent: 98},
		Approvals: []trayApprovalItem{
			{
				ChannelID:   "ch-1",
				ChannelName: "CodeBay-GO · 研发群",
				TopicID:     "t-ap",
				TopicTitle:  "登录态偶发失效",
				AgentKind:   "codex",
				Summary:     "申请执行 · git status",
			},
		},
		Topics: []trayTopicItem{
			{
				ChannelID:    "ch-1",
				ChannelName:  "CodeBay-GO · 研发群",
				TopicID:      "t-run",
				Title:        "额度卡片改版",
				Kind:         channels.TopicFeature,
				RunningCount: 1,
				Activity:     "Claude 正在回复…",
				MemberKinds:  []string{"claudeCode", "codex"},
				UpdatedAt:    time.Now(),
			},
			{
				ChannelID:   "ch-1",
				ChannelName: "CodeBay-GO · 研发群",
				TopicID:     "t-ap",
				Title:       "登录态偶发失效",
				Kind:        channels.TopicBug,
				HasApproval: true,
				Activity:    "等待审批",
				MemberKinds: []string{"codex"},
				UpdatedAt:   time.Now().Add(-5 * time.Minute),
			},
		},
	}

	tt := ui.NewTester(func() { a.trayFlyoutContent(busy) }, 380, 560)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"登录态偶发失效", "额度卡片改版", "git status", "98%", t("需要你处理", "Needs your attention"), t("终端 · 1", "Terminals · 1")} {
		if !strings.Contains(joined, want) {
			tst.Errorf("busy flyout missing %q; texts:\n%s", want, joined)
		}
	}

	if err := tt.Click(t("去处理 →", "Review →")); err != nil {
		tst.Fatalf("click review: %v", err)
	}
	if a.mode() != workspace.Channels || a.channels.activeTopicID != "t-ap" {
		tst.Fatalf("expected jump to channels/t-ap, got mode=%v topic=%q", a.mode(), a.channels.activeTopicID)
	}

	// Idle empty snapshot
	idle := trayFlyoutSnapshot{DefaultChannelID: "ch-1"}
	ttIdle := ui.NewTester(func() { a.trayFlyoutContent(idle) }, 380, 420)
	ttIdle.Frame()
	idleText := strings.Join(ttIdle.Texts(), "\n")
	for _, want := range []string{t("全部空闲", "All idle"), t("还没有活跃话题", "No active topics yet"), t("发起第一个话题", "Start your first topic")} {
		if !strings.Contains(idleText, want) {
			tst.Errorf("idle flyout missing %q; texts:\n%s", want, idleText)
		}
	}
}

func TestTrayContextMenuTemplate(tst *testing.T) {
	var opened, created, openedWin, openedSettings, quit bool
	tabs := []trayTab{{id: "tab-1", label: "新会话 1"}}
	menu := trayContextMenuTemplate(tabs, trayContextActions{
		openPanel:   func() { opened = true },
		newTopic:    func() { created = true },
		showWindow:  func() { openedWin = true },
		openSetting: func() { openedSettings = true },
		quit:        func() { quit = true },
	})

	if len(menu) < 7 {
		tst.Fatalf("unexpected context menu length: %d", len(menu))
	}
	menu[0].Click(menu[0], nil)
	menu[1].Click(menu[1], nil)
	if !opened || !created {
		tst.Fatalf("panel/newTopic callbacks not fired: %t %t", opened, created)
	}

	var hasStandalone, hasOpen, hasSettings, hasQuit bool
	for _, item := range menu {
		switch {
		case strings.Contains(item.Label, t("独立会话 · 1", "Standalone Sessions · 1")) && len(item.Submenu) == 3:
			hasStandalone = true
		case item.Label == t("打开 CodeBay", "Open CodeBay"):
			hasOpen = true
			item.Click(item, nil)
		case item.Label == t("设置…", "Settings…"):
			hasSettings = true
			item.Click(item, nil)
		case item.Label == t("退出", "Quit"):
			hasQuit = true
			item.Click(item, nil)
		}
	}
	if !hasStandalone || !hasOpen || !hasSettings || !hasQuit {
		tst.Fatalf("missing items: standalone=%t open=%t settings=%t quit=%t", hasStandalone, hasOpen, hasSettings, hasQuit)
	}
	if !openedWin || !openedSettings || !quit {
		tst.Fatalf("callbacks not fired: win=%t settings=%t quit=%t", openedWin, openedSettings, quit)
	}
}

func TestTrayFlyoutOptionsNonActivating(tst *testing.T) {
	a := New()
	a.palette = Light()
	opts := a.trayFlyoutOptions(nil)
	if opts.Popover {
		tst.Fatalf("Popover must be false so macOS does not activate the main window")
	}
	if !opts.Focusable || opts.Gap <= 0 || !opts.Shadow || opts.CornerRadius != panelCardRadius || !opts.FitContent {
		tst.Fatalf("unexpected flyout options: %+v", opts)
	}
}
