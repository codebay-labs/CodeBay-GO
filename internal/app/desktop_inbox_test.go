package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestDesktopInboxExactInputAndOutcome(tst *testing.T) {
	a := New()
	a.settingsValues = map[string]any{"notifications": map[string]any{"doNotDisturb": true}}
	delivered := 0
	a.notifyHook = func(_, _, _, _ string, _ bool) { delivered++ }
	target := noticeTarget{kind: noticeInput, channel: "c", topic: "topic", member: "m", attempt: "first", request: 12, question: true}
	key := channels.SessionKey("c", "topic", "m")
	a.channels = &channelsState{sessions: map[string]*channelMemberSession{key: {channelID: "c", topicID: "topic", memberID: "m", attempt: "first", elicit: &agentPendingElicitation{ID: 12, Request: acp.ElicitationRequest{Message: "Select plan"}}}}}
	a.rememberInputNotice(target, "Select plan", "Member", "A or B", false)
	a.rememberInputNotice(target, "Select plan", "Member", "A or B", false)
	if delivered != 0 || a.bgTaskState().unreadNotices() != 1 || !a.pendingNotice(target) {
		tst.Fatal("DND, dedup or exact pending failed")
	}
	other := target
	other.attempt = "another"
	a.finishInputNotice(other, acpservice.ChannelInputClosedEvent{Outcome: "answered", Selection: "A"})
	if a.bgTaskState().inbox.items[0].outcome != "" {
		tst.Fatal("foreign attempt forged outcome")
	}
	a.finishInputNotice(target, acpservice.ChannelInputClosedEvent{Outcome: "answered", Selection: "B"})
	a.finishInputNotice(target, acpservice.ChannelInputClosedEvent{})
	it := a.bgTaskState().inbox.items[0]
	if it.outcome != "answered" || it.selection != "B" {
		tst.Fatalf("real outcome overwritten: %+v", it)
	}
	a.channels.sessions[key].elicit = nil
	if a.pendingNotice(target) {
		tst.Fatal("closed input remains pending")
	}
	a.channelTurnNotice(channels.ChangeEvent{Kind: channels.ChangeMessage, TopicID: "topic", ChannelID: "c", MessageID: 17, Reason: protocol.ReasonTurnCancelled})
	if len(a.bgTaskState().inbox.items) != 1 {
		tst.Fatal("non-completion emitted notice")
	}
	ev := channels.ChangeEvent{Kind: channels.ChangeMessage, TopicID: "topic", ChannelID: "c", MessageID: 17, Reason: protocol.ReasonTurnComplete}
	a.channelTurnNotice(ev)
	a.channelTurnNotice(ev)
	if len(a.bgTaskState().inbox.items) != 2 {
		tst.Fatal("completion missing or duplicated")
	}
}

func TestDesktopInboxFiltersAndHistoricalReceipt(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.setSettingsValues(map[string]any{})
	a.palette = Dark()
	a.channels = &channelsState{messages: map[string][]channels.Message{"topic": {{ID: 3, TopicID: "topic", ChannelID: "c", SenderID: "m", Status: channels.MessageDone, CreatedAt: time.Now(), Tools: []channels.ToolSummary{{CallID: "channel-input:8", Kind: "channel_question", Name: "Select plan", Status: "answered", Output: "B"}}}}}}
	m := a.bgTaskState()
	m.pushNotice(noticeTarget{kind: noticeDone}, "Completed task", "Done", false)
	m.pushNotice(noticeTarget{kind: noticeFailure}, "Failed task", "Error", true)
	m.inbox.filter = 3
	a.settingsOpen = true
	a.navigateSettingsPage(settingsPageIndex("inbox"))
	tt := ui.NewTester(a.settingsWindowView, 1060, 800)
	tt.Frame()
	if !tt.HasText("Failed task") || tt.HasText("Completed task") {
		tst.Fatalf("Issue filter failed %v", tt.Texts())
	}
	if err := tt.Click(t("标为已读", "Mark read")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if m.unreadNotices() != 1 {
		tst.Fatal("individual mark did not update state")
	}
	if err := tt.Click(t("移除通知", "Dismiss notification")); err != nil {
		tst.Fatal(err)
	}
	if len(m.inbox.items) != 1 {
		tst.Fatal("individual dismissal removed wrong row")
	}
	tt2 := ui.NewTester(func() { a.desktopApprovalHistory() }, 650, 500)
	tt2.Frame()
	if !tt2.HasText(t("提问", "Question")+" · "+t("已提交回答", "Answered")) || !tt2.HasText("Select plan · B") {
		tst.Fatalf("historical receipt lost: %v", tt2.Texts())
	}
}

func TestDesktopInboxCentersVisual(tst *testing.T) {
	a, ch, mem, mem2 := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	a.palette = Dark()
	a.systemDark = true
	top := ch.Topics[0]
	key := channels.SessionKey(ch.ID, top.ID, mem.ID)
	a.channels.sessions[key] = &channelMemberSession{channelID: ch.ID, topicID: top.ID, memberID: mem.ID, attempt: "attempt", request: &agentPendingRequest{ID: 17, Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "Run unit tests"}}}, requestPending: 1}
	key2 := channels.SessionKey(ch.ID, top.ID, mem2.ID)
	a.channels.sessions[key2] = &channelMemberSession{channelID: ch.ID, topicID: top.ID, memberID: mem2.ID, attempt: "attempt2", elicit: &agentPendingElicitation{ID: 18, Request: acp.ElicitationRequest{Message: "Which approach should be used?"}}, elicitPending: 1}
	a.channels.daemonRuntime = channelRuntimeSnapshot{RunningCount: 1, Topics: map[string]channelTopicRuntimeSnapshot{top.ID: {Members: map[string]channels.MemberRuntime{mem.ID: {State: channels.MemberRunning}, mem2.ID: {State: channels.MemberError}}}}}
	m := a.bgTaskState()
	main := ui.NewTester(a.desktopSidebarFooter, 350, 120)
	main.Frame()
	if err := main.Click(t("待审批", "Pending approvals")); err != nil {
		tst.Fatal(err)
	}
	main.Frame()
	if !a.settingsOpen || a.settingsPage != settingsPageIndex("inbox") || m.open {
		tst.Fatal("multiple pending requests must open Settings inbox, not standalone modal")
	}
	// Supply a synthetic receipt after opening the queue; no permission is granted.
	m.inbox.receiptLoaded = true
	m.inbox.receipts = []channels.InputReceipt{{ChannelID: ch.ID, TopicID: top.ID, MemberID: mem.ID, MemberName: mem.Label(), Kind: "channel_permission", Outcome: "allow_once", MessageID: 99, RequestID: 9, EndedMs: time.Now().UnixMilli()}}
	tt := ui.NewTester(a.settingsWindowView, 1060, 900)
	tt.SetDark(true)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(t("审批与追问", "Approvals & questions")) || !tt.HasText(t("权限请求", "Permission request")+" · "+t("已允许一次", "Allowed once")) {
		tst.Fatalf("missing Settings approval/history %v", tt.Texts())
	}
	capture := func(name string) {
		if dir := os.Getenv("CODEBAY_INBOX_CAPTURE"); dir != "" {
			f, e := os.Create(filepath.Join(dir, name+".png"))
			if e != nil {
				tst.Fatal(e)
			}
			defer f.Close()
			if e = png.Encode(f, tt.Image()); e != nil {
				tst.Fatal(e)
			}
		}
	}
	capture("soft9-settings-approvals")
	if err := tt.Click(t("待回答", "Questions")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if tt.HasText(t("工具审批", "Tool approval")+" · "+a.inputSource(noticeTarget{channel: ch.ID, topic: top.ID, member: mem.ID})) || tt.HasText(t("近期处理记录", "Recent outcomes")) || !tt.HasText("Which approach should be used?") {
		tst.Fatalf("question filter ignored %v", tt.Texts())
	}
	if !approvalMatches(ch.Name+" "+mem.Label(), a.inputSource(noticeTarget{channel: ch.ID, topic: top.ID, member: mem.ID})) {
		tst.Fatal("group/member search mismatch")
	}
	// Existing search now also works in the Settings tab.
	m.inbox.approvalQuery = "no-such-request"
	tt.Frame()
	if tt.HasText("Which approach should be used?") || !tt.HasText(t("暂无符合条件的待处理请求", "No matching pending requests")) {
		tst.Fatal("Settings approval query failed")
	}
	m.inbox.approvalQuery = ""
	tt.Frame()
	questionLabel := t("等待回答", "Question") + " · " + a.inputSource(noticeTarget{channel: ch.ID, topic: top.ID, member: mem2.ID})
	if err := tt.Click(questionLabel); err != nil {
		tst.Fatal(err)
	}
	if a.settingsOpen || a.channels.activeTopicID != top.ID || m.open {
		tst.Fatal("queue link must return to original topic")
	}
	if a.channels.sessions[key2].elicit == nil {
		tst.Fatal("navigation answered a question")
	}

	// One genuine pending request still jumps directly without Settings.
	a.channels.sessions[key2].elicit = nil
	a.channels.sessions[key2].elicitPending = 0
	a.openDesktopApproval()
	if a.settingsOpen || a.channels.activeTopicID != top.ID {
		tst.Fatal("single pending badge should jump directly")
	}

	a.openBackgroundSettings(bgTabTasks)
	tt = ui.NewTester(a.settingsWindowView, 1060, 900)
	tt.Frame()
	if !tt.HasText(t("活跃会话", "Active sessions")) || !tt.HasText(t("异常 Agent · Crew 1 / Studio 0", "Agent issues · Crew 1 / Studio 0")) {
		tst.Fatalf("active session links missing from tasks %v", tt.Texts())
	}
	capture("soft9-settings-active-sessions")
	for _, action := range a.desktopManagementActions() {
		if action.label == t("审批中心", "Approval center") || action.label == t("运行概览", "Overview") {
			tst.Fatal("redundant menu action remains")
		}
	}
}
