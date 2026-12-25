package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/skillsapi"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

type stubChannelDriver struct {
	turns    []channels.TurnRequest
	canceled []string
}

func (d *stubChannelDriver) SendTurn(_ context.Context, req channels.TurnRequest) error {
	d.turns = append(d.turns, req)
	return nil
}

func (d *stubChannelDriver) CancelMember(channelID, topicID, memberID string) {
	d.canceled = append(d.canceled, channels.SessionKey(channelID, topicID, memberID))
}
func (d *stubChannelDriver) CloseMember(string, string, string) {}

// TestChannelsModeRenderAndIsolation verifies the 4th Activity Rail mode
// renders its project -> channel -> topic hierarchy, isolates ACP sessions per
// topic while sharing channel members, and routes approvals to the right topic.
func TestChannelsModeRenderAndIsolation(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})

	ch, err := state.channels.store.CreateChannel(channels.Channel{
		ProjectKey:  project.Name,
		Name:        "跨端联调群",
		Description: "远端写代码 + 本地编译验证",
		MaxAutoHops: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	featTopic, err := state.channels.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID,
		Title:     "新增报表导出",
		Kind:      channels.TopicFeature,
	})
	if err != nil {
		t.Fatal(err)
	}
	bugTopic, err := state.channels.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID,
		Title:     "修复登录超时",
		Kind:      channels.TopicBug,
	})
	if err != nil {
		t.Fatal(err)
	}

	remoteM, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "远端Claude",
		DisplayName: "Dev",
		AgentKind:   "claudeCode",
		Remote:      "vm121",
		WorkDir:     "/home/wu/project-a",
		Role:        "核心代码开发",
		Persona:     "改完请 @本机验证",
		Skills:      []string{"Go", "重构"},
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	localM, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "本机验证",
		DisplayName: "Mac",
		AgentKind:   "antigravity",
		Remote:      "",
		WorkDir:     root,
		Role:        "本地编译与查内网数据",
		Skills:      []string{"make test", "redash-dev"},
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = remoteM.ID
	ch.Collaboration.EnableLegacyMentionRelay = true
	if _, err := state.channels.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, featTopic.ID)

	// Send a user message in featTopic -> routed to lead remoteM.
	if _, err := state.channels.hub.SendUserMessage(context.Background(), ch.ID, featTopic.ID, "请实现导出功能并本地编译验证"); err != nil {
		t.Fatal(err)
	}
	if len(drv.turns) != 1 || drv.turns[0].Member.ID != remoteM.ID || drv.turns[0].Topic.ID != featTopic.ID {
		t.Fatalf("expected 1 turn for remoteM in featTopic, got %+v", drv.turns)
	}

	// Simulate the real acpservice startup sequence:
	// StatusStarting -> initial StatusReady (post-handshake, BEFORE prompt runs!)
	// -> EntryUser -> StatusRunning -> tool + streaming agent -> final StatusReady.
	sessKey := channels.SessionKey(ch.ID, featTopic.ID, remoteM.ID)
	emit := func(typ string, payload any) {
		raw, _ := json.Marshal(payload)
		state.applyAgentEvent(protocol.Event{Type: typ, Payload: raw})
	}
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: sessKey, Status: acpservice.StatusStarting,
	})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: sessKey, Status: acpservice.StatusReady, SessionID: "remote-acp-sess-1",
	})
	if rt := state.channels.hub.MemberStatus(ch.ID, featTopic.ID, remoteM.ID); rt.State != channels.MemberRunning {
		t.Fatalf("initial StatusReady prematurely ended turn: state = %v", rt.State)
	}
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: sessKey, Index: 0, Entry: acp.Entry{Kind: acp.EntryUser, Text: drv.turns[0].Prompt},
	})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: sessKey, Status: acpservice.StatusRunning,
	})
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: sessKey, Index: 1, Entry: acp.Entry{
			Kind: acp.EntryTool,
			Tool: &acp.Tool{ID: "t1", Title: "Edit file", Status: "completed", Command: "internal/channels/hub.go"},
		},
	})
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: sessKey, Index: 2, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "代码已修改完成，"},
	})
	emit(protocol.EventAgentAppend, acpservice.AppendEvent{
		ID: sessKey, Index: 2, Text: "请 @Mac 跑一下 make test。",
	})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: sessKey, Status: acpservice.StatusReady, SessionID: "remote-acp-sess-1",
	})

	// Verify the final persisted message captured the full streamed text in featTopic (and NOT bugTopic).
	msgs, err := state.channels.store.ListTopicMessages(featTopic.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	var foundReply string
	for _, m := range msgs {
		if m.SenderID == remoteM.ID {
			foundReply = m.Text
		}
	}
	if !strings.Contains(foundReply, "代码已修改完成") || !strings.Contains(foundReply, "@Mac") {
		t.Fatalf("remoteM reply text missing or truncated: %q", foundReply)
	}
	if bugMsgs, _ := state.channels.store.ListTopicMessages(bugTopic.ID, 20); len(bugMsgs) != 0 {
		t.Fatalf("featTopic messages leaked into bugTopic: %+v", bugMsgs)
	}

	// Must NOT have created any ordinary Agent tab.
	if state.runs.Get(sessKey) != nil {
		t.Fatalf("channel session %q leaked into ordinary Agent tabs", sessKey)
	}
	// Remote finishing with @Mac must automatically trigger localM in featTopic.
	if len(drv.turns) != 2 || drv.turns[1].Member.ID != localM.ID || drv.turns[1].Topic.ID != featTopic.ID {
		t.Fatalf("expected auto-relay to localM in featTopic, turns = %+v", drv.turns)
	}
	// Per-topic SessionID must be persisted for (featTopic, remoteM) and empty for (bugTopic, remoteM).
	if sid, _, err := state.channels.store.GetTopicMemberState(featTopic.ID, remoteM.ID); err != nil || sid != "remote-acp-sess-1" {
		t.Fatalf("featTopic SessionID = %q (err=%v), want remote-acp-sess-1", sid, err)
	}
	if sid, _, _ := state.channels.store.GetTopicMemberState(bugTopic.ID, remoteM.ID); sid != "" {
		t.Fatalf("bugTopic SessionID should be isolated/empty, got %q", sid)
	}

	// Simulate EventAgentMeta advertising live permission modes for localM.
	localKey := channels.SessionKey(ch.ID, featTopic.ID, localM.ID)
	emit(protocol.EventAgentMeta, acpservice.MetaEvent{
		ID: localKey,
		Modes: []acp.ModeOption{
			{ID: "default", Name: "默认"},
			{ID: "acceptEdits", Name: "自动改代码"},
		},
		CurrentMode: "default",
	})
	if cfgID, cur, opts, _ := state.channelMemberModeOptions(ch.ID, featTopic.ID, localM.ID); cfgID != "mode" || cur != "default" || len(opts) != 2 {
		t.Fatalf("channelMemberModeOptions = (%q, %q, %d), want (mode, default, 2)", cfgID, cur, len(opts))
	}

	// Simulate localM requesting 2 queued permission approvals in featTopic.
	emit(protocol.EventAgentRequest, acpservice.RequestEvent{
		ID:        localKey,
		RequestID: 42,
		Pending:   2,
		Request: acp.PermissionRequest{
			ToolCall: acp.ToolCall{Title: "Run command", RawInput: json.RawMessage(`{"command":"make test"}`)},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "允许一次", Kind: "allow_once"},
				{OptionID: "reject_once", Name: "拒绝", Kind: "reject_once"},
			},
		},
	})
	if n := state.channelPendingApprovalCount(); n != 2 {
		t.Fatalf("channelPendingApprovalCount = %d, want 2", n)
	}

	// Select a structured @member chip in featTopic composer and verify full UI.
	state.addChannelDraftMention(featTopic.ID, remoteM.ID)

	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()

	// The roster shows the endpoint and engine, leaving paths and roles for details.
	if !tt.HasText("群聊成员") || !tt.HasText("vm121 · Claude Code") || !tt.HasText("Dev") || !tt.HasText("Mac") ||
		tt.HasText("/home/wu/project-a") || tt.HasText("职责：核心代码开发") {
		t.Fatalf("roster should show compact member rows; texts = %v", tt.Texts())
	}
	if err := tt.Click("查看成员 Dev"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.channels.memModalOpen || !tt.HasText("成员详情") || !tt.HasText("编辑成员") {
		t.Fatalf("expected inline details, got %v", tt.Texts())
	}
	if err := tt.Click("编辑成员"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !state.channels.memModalOpen || state.channels.memModalEditID != remoteM.ID {
		t.Fatalf("edit action should open remote member dialog, open=%v id=%q", state.channels.memModalOpen, state.channels.memModalEditID)
	}
	devTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"编辑成员", "@Dev", "/home/wu/project-a", "vm121"} {
		if !strings.Contains(devTexts, want) {
			t.Fatalf("remote member dialog missing %q; texts = %v", want, tt.Texts())
		}
	}
	if tt.HasText("发消息") || tt.HasText("问一下") {
		t.Fatalf("redundant buttons should be removed; texts = %v", tt.Texts())
	}
	state.channels.memModalOpen = false
	state.notifyChannelsUI()
	tt.Frame()
	if err := tt.Click("返回群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("查看成员 Mac"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.channels.memModalOpen || !tt.HasText("成员详情") || !tt.HasText("编辑成员") {
		t.Fatalf("expected inline details, got %v", tt.Texts())
	}
	if err := tt.Click("编辑成员"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if state.channels.memModalEditID != localM.ID {
		t.Fatalf("Mac dialog id = %q, want %q", state.channels.memModalEditID, localM.ID)
	}
	joined := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"@Mac", "运行权限模式", "启用成员"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("local member dialog missing %q; texts = %v", want, tt.Texts())
		}
	}
	if err := tt.Click("跟随默认设置"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("自动改代码") {
		t.Fatalf("live permission menu = %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	state.channels.memModalOpen = false
	state.notifyChannelsUI()
	tt.Frame()
	if err := tt.Click("返回群聊"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	joined = strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"跨端联调群", "新增报表导出", "修复登录超时", "Dev", "@Dev", "@Mac", "vm121", "允许一次 ⌘↵", "等待权限审批 (2)"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Channels view missing %q; texts = %v", want, tt.Texts())
		}
	}
	if tt.HasText("话题 (2)") {
		t.Fatalf("group/topics mutual tab switcher should be removed; texts = %v", tt.Texts())
	}
	if err := tt.Click("话题"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("修复登录超时") {
		t.Fatalf("Topics sidebar tab missing \"修复登录超时\"; texts = %v", tt.Texts())
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	// Verify Cmd+Enter quick approval answers the pending permission.
	if !state.channelQuickApproveActive("allow_once") {
		t.Fatal("expected channelQuickApproveActive(allow_once) to handle pending request")
	}
	if n := len(state.channelApprovalsForTopic(ch.ID, featTopic.ID)); n != 0 {
		t.Fatalf("expected active approval cleared after quick approve, got %d", n)
	}

	// Verify live AutoApprove toggle persists to store.
	state.channelSetMemberAutoApprove(ch.ID, localM, true)
	if refreshed, err := state.channels.store.GetMember(localM.ID); err != nil || !refreshed.AutoApprove {
		t.Fatalf("expected AutoApprove=true persisted, got %+v (err=%v)", refreshed, err)
	}
}

// TestChannelsMentionMenuKeyboard proves typing '@' keeps TextArea focus so
// Up/Down move selection, Enter picks the highlighted member as a chip,
// Backspace removes it when empty, and Esc dismisses the popover.
func TestChannelsMentionMenuKeyboard(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{
		ProjectKey: project.Name,
		Name:       "键盘测试群",
	})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0]
	if _, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "remote-dev",
		DisplayName: "Dev",
		AgentKind:   "claudeCode",
		Remote:      "vm121",
		WorkDir:     "/home/wu/app",
		Enabled:     true,
	}); err != nil {
		t.Fatal(err)
	}
	m2, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "local-mac",
		DisplayName: "Mac",
		AgentKind:   "claudeCode",
		WorkDir:     root,
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, topic.ID)
	state.switchMode(workspace.Channels)
	state.channels.refocus = true

	loadedCh, _ := state.activeChannel()
	if len(loadedCh.Members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(loadedCh.Members))
	}
	secondMember := loadedCh.Members[1]

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()

	// Type '@' -> popover opens and focus stays in TextArea.
	tt.Type("@")
	tt.Frame()
	if got := *state.channels.draftPtr(topic.ID); got != "@" {
		t.Fatalf("draft = %q, want @", got)
	}
	if state.channels.mentionIdx != 0 {
		t.Fatalf("initial mentionIdx = %d, want 0", state.channels.mentionIdx)
	}

	// Arrow Down selects 2nd member in channel order.
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if state.channels.mentionIdx != 1 {
		t.Fatalf("after KeyDown mentionIdx = %d, want 1", state.channels.mentionIdx)
	}

	// Enter replaces the query with an inline mention.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := *state.channels.draftPtr(topic.ID); got != "@"+secondMember.Label()+" " {
		t.Fatalf("after Enter draft = %q, want inline mention", got)
	}
	if !state.hasChannelDraftMention(topic.ID, secondMember.ID) {
		t.Fatalf("expected 2nd member (%s) to be selected as mention chip, got %v", secondMember.ID, state.channels.draftMentions[topic.ID])
	}

	// Backspace removes the inline mention and its separator.
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if state.hasChannelDraftMention(topic.ID, secondMember.ID) {
		t.Fatalf("expected Backspace to remove mention chip, still have %v", state.channels.draftMentions[topic.ID])
	}
	if got := *state.channels.draftPtr(topic.ID); got != "" {
		t.Fatalf("leftover mention: %q", got)
	}
	tt.Type("请复核")
	tt.Frame()
	tt.Key(0, ui.KeyLeft)
	tt.Key(0, ui.KeyLeft)
	tt.Type("@")
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	first := loadedCh.Members[0]
	if got, want := *state.channels.draftPtr(topic.ID), "请@"+first.Label()+" 复核"; got != want {
		t.Fatalf("mid-text completion = %q, want %q", got, want)
	}
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyRight)
	tt.Type(" @")
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !state.hasChannelDraftMention(topic.ID, first.ID) || !state.hasChannelDraftMention(topic.ID, secondMember.ID) {
		t.Fatalf("missing recipients: %q", *state.channels.draftPtr(topic.ID))
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if len(state.channels.draftMentions[topic.ID]) != 0 {
		t.Fatal("cleared draft retained recipients")
	}
	_ = m2

	// Type '@' again then Escape dismisses the popover.
	tt.Type("@")
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if state.channels.mentionEsc[topic.ID] != "@" {
		t.Fatalf("expected Esc to record dismissal for '@', got %q", state.channels.mentionEsc[topic.ID])
	}
}

func TestChannelsComposerKeepsFocusAcrossNotifyChannelsUI(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{
		ProjectKey: project.Name,
		Name:       "焦点稳定性测试群",
	})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0]
	if _, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "local-mac",
		DisplayName: "Mac",
		AgentKind:   "claudeCode",
		WorkDir:     root,
		Enabled:     true,
	}); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, topic.ID)
	state.switchMode(workspace.Channels)
	state.channels.refocus = true

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()

	// Simulate an asynchronous background refresh landing right after mount.
	state.notifyChannelsUI()
	tt.Frame()

	tt.Type("@")
	tt.Frame()
	if got := *state.channels.draftPtr(topic.ID); got != "@" {
		t.Fatalf("draft after notifyChannelsUI = %q, want @", got)
	}
}

// TestChannelsSmartNewTopicByAgent verifies the zero-modal new topic flow:
// clicking '+' opens a blank draft conversation, sending the first message
// auto-creates a topic with provisional metadata, and the responding ACP
// member (@Mac) refines the topic title & kind via a hidden [[topic:...]] tag.
func TestChannelsSmartNewTopicByAgent(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})

	ch, err := state.channels.store.CreateChannel(channels.Channel{
		ProjectKey: project.Name,
		Name:       "客伴开发",
	})
	if err != nil {
		t.Fatal(err)
	}
	macM, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "local-mac",
		DisplayName: "Mac",
		AgentKind:   "claudeCode",
		WorkDir:     root,
		Role:        "查数与验证",
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Click '+' -> enters draft mode without modal or creating an empty DB topic.
	state.startNewTopicDraft(ch.ID)
	if state.channels.topicModalOpen {
		t.Fatal("new topic should not open modal form")
	}
	_, curTop, ok := state.activeTopic()
	if !ok || !isDraftTopicID(curTop.ID) {
		t.Fatalf("expected draft topic active, got ok=%v top=%+v", ok, curTop)
	}
	if topicsBefore, _ := state.channels.store.ListTopics(ch.ID); len(topicsBefore) != 1 {
		t.Fatalf("draft mode must not create DB topic early, got %d", len(topicsBefore))
	}

	// 2. Mention @Mac and send first message -> topic auto-created & prompt asks @Mac for [[topic:...]].
	state.addChannelDraftMention(curTop.ID, macM.ID)
	*state.channels.draftPtr(curTop.ID) += "帮我排查一下测试库订单为什么超时"
	state.sendChannelDraft(ch.ID, curTop.ID)

	if len(drv.turns) != 1 {
		t.Fatalf("expected 1 turn dispatched to Mac, got %d", len(drv.turns))
	}
	createdTopicID := drv.turns[0].Topic.ID
	if isDraftTopicID(createdTopicID) || createdTopicID == ch.Topics[0].ID {
		t.Fatalf("expected newly created real topic ID, got %q", createdTopicID)
	}
	if !strings.Contains(drv.turns[0].Prompt, "[[topic:") {
		t.Fatalf("first turn prompt missing [[topic:...]] instruction: %s", drv.turns[0].Prompt)
	}

	// 3. @Mac responds with a leading [[topic:bug|修复测试库订单接口超时]] tag.
	sessKey := channels.SessionKey(ch.ID, createdTopicID, macM.ID)
	emit := func(typ string, payload any) {
		raw, _ := json.Marshal(payload)
		state.applyAgentEvent(protocol.Event{Type: typ, Payload: raw})
	}
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: sessKey, Index: 0, Entry: acp.Entry{Kind: acp.EntryUser, Text: drv.turns[0].Prompt},
	})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{ID: sessKey, Status: acpservice.StatusRunning})
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: sessKey, Index: 1, Entry: acp.Entry{
			Kind: acp.EntryAgent,
			Text: "[[topic:bug|修复测试库订单接口超时]]\n我查了一下测试库日志，发现是连接池满导致的超时。",
		},
	})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{ID: sessKey, Status: acpservice.StatusReady})

	// Topic title and kind must be auto-updated by @Mac's reply!
	refined, err := state.channels.store.GetTopic(createdTopicID)
	if err != nil {
		t.Fatal(err)
	}
	if refined.Title != "修复测试库订单接口超时" || refined.Kind != channels.TopicBug {
		t.Fatalf("refined topic = (%q, %q), want (修复测试库订单接口超时, bug)", refined.Title, refined.Kind)
	}
	// Stored reply message must hide the [[topic:...]] tag cleanly.
	msgs, _ := state.channels.store.ListTopicMessages(createdTopicID, 20)
	var replyText string
	for _, m := range msgs {
		if m.SenderID == macM.ID {
			replyText = m.Text
		}
	}
	if strings.Contains(replyText, "[[topic:") || !strings.Contains(replyText, "连接池满") {
		t.Fatalf("reply text did not strip tag cleanly: %q", replyText)
	}
}

// The dock drills into one profile before opening the full editor.
func TestChannelMemberDockOpensProfileDialog(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{
		ProjectKey: project.Name,
		Name:       "头像测试群",
	})
	if err != nil {
		tst.Fatal(err)
	}
	alpha, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "alpha",
		DisplayName: "Alpha",
		AgentKind:   "claudeCode",
		WorkDir:     root,
		Role:        "核心开发",
		Enabled:     true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   ch.ID,
		Handle:      "beta",
		DisplayName: "Beta",
		AgentKind:   "antigravity",
		WorkDir:     "/tmp/beta-workdir",
		Role:        "本地验证",
		Enabled:     true,
	}); err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()

	for _, want := range []string{"群聊成员", "Alpha", "Beta", "添加", "本地 · Claude Code"} {
		if !tt.HasText(want) {
			tst.Fatalf("member list missing %q; texts = %v", want, tt.Texts())
		}
	}
	for _, absent := range []string{"/tmp/beta-workdir", "@beta", "职责：核心开发", "自动审批"} {
		if tt.HasText(absent) {
			tst.Fatalf("member list must not show details %q; texts = %v", absent, tt.Texts())
		}
	}

	if err := tt.Click("查看成员 Alpha"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if state.channels.memModalOpen || !tt.HasText("成员详情") || !tt.HasText("编辑成员") {
		tst.Fatalf("expected inline details, got %v", tt.Texts())
	}
	if err := tt.Click("编辑成员"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !state.channels.memModalOpen || state.channels.memModalEditID != alpha.ID {
		tst.Fatalf("edit action should open alpha dialog, open=%v id=%q", state.channels.memModalOpen, state.channels.memModalEditID)
	}
	if state.channels.memModalRole != "核心开发" || state.channels.memModalWorkDir != root {
		tst.Fatalf("dialog form = role %q workdir %q, want alpha values", state.channels.memModalRole, state.channels.memModalWorkDir)
	}
	for _, want := range []string{"编辑成员", "@alpha", root, "复制到…", "更多操作", "运行权限模式", "取消"} {
		if !tt.HasText(want) {
			tst.Fatalf("alpha dialog missing %q; texts = %v", want, tt.Texts())
		}
	}
	if tt.HasText("发消息") {
		tst.Fatalf("redundant 发消息 button should be removed; texts = %v", tt.Texts())
	}
	if tt.HasText("/tmp/beta-workdir") || tt.HasText("本地验证") {
		tst.Fatalf("alpha dialog leaked beta details; texts = %v", tt.Texts())
	}

	if err := tt.Click(t("更多操作", "More")); err != nil {
		tst.Fatalf("more actions missing: %v", err)
	}
	tt.Frame()
	menu := strings.Join(tt.Menu(), " | ")
	for _, want := range []string{t("重置当前话题会话", "Reset session in this topic"), t("移除成员", "Remove member")} {
		if !strings.Contains(menu, want) {
			tst.Fatalf("member more menu missing %q; menu = %s", want, menu)
		}
	}
	tt.CloseMenu()
	tt.Frame()

	if err := tt.Click(t("取消", "Cancel")); err != nil {
		tst.Fatalf("dialog cancel missing: %v", err)
	}
	tt.Frame()
	if state.channels.memModalOpen {
		tst.Fatal("cancel should close the member dialog")
	}
	if tt.HasText("职责：核心开发") || tt.HasText("运行权限模式") {
		tst.Fatalf("closed dialog left details behind; texts = %v", tt.Texts())
	}
}

// TestChannelSessionsExcludedFromAgentViews proves channel member conversations
// (identified by persisted provider session ID, live ACP status event, or
// channel prompt header) never appear in Agent rail lists, home recents,
// command palette recents/search, or persisted Agent tab restoration.
func TestChannelSessionsExcludedFromAgentViews(t *testing.T) {
	root, project := dockTestRepo(t)
	dbPath := filepath.Join(t.TempDir(), "channels.sqlite")

	// Seed a persisted channel session ID in channels.db before app startup so
	// we also verify exclusion works before the user ever opens Channels mode.
	seedStore, err := channels.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := seedStore.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := seedStore.AddMember(channels.Member{
		ChannelID: ch.ID,
		Handle:    "mac",
		AgentKind: "claudeCode",
		WorkDir:   root,
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := seedStore.UpdateTopicMemberSession(ch.Topics[0].ID, mem.ID, "chan-persisted-id"); err != nil {
		t.Fatal(err)
	}
	_ = seedStore.Close()

	state := dockTestApp(t, project, root)
	state.initChannelsAt(dbPath)
	t.Cleanup(func() { state.closeChannels() })

	now := time.Now()
	liveChanSess := agentsession.AgentSession{
		ID:           "chan-live-id",
		Agent:        agentsession.Antigravity,
		ProjectID:    project.ID,
		Title:        "自动生成的排查标题",
		LastActiveAt: now.Add(-1 * time.Minute),
	}
	persistedChanSess := agentsession.AgentSession{
		ID:           "chan-persisted-id",
		Agent:        agentsession.OpenCode,
		ProjectID:    project.ID,
		Title:        "AI summarized channel task",
		LastActiveAt: now.Add(-2 * time.Minute),
	}
	headerChanSess := agentsession.AgentSession{
		ID:           "chan-header-only",
		Agent:        agentsession.ClaudeCode,
		ProjectID:    project.ID,
		Title:        "[CodeBay 频道协作上下文 / Channel Collaboration Context]",
		LastActiveAt: now.Add(-3 * time.Minute),
	}
	normalSess := agentsession.AgentSession{
		ID:           "normal-agent-sess",
		Agent:        agentsession.ClaudeCode,
		ProjectID:    project.ID,
		Title:        "普通 Agent 独立会话",
		LastActiveAt: now.Add(-4 * time.Minute),
	}

	state.sessions[project.ID] = []agentsession.AgentSession{
		liveChanSess,
		persistedChanSess,
		headerChanSess,
		normalSess,
	}

	// Simulate live channel ACP status reporting the provider session ID.
	payload, _ := json.Marshal(acpservice.StatusEvent{
		ID:        channels.SessionKey(ch.ID, ch.Topics[0].ID, mem.ID),
		Status:    acpservice.StatusRunning,
		SessionID: liveChanSess.ID,
	})
	if !state.applyChannelAgentEvent(protocol.Event{Type: protocol.EventAgentStatus, Payload: payload}) {
		t.Fatal("applyChannelAgentEvent did not handle channel status event")
	}

	// 1. sessionsOf (used by Agent rail & Home recents) keeps only the standalone session.
	got := state.sessionsOf(project.ID)
	if len(got) != 1 || got[0].ID != normalSess.ID {
		t.Fatalf("sessionsOf = %+v, want only %q", got, normalSess.ID)
	}

	// 2. Command palette recents and query search both exclude channel sessions.
	recent := state.paletteRecentPlan()
	for _, hit := range recent.hits {
		if hit.kind == hitSession && hit.session.ID != normalSess.ID {
			t.Fatalf("palette recent leaked channel session: %+v", hit.session)
		}
	}
	st := state.uiSt()
	st.mu.Lock()
	st.sessions = []agentsession.AgentSession{liveChanSess, persistedChanSess, headerChanSess, normalSess}
	st.mu.Unlock()
	state.paletteQuery = "会话"
	searchPlan := state.paletteModel()
	for _, hit := range searchPlan.hits {
		if hit.kind == hitSession && hit.session.ID != normalSess.ID {
			t.Fatalf("palette search leaked channel session: %+v", hit.session)
		}
	}

	// 3. restorePersistedAgentTabs skips any stale channel sessions saved in agent-tabs.json.
	tabsPath := filepath.Join(t.TempDir(), "agent-tabs.json")
	origTabsFile := agentTabsFile
	agentTabsFile = func() string { return tabsPath }
	t.Cleanup(func() { agentTabsFile = origTabsFile })

	saved, _ := json.Marshal([]agentTabRecord{
		{
			ProjectID:     project.ID,
			AgentKind:     "claudeCode",
			WorkspacePath: root,
			Resume:        persistedChanSess.ID,
			Title:         persistedChanSess.Title,
			Entries:       []acp.Entry{{Kind: acp.EntryUser, Text: "hi"}},
		},
		{
			ProjectID:     project.ID,
			AgentKind:     "claudeCode",
			WorkspacePath: root,
			Resume:        headerChanSess.ID,
			Title:         headerChanSess.Title,
			Entries:       []acp.Entry{{Kind: acp.EntryUser, Text: "hi"}},
		},
		{
			ProjectID:     project.ID,
			AgentKind:     "claudeCode",
			WorkspacePath: root,
			Resume:        normalSess.ID,
			Title:         normalSess.Title,
			Entries:       []acp.Entry{{Kind: acp.EntryUser, Text: "hello"}},
		},
	})
	if err := os.WriteFile(tabsPath, saved, 0o644); err != nil {
		t.Fatal(err)
	}
	state.restorePersistedAgentTabs()
	var restoredIDs []string
	for _, tab := range state.runs.List() {
		if tab.IsAgent() {
			restoredIDs = append(restoredIDs, tab.agentSession)
		}
	}
	if len(restoredIDs) != 1 || restoredIDs[0] != normalSess.ID {
		t.Fatalf("restored agent tabs = %v, want only [%s]", restoredIDs, normalSess.ID)
	}
}

// TestMemberPicksItsOwnModel pins that a member runs on the model its own
// configuration names, not the agent's default: the picker offers the agent's
// models and the choice is stored on the member.
func TestMemberPicksItsOwnModel(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	cache, err := remotecache.Open(filepath.Join(tst.TempDir(), "cache.sqlite"))
	if err != nil {
		tst.Fatal(err)
	}
	defer cache.Close()
	state.remoteCache = cache
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "联调群"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "deepSeek", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)

	// The models this agent advertised for this host and directory.
	const picked = `"[\"xiaoduo\",\"qwen4-max\"]"`
	state.saveCatalog(&Tab{AgentKind: "deepSeek", WorkspacePath: root}, acpservice.MetaEvent{
		Config: []acp.ConfigOption{{
			ID: "model", Category: "model", CurrentValue: `"[\"magpie\",\"xiaoduo/qwen4-max\"]"`,
			Options: []acp.ConfigValue{
				{Value: `"[\"magpie\",\"xiaoduo/qwen4-max\"]"`, Name: "Magpie 路由", Group: "magpie", GroupName: "Magpie"},
				{Value: picked, Name: "qwen4-max", Group: "xiaoduo", GroupName: "晓多"},
			},
		}},
	})

	state.openEditMemberModal(m)
	tt := ui.NewTester(state.channelsModals, 620, 940)
	tt.Frame()
	fallback := t("默认（跟随 Agent）", "Default (agent's choice)")
	if err := tt.Click(fallback); err != nil {
		tst.Fatalf("model picker missing: %v; texts = %v", err, tt.Texts())
	}
	if err := tt.Click("晓多"); err != nil {
		tst.Fatalf("member model group missing: %v", err)
	}
	tt.Frame()
	if err := tt.Click("qwen4-max"); err != nil {
		tst.Fatalf("cannot choose the member's model: %v", err)
	}
	tt.Frame()
	if state.channels.memModalModel != picked {
		tst.Fatalf("pick = %q, want %q", state.channels.memModalModel, picked)
	}
	if !state.commitMemberModal() {
		tst.Fatalf("commit refused: %s", state.channels.memModalErr)
	}
	fresh, err := state.channels.store.GetMember(m.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if fresh.Model != picked {
		tst.Fatalf("stored model = %q, want %q", fresh.Model, picked)
	}
}

// TestMemberModalWideLayout checks that the three panes share a single draft.
func TestMemberModalWideLayout(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "宽屏群"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)

	state.openEditMemberModal(m)
	tt := ui.NewTester(state.channelsModals, 1400, 860)
	tt.Frame()
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		t("环境与 Agent", "Environment & Agent"),
		t("成员属性", "Member profile"),
		t("工作环境与项目目录", "Environment & project directory"),
		t("Agent 执行引擎", "Agent engine"),
		t("默认模型配置", "Default model"),
	} {
		if !strings.Contains(texts, want) {
			tst.Fatalf("missing %q in member modal; texts = %s", want, texts)
		}
	}
	if err := tt.Click(t("成员属性", "Member profile")); err != nil {
		tst.Fatalf("member profile tab missing: %v", err)
	}
	tt.Frame()
	if state.channels.memModalTab != 1 {
		tst.Fatalf("tab = %d, want member profile tab", state.channels.memModalTab)
	}
	texts = strings.Join(tt.Texts(), " | ")
	if !tt.HasText(t("群内身份与工种", "Identity & trade")) || tt.HasText(t("成员职责", "Member responsibilities")) {
		tst.Fatalf("unexpected profile tab contents: %s", texts)
	}
	if strings.Contains(texts, t("工作环境与项目目录", "Environment & project directory")) {
		tst.Fatalf("environment card still visible on member profile tab; texts = %s", texts)
	}
	if !strings.Contains(texts, t("受「运行权限模式」约束", "governed by Permission mode")) {
		tst.Fatalf("exec member type hint missing; texts = %s", texts)
	}
	if err := tt.Click(t("判断型（只读与给意见）", "Judges only")); err != nil {
		tst.Fatalf("judge kind card missing: %v", err)
	}
	tt.Frame()
	texts = strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, t("判断型默认采用只读分析策略", "Judges: read-only analysis")) ||
		!strings.Contains(texts, t("「运行权限模式」建议保持跟随默认", "keep Permission mode at default")) {
		tst.Fatalf("judge member type hint missing; texts = %s", texts)
	}
	if err := tt.Click(t("设计型（文档与方案设计）", "Designs & docs")); err != nil {
		tst.Fatalf("design kind card missing: %v", err)
	}
	tt.Frame()
	if state.channels.memModalKind != channels.MemberDesign {
		tst.Fatalf("kind = %q, want design", state.channels.memModalKind)
	}
	texts = strings.Join(tt.Texts(), " | ")
	if !strings.Contains(texts, t("设计型负责文档、架构/前端/API 设计等方案产出", "Designs: writes docs and architecture")) {
		tst.Fatalf("design member type hint missing; texts = %s", texts)
	}
	if err := tt.Click(t("职责与技能", "Role & skills")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("成员职责", "Member responsibilities")) || !tt.HasText(t("技能来源", "Skill source")) {
		tst.Fatalf("missing duties: %v", tt.Texts())
	}
	if err := tt.Click(t("环境与 Agent", "Environment & Agent")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("默认模型配置", "Default model")) || state.channels.memModalKind != channels.MemberDesign {
		tst.Fatal("lost the draft while returning to the environment")
	}

}

func TestMemberAgentSelectionFollowsEnvironment(t *testing.T) {
	st := &channelsState{
		memModalAgent: string(launch.Claude),
		memModalModel: "sonnet",
		memModalAgentInstalls: map[string]string{
			string(launch.Codex):    "/usr/bin/codex",
			string(launch.OpenCode): "/usr/bin/opencode",
		},
	}
	a := &App{channels: st}
	a.syncMemberAgentSelection(st)
	if st.memModalAgent != string(launch.Codex) {
		t.Fatalf("agent = %q, want first available %q", st.memModalAgent, launch.Codex)
	}
	if st.memModalModel != "" {
		t.Fatalf("model = %q, want cleared after switching agent", st.memModalModel)
	}

	st.memModalAgent = string(launch.OpenCode)
	st.memModalModel = "gpt-5"
	a.syncMemberAgentSelection(st)
	if st.memModalAgent != string(launch.OpenCode) || st.memModalModel != "gpt-5" {
		t.Fatalf("available selection changed to %q/%q", st.memModalAgent, st.memModalModel)
	}

	// A local-only engine is available locally but disabled on a remote host,
	// where the selection falls back with a notice.
	st.memModalRemote = "vm121"
	st.memModalAgent = string(launch.Antigravity)
	st.memModalModel = "gemini"
	st.memModalAgentNotice = ""
	st.memModalAgentInstalls = map[string]string{
		string(launch.Antigravity): "/usr/bin/agy",
		string(launch.OpenCode):    "/usr/bin/opencode",
	}
	if got := a.memberModalAvailableKinds(st); len(got) != 1 || got[0] != launch.OpenCode {
		t.Fatalf("remote available kinds = %v, want [opencode]", got)
	}
	a.syncMemberAgentSelection(st)
	if st.memModalAgent != string(launch.OpenCode) || st.memModalModel != "" {
		t.Fatalf("remote fallback = %q/%q, want opencode with cleared model", st.memModalAgent, st.memModalModel)
	}
	if !strings.Contains(st.memModalAgentNotice, "Antigravity") || !strings.Contains(st.memModalAgentNotice, "OpenCode") {
		t.Fatalf("fallback notice = %q, want both engine names", st.memModalAgentNotice)
	}
}

func TestRemoteMemberLocalOnlyEngineDisabled(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	cache, err := remotecache.Open(filepath.Join(tst.TempDir(), "cache.sqlite"))
	if err != nil {
		tst.Fatal(err)
	}
	tst.Cleanup(func() { cache.Close() })
	state.remoteCache = cache
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "远端群"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "far", DisplayName: "Far",
		AgentKind: string(launch.Antigravity), Remote: "vm121", WorkDir: "/tmp/far", Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)
	state.cacheRemoteMemberAgents("ssh:vm121", map[string]string{
		string(launch.Antigravity): "/opt/agy",
		string(launch.OpenCode):    "/usr/bin/opencode",
	})
	state.openEditMemberModal(m)
	tst.Cleanup(func() { state.resetMemberAgentDiscovery(state.channels) })

	tt := ui.NewTester(state.channelsModals, 1400, 860)
	tt.Frame()
	texts := strings.Join(tt.Texts(), " | ")
	if state.channels.memModalAgent != string(launch.OpenCode) {
		tst.Fatalf("agent = %q, want fallback %q", state.channels.memModalAgent, launch.OpenCode)
	}
	if state.channels.memModalAgentNotice == "" {
		tst.Fatal("fallback notice not set")
	}
	for _, want := range []string{
		t("仅本地可用", "Local only"),
		"1 / 6",
		state.channels.memModalAgentNotice,
	} {
		if !strings.Contains(texts, want) {
			tst.Fatalf("missing %q in remote member modal; texts = %s", want, texts)
		}
	}
	if err := tt.Click("Antigravity"); err == nil {
		tt.Frame()
		if state.channels.memModalAgent != string(launch.OpenCode) {
			tst.Fatalf("disabled local-only engine became selected: %q", state.channels.memModalAgent)
		}
	}
}

func TestMemberSkillDirectPicker(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() {
		state.closeChannels()
		if state.channels != nil {
			state.resetMemberSkillDiscovery(state.channels)
		}
	})

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "技能群"})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)
	state.openAddMemberModal(ch.ID)
	st := state.channels
	st.memModalSkills = "develop, design"
	st.memModalSkillOptions = []skillsapi.Skill{
		{Name: "backend", Description: "API work"},
		{Name: "ops", Description: "Deploy work"},
		{Name: "develop", Description: "Feature work"},
	}
	st.memModalSkillsHost = memberSkillEnvKey(st.memModalRemote, st.memModalAgent, st.memModalWorkDir)

	mt := ui.NewTester(state.channelsModals, 620, 940)
	mt.Frame()
	if err := mt.Click(t("职责与技能", "Role & skills")); err != nil {
		tst.Fatal(err)
	}
	mt.Frame()
	if err := mt.Click(t("添加技能标签", "Add skill tag")); err == nil {
		tst.Fatal("manual skill text input should no longer be rendered")
	}
	if st.memSkillMode != channels.SkillAuto || mt.HasText("backend") {
		tst.Fatal("expected collapsed auto-discovery")
	}
	if err := mt.Click(t("展开技能", "Show skills")); err != nil {
		tst.Fatal(err)
	}
	mt.Frame()
	if !mt.HasText("backend") {
		tst.Fatal(mt.Texts())
	}
	if err := mt.Click(t("指定技能", "Selected skills")); err != nil {
		tst.Fatal(err)
	}
	mt.Frame()
	if err := mt.Click(t("技能：", "Skill: ") + "backend"); err != nil {
		tst.Fatalf("skill option missing: %v; texts = %v", err, mt.Texts())
	}
	mt.Frame()
	skills := splitSkillsInput(st.memModalSkills)
	if !slices.Contains(skills, "backend") {
		tst.Fatalf("clicking option did not add skill: %v", skills)
	}
	if err := mt.Click(t("技能：", "Skill: ") + "backend"); err != nil {
		tst.Fatal(err)
	}
	mt.Frame()
	skills = splitSkillsInput(st.memModalSkills)
	if slices.Contains(skills, "backend") {
		tst.Fatalf("clicking selected option did not remove skill: %v", skills)
	}
	if err := mt.Click(t("技能：", "Skill: ") + "ops"); err != nil {
		tst.Fatal(err)
	}
	mt.Frame()
	if err := mt.Click(t("移除 ", "Remove ") + "ops"); err != nil {
		tst.Fatalf("selected capsule delete button missing: %v; texts = %v", err, mt.Texts())
	}
	mt.Frame()
	skills = splitSkillsInput(st.memModalSkills)
	if slices.Contains(skills, "ops") {
		tst.Fatalf("capsule delete button did not remove skill: %v", skills)
	}
	if !slices.Contains(skills, "develop") || !slices.Contains(skills, "design") {
		tst.Fatalf("existing selections were lost: %v", skills)
	}
}

func TestRemoteMemberAgentsShowCachedListWhileRefreshing(t *testing.T) {
	cache, err := remotecache.Open(filepath.Join(t.TempDir(), "remote-cache.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	a := &App{remoteCache: cache}
	st := &channelsState{memModalOpen: true, memModalRemote: "vm121"}
	a.channels = st
	a.cacheRemoteMemberAgents("ssh:vm121", map[string]string{
		string(launch.Codex): "/usr/bin/codex",
	})

	a.ensureMemberAgentList(st)
	t.Cleanup(func() { a.resetMemberAgentDiscovery(st) })
	if !st.memModalAgentsLoading {
		t.Fatal("cached remote host should still refresh in the background")
	}
	if got := st.memModalAgentInstalls[string(launch.Codex)]; got != "/usr/bin/codex" {
		t.Fatalf("cached install = %q, want /usr/bin/codex", got)
	}
	if got := a.memberModalAvailableKinds(st); len(got) != 1 || got[0] != launch.Codex {
		t.Fatalf("available kinds = %v, want [codex]", got)
	}
}

func TestMemberReuseAndCrossChannelCopy(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() {
		if state.channels != nil {
			state.resetMemberAgentDiscovery(state.channels)
			state.resetMemberSkillDiscovery(state.channels)
		}
		state.closeChannels()
	})

	srcCh, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "文档频道"})
	if err != nil {
		tst.Fatal(err)
	}
	dstCh, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "研发频道"})
	if err != nil {
		tst.Fatal(err)
	}
	src, err := state.channels.store.AddMember(channels.Member{
		ChannelID:   srcCh.ID,
		Handle:      "docs",
		DisplayName: "文档编写",
		AgentKind:   string(launch.Claude),
		Model:       "strong-model",
		RoleKind:    channels.RoleDesign,
		Kind:        channels.MemberDesign,
		WorkDir:     root,
		Role:        "负责架构与 API 文档",
		Persona:     "先给结论再给细节",
		Skills:      []string{"develop", "shandian"},
		AutoApprove: true,
		Enabled:     true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.refreshChannelsCache(dstCh.ID, dstCh.Topics[0].ID)
	state.openAddMemberModal(dstCh.ID)
	st := state.channels
	state.applyMemberReuseToModal(st, src, srcCh.Name)

	if st.memModalHandle != "docs" || st.memModalDisplay != "文档编写" || st.memModalModel != "strong-model" ||
		st.memModalKind != channels.MemberDesign || st.memModalRoleKind != channels.RoleDesign ||
		st.memModalRole != src.Role || st.memModalPersona != src.Persona ||
		!slices.Equal(splitSkillsInput(st.memModalSkills), src.Skills) {
		tst.Fatalf("reused modal did not copy config: handle=%q model=%q kind=%q skills=%v",
			st.memModalHandle, st.memModalModel, st.memModalKind, splitSkillsInput(st.memModalSkills))
	}
	if st.memModalTab != 1 || !strings.Contains(st.memModalReuseNotice, "#文档频道") || !strings.Contains(st.memModalReuseNotice, "@docs") {
		tst.Fatalf("reuse feedback = tab %d notice %q", st.memModalTab, st.memModalReuseNotice)
	}

	mt := ui.NewTester(state.channelsModals, 1400, 860)
	mt.Frame()
	if texts := strings.Join(mt.Texts(), " | "); !strings.Contains(texts, "复用已有成员") || !strings.Contains(texts, st.memModalReuseNotice) {
		tst.Fatalf("reuse controls missing from modal: %s", texts)
	}

	clone, err := state.copyMemberToChannel(src, dstCh.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if clone.ID == src.ID || clone.ChannelID != dstCh.ID || clone.Handle != "docs" ||
		clone.DisplayName != src.DisplayName || clone.Model != src.Model || clone.Role != src.Role ||
		clone.Persona != src.Persona || !slices.Equal(clone.Skills, src.Skills) || clone.SessionID != "" {
		tst.Fatalf("copied member = %+v, want cloned config with new identity/empty session", clone)
	}

	state.applyMemberReuseToModal(st, src, srcCh.Name)
	if st.memModalHandle != "docs-2" {
		tst.Fatalf("handle after conflict = %q, want docs-2", st.memModalHandle)
	}
	second, err := state.copyMemberToChannel(src, dstCh.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if second.Handle != "docs-2" || second.ID == clone.ID {
		tst.Fatalf("second copy = %+v", second)
	}
	if srcChAfter, err := state.channels.store.GetChannel(srcCh.ID); err != nil || len(srcChAfter.Members) != 1 {
		tst.Fatalf("source channel changed: members=%d err=%v", len(srcChAfter.Members), err)
	}
	if dstAfter, err := state.channels.store.GetChannel(dstCh.ID); err != nil || len(dstAfter.Members) != 2 {
		tst.Fatalf("target channel members=%d err=%v, want 2", len(dstAfter.Members), err)
	}
}

// TestChannelChatReturnsToItsNewestMessage pins the chat's place across a mode
// switch: leaving Channels and coming back must show the newest message, not
// drop the reader at the top of the topic.
func TestChannelChatReturnsToItsNewestMessage(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "长话题群"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "滚动位置", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 24; i++ {
		_, err := state.channels.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
			Text:   strings.Repeat("这一行把话题撑高，用来验证滚动位置。\n", 4),
			Status: channels.MessageDone, CreatedAt: time.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	list := state.channels.listPtr(top.ID)
	first, last := list.Visible()
	if !list.AtEnd() || last != 23 {
		t.Fatalf("chat opened at visible=[%d..%d] atEnd=%v, want tail (23)", first, last, list.AtEnd())
	}
	if first <= 0 {
		t.Fatalf("chat is not virtualized/scrollable: first=%d last=%d", first, last)
	}

	state.switchMode(workspace.Agent)
	tt.Frame()
	state.switchMode(workspace.Channels)
	tt.Frame()
	tt.Frame()
	first, last = list.Visible()
	if !list.AtEnd() || last != 23 {
		t.Fatalf("returning to Channels left the chat at visible=[%d..%d] atEnd=%v, want tail (23)", first, last, list.AtEnd())
	}
	// A mounted timeline must receive new messages without switching modes again.
	if _, err := state.channels.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: "刚刚新增的消息", Status: channels.MessageDone, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	state.refreshChannelsCache(ch.ID, top.ID)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if _, last := list.Visible(); last != 24 || !list.AtEnd() || !tt.HasText("刚刚新增的消息") {
		t.Fatalf("new tail missing: last=%d atEnd=%v texts=%v", last, list.AtEnd(), tt.Texts())
	}

}

// The built-in trades are a starting set: a trade the owner types is kept and
// offered again. A topic row says when it was last active, and any topic — even
// the channel's last one — can be deleted from the row menu.
func TestCustomTradeTopicRecencyAndDelete(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "客伴开发"})
	if err != nil {
		tst.Fatal(err)
	}
	other, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "排查订单超时", Kind: channels.TopicBug})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)

	state.openAddMemberModal(ch.ID)
	mt := ui.NewTester(state.channelsModals, 620, 940)
	mt.Frame()
	if err := mt.Click(t("成员属性", "Member profile")); err != nil {
		tst.Fatalf("member profile tab missing: %v; texts = %v", err, mt.Texts())
	}
	mt.Frame()
	if err := mt.Click(t("自定义工种", "Custom trade")); err != nil {
		tst.Fatalf("no custom trade input: %v; texts = %v", err, mt.Texts())
	}
	mt.Type("编译验证")
	mt.Frame()
	if err := mt.Click(t("添加", "Add")); err != nil {
		tst.Fatal(err)
	}
	mt.Frame()
	if got := state.channels.memModalRoleKind; got != channels.RoleKind("编译验证") {
		tst.Fatalf("typed trade = %q, want 编译验证", got)
	}
	state.channels.memModalHandle = "build"
	state.channels.memModalWorkDir = root
	if !state.commitMemberModal() {
		tst.Fatalf("member not saved: %s", state.channels.memModalErr)
	}
	state.channels.memModalOpen = false
	saved, err := state.channels.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if len(saved.Members) != 1 || saved.Members[0].RoleLabel() != "编译验证" {
		tst.Fatalf("the custom trade did not persist: %+v", saved.Members)
	}
	offered := false
	for _, r := range state.roleKindChoices() {
		if r == channels.RoleKind("编译验证") {
			offered = true
		}
	}
	if !offered {
		tst.Fatal("a saved custom trade is not offered to the next member")
	}

	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: ch.Topics[0].ID, SenderType: channels.SenderUser,
		Text: "主群消息", Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		tst.Fatal(err)
	}
	state.refreshChannelsCache(ch.ID, ch.Topics[0].ID)

	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	if err := tt.Click(t("话题", "Topics")); err != nil {
		tst.Fatalf("open topics sidebar tab: %v", err)
	}
	tt.Frame()
	recency := false
	for _, s := range tt.Texts() {
		if s == t("刚刚", "just now") || s == "0m" || s == feishuTimeLabel(other.UpdatedAt) {
			recency = true
		}
	}
	if !recency {
		tst.Fatalf("topic rows show no last-active time; texts = %v", tt.Texts())
	}

	if err := tt.RightClick("排查订单超时"); err != nil {
		tst.Fatalf("topic row has no menu: %v", err)
	}
	if err := tt.ChooseMenuItem(t("删除话题", "Delete topic")); err != nil {
		tst.Fatalf("menu %q: %v", tt.Menu(), err)
	}
	tt.Frame()
	if state.channels.confirmDeleteTopicID != other.ID {
		tst.Fatalf("delete asked for %q, want %q", state.channels.confirmDeleteTopicID, other.ID)
	}
	// What the confirm button runs, outside the frame: inside one the headless
	// harness holds the state lock the hub's refresh posts back to.
	state.channels.confirmDeleteTopicID = ""
	state.deleteTopic(other.ID)
	if _, err := state.channels.store.GetTopic(other.ID); err == nil {
		tst.Fatal("the topic the row menu deleted is still stored")
	}

	tt.Frame()
	if err := tt.RightClick(ch.Topics[0].Title); err != nil {
		tst.Fatal(err)
	}
	if err := tt.ChooseMenuItem(t("删除话题", "Delete topic")); err != nil {
		tst.Fatal(err, tt.Menu())
	}
	tt.Frame()
	last := state.channels.confirmDeleteTopicID
	if last != ch.Topics[0].ID {
		tst.Fatalf("unexpected delete target %q", last)
	}
	state.channels.confirmDeleteTopicID = ""
	state.deleteTopic(last)
	if _, err := state.channels.store.GetTopic(last); err == nil {
		tst.Fatal("the channel's last topic was not deleted")
	}
	if _, _, ok := state.activeTopic(); !ok {
		tst.Fatal("deleting the last topic left the channel without a usable topic")
	}
}

// TestToolbarLeadSwitcher pins the default lead as a top-bar dropdown: picking
// a member (or none) from it persists on the channel, replacing the old banner.
func TestToolbarLeadSwitcher(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "联调群"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "deepSeek", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, ch.Topics[0].ID)
	state.switchMode(workspace.Channels)

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	if err := tt.Click(t("切换主理人", "Change lead")); err != nil {
		tst.Fatalf("lead switcher missing: %v; texts = %v", err, tt.Texts())
	}
	if err := tt.Click("@Mac"); err != nil {
		tst.Fatalf("cannot pick the lead: %v", err)
	}
	saved, err := state.channels.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if saved.LeadMemberID != m.ID {
		tst.Fatalf("lead = %q, want %q", saved.LeadMemberID, m.ID)
	}

	tt.Frame()
	if err := tt.Click(t("切换主理人", "Change lead")); err != nil {
		tst.Fatalf("switcher does not show the pick: %v", err)
	}
	if err := tt.Click(t("无（仅 @ 触发）", "None (@ only)")); err != nil {
		tst.Fatalf("cannot clear the lead: %v", err)
	}
	saved, err = state.channels.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if saved.LeadMemberID != "" {
		tst.Fatalf("lead = %q, want none", saved.LeadMemberID)
	}
}

// TestChannelUserBubbleWrapsLongUnbrokenText pins the outgoing bubble to the
// column width: a pasted URL has no spaces, and its min-content width must not
// push the bubble past the chat area, at wide and narrow windows alike.
func TestChannelUserBubbleWrapsLongUnbrokenText(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "长链接群"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "链接溢出", Kind: channels.TopicBug})
	if err != nil {
		t.Fatal(err)
	}
	text := "https://example.com/assistant/customer-groups/buyers?_start_time=1794672000&consult_end_time=1797263999&sub_nick_list=sundayinsumme5%3Adengrui&deal_status=0&page_num=1&page_size=20 看看日志到底是哪儿有问题"
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: text, Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("user message not rendered; texts = %v", tt.Texts())
	}
	// The bubble caps at 580 including its 14 padding + 1 border per side.
	if r.W > 550 || r.H < 30 {
		t.Fatalf("long URL text box = %v, want wrapped within 550 DIPs", r)
	}
	tt.Resize(760, 860)
	tt.Frame()
	tt.Frame()
	r, ok = tt.Find(text)
	if !ok || r.X < 0 || r.X+r.W > 760 {
		t.Fatalf("narrow window text box = %v (ok=%v), want inside the window", r, ok)
	}
}

// TestChannelStopMemberButton proves the streaming card's stop button cancels
// only that member: the driver sees exactly its session key and the topic's
// auto-relay stays unpaused.
func TestChannelStopMemberButton(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})
	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "单停群"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev-lead", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "单停", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "跑起来", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	if err := tt.Click("停止 开发主力"); err != nil {
		t.Fatalf("stop button not clickable: %v", err)
	}
	tt.Frame()
	key := channels.SessionKey(ch.ID, top.ID, m.ID)
	if len(drv.canceled) != 1 || drv.canceled[0] != key {
		t.Fatalf("canceled = %v, want [%s]", drv.canceled, key)
	}
	if state.channels.hub.IsTopicPaused(top.ID) {
		t.Fatal("stopping one member must not pause the topic")
	}
	if !tt.HasText("已中断") {
		t.Fatalf("cancelled card should read 已中断; texts = %v", tt.Texts())
	}
	if !tt.HasText("重新发送") {
		t.Fatalf("cancelled card should offer 重新发送; texts = %v", tt.Texts())
	}
	if err := tt.Click("重新发送"); err != nil {
		t.Fatalf("resend button not clickable: %v", err)
	}
	tt.Frame()
	if len(drv.turns) != 2 || drv.turns[1].Member.ID != m.ID || !strings.Contains(drv.turns[1].Prompt, "跑起来") {
		t.Fatalf("resend turns = %+v, want second turn for %s with original prompt", drv.turns, m.ID)
	}
}

// TestChannelErrorCardResendAndDelete proves an errored member card offers
// resend and delete: resend reuses the same card (no duplicate) and delete
// removes only the error card.
func TestChannelErrorCardResendAndDelete(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})
	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "错误重发群"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := state.channels.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev-lead", DisplayName: "开发主力", AgentKind: "claudeCode", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "错误重发", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "跑起来", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	msgs, err := state.channels.store.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var msgID int64
	for _, msg := range msgs {
		if msg.SenderType == channels.SenderMember {
			msgID = msg.ID
		}
	}
	if msgID == 0 {
		t.Fatalf("member placeholder missing: %+v", msgs)
	}
	errText := "连接远端主机 vm121 失败：等待输入 SSH 密码"
	state.channels.hub.OnTurnError(ch.ID, top.ID, m.ID, errText)
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	if !tt.HasText(errText) || !tt.HasText("重新发送") || !tt.HasText("删除") {
		t.Fatalf("error card should show error, 重新发送 and 删除; texts = %v", tt.Texts())
	}
	if err := tt.Click("重新发送"); err != nil {
		t.Fatalf("resend button not clickable: %v", err)
	}
	tt.Frame()
	if len(drv.turns) != 2 || drv.turns[1].Member.ID != m.ID || !strings.Contains(drv.turns[1].Prompt, "跑起来") {
		t.Fatalf("resend turns = %+v, want second turn for %s with original prompt", drv.turns, m.ID)
	}
	if drv.turns[1].MessageID != msgID {
		t.Fatalf("resend message ID = %d, want reused %d", drv.turns[1].MessageID, msgID)
	}
	msgs, err = state.channels.store.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("resend added a card: messages = %d, want 2", len(msgs))
	}
	if tt.HasText("重新发送") {
		t.Fatalf("streaming card should hide resend; texts = %v", tt.Texts())
	}

	state.channels.hub.OnTurnError(ch.ID, top.ID, m.ID, acpservice.ChannelIdleError)
	tt.Frame()
	if !tt.HasText("模型响应超时，连续 5 分钟没有新输出或工具进展，本轮已停止。") {
		t.Fatalf("timeout not shown: %v", tt.Texts())
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(drv.turns) != 3 || drv.turns[2].MessageID != msgID || drv.turns[2].Attempt == drv.turns[1].Attempt || tt.HasText("重试") {
		t.Fatalf("retry did not start a fresh attempt: %+v", drv.turns)
	}
	state.channels.hub.OnTurnError(ch.ID, top.ID, m.ID, errText)
	tt.Frame()
	if err := tt.Click("删除"); err != nil {
		t.Fatalf("delete button not clickable: %v", err)
	}
	tt.Frame()
	msgs, err = state.channels.store.ListTopicMessages(top.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].SenderType != channels.SenderUser {
		t.Fatalf("messages after delete = %+v, want only user message", msgs)
	}
	if tt.HasText(errText) {
		t.Fatalf("deleted error card still rendered; texts = %v", tt.Texts())
	}
}

// TestChannelCompactPresentation pins the readability pass: [[topic:...]]
// metadata is stripped silently, code blocks show their path and collapse past the
// limit, the top bar drops the channel prefix, quick @ chips show member state,
// and topic times use the short form.
func TestChannelCompactPresentation(t *testing.T) {
	root, project := dockTestRepo(t)
	state := dockTestApp(t, project, root)
	state.initChannelsAt(filepath.Join(t.TempDir(), "channels.sqlite"))
	t.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "客伴开发"})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := state.channels.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac", AgentKind: "claudeCode", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := state.channels.store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力", AgentKind: "codex", WorkDir: root, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = lead.ID
	if _, err := state.channels.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "排查导购菜单隐藏", Kind: channels.TopicInvestigate})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: "请排查 [[topic:investigate|客伴 1.0 淘宝导购菜单隐藏]]", Status: channels.MessageDone, CreatedAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	code := strings.Repeat("const item = 1\n", 14)
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: peer.ID,
		Text:   "排查结论\n\n```ts title=front/qn-seller/src/layouts/XDLayout.tsx:88-100\n" + code + "```\n",
		Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("请排查") {
		t.Fatalf("message body must remain visible after stripping the tag; texts = %v", tt.Texts())
	}
	for _, raw := range []string{"[[topic:", "话题已归档", "内部指令"} {
		if tt.HasText(raw) {
			t.Fatalf("topic tag metadata %q must stay hidden", raw)
		}
	}
	if !tt.HasText("front/qn-seller/src/layouts/XDLayout.tsx:88-100") {
		t.Fatalf("code block header must show the path; texts = %v", tt.Texts())
	}
	if !tt.HasText("展开全部代码") {
		t.Fatalf("long code block must offer expand; texts = %v", tt.Texts())
	}
	if err := tt.Click("展开全部代码"); err != nil {
		t.Fatalf("expand code button not clickable: %v", err)
	}
	tt.Frame()
	if !tt.HasText("收起") {
		t.Fatalf("expanded code block must offer collapse; texts = %v", tt.Texts())
	}
	if len(state.channels.expandedCodeBlocks) != 1 {
		t.Fatalf("expanded code state not recorded: %v", state.channels.expandedCodeBlocks)
	}
	// In IM layout, "# <group>" appears in the left sidebar open topic row, the
	// center header, and the right dock header.
	count := 0
	for _, s := range tt.Texts() {
		if s == "# "+ch.Name {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("channel name appeared %d times; expected sidebar topic + center + dock headers (3)", count)
	}
	if !tt.HasText("主理") || !tt.HasText("已响应") {
		t.Fatalf("quick @ chips must show lead/responded state; texts = %v", tt.Texts())
	}
	if got := relativeCompact(time.Now().Add(-17 * time.Hour)); got != "17h" {
		t.Fatalf("relativeCompact(17h) = %q", got)
	}
	if got := relativeCompact(time.Now().Add(-26 * time.Hour)); got != "1d" {
		t.Fatalf("relativeCompact(1d) = %q", got)
	}
}

func TestChannelDockControls(tst *testing.T) {
	state, ch, vm, mac := policyTestApp(tst, nil)
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false
	state.dockWidth = dockMinWidth
	state.dockSt().widthRestored = true
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatalf("click %q: %v; texts=%v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	choose := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatalf("choose %q: %v; texts=%v", label, err, tt.Texts())
		}
		tt.Frame()
	}
	if tt.HasText("自动接力上限") || tt.HasText("外部机器人通道") || !tt.HasText("自动分工") || !tt.HasText("群聊协作") || !tt.HasText("任务分派") || !tt.HasText("飞书同步") || !tt.HasText("执行规则") {
		tst.Fatalf("unexpected default dock: %v", tt.Texts())
	}
	click("话题分类")
	choose("Bug")
	topic, err := state.channels.store.GetTopic(ch.Topics[0].ID)
	if err != nil || topic.Kind != channels.TopicBug {
		tst.Fatalf("category not saved: %v, %v", topic.Kind, err)
	}
	click("群聊协作")
	if !state.channels.chModalOpen || state.channels.chModalTab != 0 {
		tst.Fatalf("channel settings modal did not open on tab 0")
	}
	click("增加一轮")
	saved, err := state.channels.store.GetChannel(ch.ID)
	if err != nil || saved.EffectiveMaxAutoHops() != 7 {
		tst.Fatalf("relay settings not saved: %+v, %v", saved, err)
	}
	click("减少一轮")
	state.channels.chModalOpen = false
	tt.Frame()
	click("切换主理人")
	choose("@Mac")
	saved, err = state.channels.store.GetChannel(ch.ID)
	if err != nil || saved.EffectiveMaxAutoHops() != 6 || saved.LeadMemberID != mac.ID {
		tst.Fatalf("lead settings not saved: %+v, %v", saved, err)
	}
	click("查看成员 开发主力")
	click("设为主理")
	saved, err = state.channels.store.GetChannel(ch.ID)
	if err != nil || saved.EffectiveMaxAutoHops() != 6 || saved.LeadMemberID != vm.ID {
		tst.Fatalf("profile lead not saved: %+v, %v", saved, err)
	}
	click("取消主理")
	if _, err := state.channels.store.DeleteMember(vm.ID); err != nil {
		tst.Fatal(err)
	}
	state.refreshChannelsCache(ch.ID, topic.ID)
	tt.Frame()
	tt.Frame()
	if tt.HasText("成员详情") || !tt.HasText("群聊成员") || !tt.HasText("群聊协作") {
		tst.Fatalf("stale member details or lost dock state: %v", tt.Texts())
	}
	if _, ok := tt.Find("频道操作"); ok {
		tst.Fatal("duplicate channel menu")
	}
	if err := tt.RightClick(ch.Name); err != nil {
		tst.Fatal(err)
	}
	for _, item := range []string{"在编辑器中打开项目", "查看项目 Git 变更", "编辑群聊", "删除群聊…"} {
		if !slices.Contains(tt.Menu(), item) {
			tst.Fatal(item, tt.Menu())
		}
	}
	if err := tt.ChooseMenuItem("编辑群聊"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !state.channels.chModalOpen || state.channels.chModalEditID != ch.ID {
		tst.Fatal("wrong channel editor")
	}
	state.channels.chModalOpen = false
	tt.Frame()
	click("设定验收")
	if !state.channels.verModalOpen || state.channels.verModalTopicID != topic.ID {
		tst.Fatal("wrong acceptance editor")
	}
	state.channels.verModalOpen = false
	tt.Frame()
	click("查看成员 Mac")
	state.startNewTopicDraft(ch.ID)
	tt.Frame()
	if tt.HasText("成员详情") || tt.HasText("话题分类") || tt.HasText("自动接力上限") || !tt.HasText("新话题") {
		tst.Fatalf("stale dock after switching topic: %v", tt.Texts())
	}
}

func TestMemberEditorAgentAndWorkspace(tst *testing.T) {
	state, ch, _, mac := policyTestApp(tst, nil)
	other := state.projectList[0]
	other.ID = "other"
	other.Name = "第二工作区"
	other.Path = tst.TempDir()
	state.projectList = append(state.projectList, other)
	state.openEditMemberModal(mac)
	st := state.channels
	st.memModalAgentsHost = memberAgentEnvKey("")
	st.memModalAgentInstalls = map[string]string{}
	for _, k := range launch.BuiltinKinds() {
		if AgentIcon(string(k)) == nil {
			tst.Fatalf("missing avatar for %s", k)
		}
		st.memModalAgentInstalls[string(k)] = "/test/" + string(k)
	}
	st.memModalModel = "old-model"
	tt := ui.NewTester(state.channelsModals, 820, 700)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatalf("%v; texts = %v", err, tt.Texts())
		}
		tt.Frame()
	}
	click("Codex")
	if st.memModalAgent != string(launch.Codex) || st.memModalModel != "" || !tt.HasText("@Mac · Codex") {
		tst.Fatalf("header should follow the draft engine: %v", tt.Texts())
	}
	click(t("选择工作区", "Choose workspace"))
	click(other.Name)
	if st.memModalWorkDir != other.Path || st.memModalProjectPopover || st.memModalHandle != mac.Handle {
		tst.Fatal("workspace selection did not update the draft correctly")
	}
	old, err := st.store.GetMember(mac.ID)
	if err != nil || old.AgentKind != mac.AgentKind || old.WorkDir != mac.WorkDir {
		tst.Fatalf("draft leaked before saving: %v, %v", old, err)
	}
	click(t("保存更新", "Save changes"))
	saved, err := st.store.GetMember(mac.ID)
	if err != nil || st.memModalOpen || saved.AgentKind != string(launch.Codex) || saved.WorkDir != other.Path {
		tst.Fatalf("member update failed: %v, %v", saved, err)
	}
	state.openAddMemberModal(ch.ID)
	if state.commitMemberModal() || st.memModalTab != 1 {
		tst.Fatal("missing handle must open the profile tab")
	}
	st.memModalHandle = "new"
	st.memModalWorkDir = ""
	if state.commitMemberModal() || st.memModalTab != 0 {
		tst.Fatal("missing directory must open the environment tab")
	}
}

func TestChannelReadingAndControlScale(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	for _, label := range []string{t("切换主理人", "Change lead"), t("暂停接力", "Pause relay"), t("完成话题", "Resolve"), t("图片", "Image")} {
		box, ok := tt.Find(label)
		if !ok || box.H != toolButtonSize {
			tst.Errorf("toolbar %q: %v, want %v", label, box, toolButtonSize)
		}
	}
	theme := a.channelMarkdownOptions(ch, ch.Topics[0], 1).Theme
	if theme.FontSize != agentBodyFont || theme.Headings[0].Size*theme.FontSize > 17.1 {
		tst.Errorf("channel typography: body %.1f, h1 %.1f", theme.FontSize, theme.Headings[0].Size*theme.FontSize)
	}
	for _, status := range []channels.MessageStatus{channels.MessageCancelled, channels.MessageError, channels.MessageStreaming} {
		if channelRoundResponded([]channels.Message{{SenderType: channels.SenderMember, SenderID: "m", Status: status}})["m"] {
			tst.Errorf("%s is not a completed response", status)
		}
	}
}

func TestChannelToolbarFitsNarrowPane(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.globalTabStrip, 340, 180)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("话题操作"); ok {
		tst.Fatal("duplicate topic menu")
	}
	if b, ok := tt.Find("切换成员与群聊设置"); !ok || b.X < 0 || b.X+b.W > 340 {
		tst.Errorf("settings outside narrow pane: %v", b)
	}
}

func TestChannelRosterMenuSurvivesUnrelatedNotify(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if err := tt.Click("管理成员"); err != nil {
		tst.Fatal(err)
	}
	if !tt.HasText("调整成员顺序") {
		tst.Fatal("menu did not open")
	}
	a.notifyChannelsUI()
	tt.Frame()
	if !tt.HasText("调整成员顺序") {
		tst.Fatal("menu closed after unrelated notify")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("调整成员顺序") {
		tst.Fatal("menu did not close on Escape")
	}
}

func TestChannelQuickMentionsFitNarrowComposer(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	for _, name := range []string{"文档编写", "中台开发", "BUG 排查"} {
		ch.Members = append(ch.Members, channels.Member{ID: name, Handle: name, Enabled: true})
	}
	top := ch.Topics[0]
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { ui.Spacer(); a.channelComposer(ch, top) })
	}, 340, 600)
	tt.Frame()
	tt.Frame()
	if err := tt.Click(t("选择提及成员", "Choose members")); err != nil {
		tst.Fatal(err)
	}
	if err := tt.Click("@Mac"); err != nil {
		tst.Fatal(err)
	}
	if !a.hasChannelDraftMention(top.ID, mac.ID) {
		tst.Fatal("narrow menu did not target Mac")
	}
}

func TestChannelMemberToggleDisablesAndHidesMentions(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "开关测试群"})
	if err != nil {
		tst.Fatal(err)
	}
	devA, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev-a", DisplayName: "开发A", Avatar: "portrait:7",
		AgentKind: "claudeCode", WorkDir: root, RoleKind: channels.RoleDev, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	devB, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev-b", DisplayName: "开发B",
		AgentKind: "claudeCode", WorkDir: root, RoleKind: channels.RoleDev, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	ch.LeadMemberID = devA.ID
	if _, err := state.channels.store.UpdateChannel(ch); err != nil {
		tst.Fatal(err)
	}
	top := ch.Topics[0]
	if _, err := state.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "先跑一下", []string{devA.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	state.addChannelDraftMention(top.ID, devA.ID)
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	// A second window changed the avatar after this roster was rendered.
	devA.Avatar = "portrait:12"
	if _, _, err := state.channels.store.UpdateMember(devA); err != nil {
		tst.Fatal(err)
	}

	// Toggle devA off directly from the right sidebar member list.
	if err := tt.Click(t("切换成员启用状态 ", "Toggle member ") + "开发A"); err != nil {
		tst.Fatalf("member toggle switch not found: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()

	// Must not navigate into member details when clicking the switch.
	if state.channels.dock.memberID != "" {
		tst.Fatalf("clicking member toggle opened details for %q", state.channels.dock.memberID)
	}
	fresh, err := state.channels.store.GetMember(devA.ID)
	if err != nil || fresh.Enabled {
		tst.Fatalf("devA.Enabled = %v (err=%v), want false", fresh.Enabled, err)
	}
	if fresh.Avatar != devA.Avatar {
		tst.Fatalf("avatar on disable: %q", fresh.Avatar)
	}
	if len(drv.canceled) != 1 || drv.canceled[0] != channels.SessionKey(ch.ID, top.ID, devA.ID) {
		tst.Fatalf("expected active turn for devA cancelled, got %v", drv.canceled)
	}
	if state.hasChannelDraftMention(top.ID, devA.ID) {
		tst.Fatal("disabled devA remained in draftMentions")
	}
	if !tt.HasText(t("1 / 2 启用", "1 / 2 enabled")) || !tt.HasText(t("@开发A（已停用）", "@开发A (disabled)")) {
		tst.Fatalf("expected 1/2 count and disabled lead indicator; texts = %v", tt.Texts())
	}
	if !tt.HasText("@开发B") {
		tst.Fatalf("expected active devB still in quick mentions; texts = %v", tt.Texts())
	}
	_ = devB

	// Toggle devA back on.
	if err := tt.Click(t("切换成员启用状态 ", "Toggle member ") + "开发A"); err != nil {
		tst.Fatalf("member toggle switch not found on re-enable: %v", err)
	}
	tt.Frame()
	fresh, err = state.channels.store.GetMember(devA.ID)
	if fresh.Avatar != devA.Avatar {
		tst.Fatalf("avatar on enable: %q", fresh.Avatar)
	}
	if err != nil || !fresh.Enabled {
		tst.Fatalf("devA.Enabled after re-enable = %v (err=%v), want true", fresh.Enabled, err)
	}
}

func TestChannelMessageNoteFooterPopover(tst *testing.T) {
	// 1. Parser unit check: raw multi-directive, interpreted lines, and fenced code safety.
	raw := strings.Join([]string{
		"正文第一段",
		"```txt",
		"[[证据:代码块里不要提取]]",
		"证据 · 代码块里也不要提取",
		"```",
		"[[证据:4 个服务 test 编译全部 exit 0]] [[证据:base 9999522 构建失败]] [[结论:4 个服务通过，base 阻塞]]",
		"事实 · 已有 16 份泳道配置",
	}, "\n")
	body, notes := extractChannelMessageNotes(raw)
	if strings.Contains(body, "4 个服务 test 编译全部") || strings.Contains(body, "已有 16 份泳道配置") {
		tst.Fatalf("notes leaked into body: %q", body)
	}
	if !strings.Contains(body, "[[证据:代码块里不要提取]]") || !strings.Contains(body, "证据 · 代码块里也不要提取") {
		tst.Fatalf("fenced code block was modified: %q", body)
	}
	if len(notes) != 4 {
		tst.Fatalf("notes = %+v, want 4", notes)
	}

	// 2. UI render + footer reaction pills + popover with multiple items.
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "证据卡片群"})
	if err != nil {
		tst.Fatal(err)
	}
	mac, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	top := ch.Topics[0]
	msg1, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: "Mac",
		Text:   "4 个服务一起编译通过了。\n\n[[证据:4 个服务 test 提交与预期一致，go build exit 0]] [[证据:base 9999522 的 custom_order 被 etcd 冲突阻塞]] [[结论:4 个服务编译通过，base 仍阻塞]]",
		Status: channels.MessageDone, CreatedAt: time.Now().Add(-time.Minute),
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: "Mac",
		Text:   "证据 · #427：已在频道回报编译结果",
		Status: channels.MessageDone, CreatedAt: time.Now(),
	}); err != nil {
		tst.Fatal(err)
	}

	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	tt.Frame()

	// Raw directives and note bodies must not be dumped directly into the bubble.
	if !tt.HasText("4 个服务一起编译通过了。") {
		tst.Fatalf("expected body text visible; texts = %v", tt.Texts())
	}
	for _, hidden := range []string{"[[证据:", "[[结论:", "go build exit 0", "已在频道回报编译结果"} {
		if tt.HasText(hidden) {
			tst.Fatalf("note text %q should not be rendered inline in bubble; texts = %v", hidden, tt.Texts())
		}
	}
	// Note-only message renders a quiet summary instead of an empty bubble.
	if !tt.HasText("已记录 1 条证据，点击下方按钮查看详情") {
		tst.Fatalf("note-only message missing quiet summary; texts = %v", tt.Texts())
	}

	// Click the "证据 2" footer reaction pill -> popover opens showing both evidence items.
	if err := tt.Click("证据 2"); err != nil {
		tst.Fatalf("footer reaction pill '证据 2' not found: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	if state.channels.notePopMsgID != msg1.ID || state.channels.notePopKind != "证据" {
		tst.Fatalf("popover state = (%d, %q), want (%d, 证据)", state.channels.notePopMsgID, state.channels.notePopKind, msg1.ID)
	}
	popTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		"4 个服务 test 提交与预期一致，go build exit 0",
		"base 9999522 的 custom_order 被 etcd 冲突阻塞",
		"全部 3",
		"复制全部",
	} {
		if !strings.Contains(popTexts, want) {
			tst.Fatalf("popover missing %q; texts = %v", want, tt.Texts())
		}
	}

	if err := tt.Click("沉淀"); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("已沉淀") || !tt.HasText("复制全部") || state.channels.notePopMsgID != msg1.ID {
		tst.Fatal("promotion lost popover state", tt.Texts())
	}
	items, err := state.channels.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 1 || items[0].SourceMsgID != msg1.ID || items[0].TopicID != top.ID || items[0].Kind != channels.KnowledgeFact {
		tst.Fatalf("saved note: %+v %v", items, err)
	}
	if err := tt.Click("沉淀"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	items, err = state.channels.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 2 || items[0].Content == items[1].Content {
		tst.Fatalf("second note: %+v %v", items, err)
	}
	// Switch to "全部 3" tab inside the popover -> conclusion also appears.
	if err := tt.Click("全部 3"); err != nil {
		tst.Fatalf("popover '全部 3' tab not clickable: %v", err)
	}
	tt.Frame()
	if !tt.HasText("4 个服务编译通过，base 仍阻塞") {
		tst.Fatalf("all-notes tab did not show conclusion; texts = %v", tt.Texts())
	}
	if !tt.HasText("已沉淀") {
		tst.Fatal("lost state after filtering")
	}
	if err := tt.Click("沉淀"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	items, err = state.channels.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 3 {
		tst.Fatalf("all notes: %+v %v", items, err)
	}
	for _, item := range items {
		if item.Kind == channels.KnowledgeDecision && item.Content == "4 个服务编译通过，base 仍阻塞" {
			return
		}
	}
	tst.Fatal("missing promoted conclusion")

}

func TestChannelMCPNotePostsFoldIntoTurnCard(tst *testing.T) {
	// 1. Same-turn channel_mcp note posts fold into the member's reply card,
	// while standalone consecutive MCP note posts collapse into a single card.
	now := time.Now()
	rawMsgs := []channels.Message{
		{ID: 407, SenderType: channels.SenderUser, Text: "请排查", Status: channels.MessageDone, CreatedAt: now.Add(-2 * time.Minute)},
		{ID: 412, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", TriggerID: 407, Hop: 1, Status: channels.MessageDone, Text: "排查完成。\n\n[[结论:4 个服务均通过]]", CreatedAt: now.Add(-time.Minute)},
		{ID: 413, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", TriggerID: 407, Hop: 1, Status: channels.MessageDone, Text: "证据 · task-worker 编译通过", CreatedAt: now.Add(-59 * time.Second)},
		{ID: 414, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", TriggerID: 407, Hop: 1, Status: channels.MessageDone, Text: "证据 · keban-admin 编译通过", CreatedAt: now.Add(-58 * time.Second)},
		{ID: 415, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", TriggerID: 407, Hop: 1, Status: channels.MessageDone, Text: "事实 · base 已升至 v1.1.80", CreatedAt: now.Add(-57 * time.Second)},
		{ID: 416, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", TriggerID: 407, Hop: 1, Status: channels.MessageDone, Text: "事实 · base 已升至 v1.1.80", CreatedAt: now.Add(-56 * time.Second)},
		// Standalone MCP notes from another trigger (no formal reply card present).
		{ID: 420, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", TriggerID: 419, Hop: 1, Status: channels.MessageDone, Text: "证据 · 独立证据 A", CreatedAt: now.Add(-10 * time.Second)},
		{ID: 421, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", TriggerID: 419, Hop: 1, Status: channels.MessageDone, Text: "事实 · 独立事实 B", CreatedAt: now.Add(-9 * time.Second)},
	}
	rows := buildChannelDisplayRows(rawMsgs)
	if len(rows) != 3 {
		tst.Fatalf("display rows = %d, want 3 (user + reply with folded notes + 1 merged standalone card)", len(rows))
	}
	if rows[1].msg.ID != 412 || len(rows[1].extraNotes) != 4 {
		tst.Fatalf("reply row = id %d extraNotes %d, want id 412 with 4 extra notes", rows[1].msg.ID, len(rows[1].extraNotes))
	}
	if rows[2].msg.ID != 420 || len(rows[2].extraNotes) != 1 {
		tst.Fatalf("standalone merged row = id %d extraNotes %d, want id 420 with 1 extra note", rows[2].msg.ID, len(rows[2].extraNotes))
	}

	// 2. End-to-end UI check: folded notes appear in the reply card's footer
	// pills and popover with their original #SourceID, without stacked empty cards.
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "聚合测试群"})
	if err != nil {
		tst.Fatal(err)
	}
	mac, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	top := ch.Topics[0]
	userMsg, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: "请验证编译", Status: channels.MessageDone, CreatedAt: now.Add(-2 * time.Minute),
	})
	if err != nil {
		tst.Fatal(err)
	}
	replyMsg, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: "Mac",
		TriggerID: userMsg.ID, Hop: 1, Status: channels.MessageDone,
		Text: "全部验证完成。\n\n[[结论:编译全部通过]]", CreatedAt: now.Add(-time.Minute),
	})
	if err != nil {
		tst.Fatal(err)
	}
	for _, noteText := range []string{
		"证据 · task-worker exit 0",
		"证据 · keban-admin exit 0",
		"事实 · 4 个服务已升级依赖",
	} {
		if _, err := state.channels.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: "Mac",
			Source: "channel_mcp", TriggerID: userMsg.ID, Hop: 1, Status: channels.MessageDone,
			Text: noteText, CreatedAt: now.Add(-30 * time.Second),
		}); err != nil {
			tst.Fatal(err)
		}
	}

	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	tt.Frame()

	// No stacked "已记录 1 条证据..." placeholder cards should be rendered.
	if tt.HasText("已记录 1 条证据，点击下方按钮查看详情") {
		tst.Fatalf("MCP note posts should be folded into the reply card, not stacked; texts = %v", tt.Texts())
	}
	if !tt.HasText("全部验证完成。") || !tt.HasText("证据") || !tt.HasText("事实") || !tt.HasText("结论") {
		tst.Fatalf("expected reply card with aggregated footer pills; texts = %v", tt.Texts())
	}
	if err := tt.Click("证据 2"); err != nil {
		tst.Fatalf("aggregated '证据 2' pill not clickable: %v", err)
	}
	tt.Frame()
	if state.channels.notePopMsgID != replyMsg.ID {
		tst.Fatalf("popover opened on msg %d, want reply %d", state.channels.notePopMsgID, replyMsg.ID)
	}
	popTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"task-worker exit 0", "keban-admin exit 0", "全部 4"} {
		if !strings.Contains(popTexts, want) {
			tst.Fatalf("popover missing %q; texts = %v", want, tt.Texts())
		}
	}
	if err := tt.Click("沉淀"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	items, err := state.channels.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 1 || items[0].SourceMsgID <= replyMsg.ID {
		tst.Fatalf("folded note source: %+v %v", items, err)
	}

}

func TestChannelPartialFailureAndLateEvents(tst *testing.T) {
	a, ch, _, m := policyTestApp(tst, nil)
	d := &stubChannelDriver{}
	h := channels.NewHub(a.channels.store, d, nil)
	a.channels.hub = h
	top := ch.Topics[0]
	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "test", []string{m.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	req := d.turns[0]
	emit := func(kind string, v any) {
		raw, err := json.Marshal(v)
		if err != nil || !a.applyChannelAgentEvent(protocol.Event{Type: kind, Payload: raw}) {
			tst.Fatal(kind, err)
		}
	}
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{ID: req.SessionKey, ChannelAttempt: req.Attempt, Index: 0, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "partial"}})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{ID: req.SessionKey, ChannelAttempt: req.Attempt, Status: acpservice.StatusReady, Error: "prompt failed"})
	msgs, err := a.channels.store.ListTopicMessages(top.ID, 1)
	if err != nil || len(msgs) != 1 || msgs[0].Status != channels.MessageError || msgs[0].Text != "partial" || msgs[0].Error != "prompt failed" {
		tst.Fatal(msgs, err)
	}
	if err := h.ResendMessage(ctx, ch.ID, top.ID, req.MessageID); err != nil {
		tst.Fatal(err)
	}
	next := d.turns[1]
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{ID: req.SessionKey, ChannelAttempt: req.Attempt, Index: 1, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "stale"}})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{ID: req.SessionKey, ChannelAttempt: req.Attempt, Status: acpservice.StatusFailed, Error: "stale"})
	emit(protocol.EventAgentExit, acpservice.ExitEvent{ID: req.SessionKey, ChannelAttempt: req.Attempt, Code: 1})
	msgs, err = a.channels.store.ListTopicMessages(top.ID, 1)
	if err != nil || len(msgs) != 1 || msgs[0].Status != channels.MessageStreaming || msgs[0].Text != "" || !h.IsActiveAttempt(next.SessionKey, next.Attempt) {
		tst.Fatal(msgs, err)
	}
}

func TestChannelPhase2FoldRepliesHeaderRefsAndJump(tst *testing.T) {
	now := time.Now()
	// 1. Unit check: same-turn non-dispatch MCP replies fold into the primary
	// ACP reply card, while dispatch MCP posts (with mentions / verify_request)
	// remain standalone cards.
	raw := []channels.Message{
		{ID: 468, SenderType: channels.SenderUser, Text: "测试跨机器交互", Status: channels.MessageDone, CreatedAt: now.Add(-2 * time.Minute)},
		{ID: 469, SenderType: channels.SenderMember, SenderID: "mac", SenderName: "Mac", Source: "channel_mcp", WorkAction: "member_ask", Mentions: []string{"bug"}, HasRequests: true, TriggerID: 468, Hop: 1, Status: channels.MessageDone, Text: "@bug 请确认收到", CreatedAt: now.Add(-90 * time.Second)},
		{ID: 470, SenderType: channels.SenderMember, SenderID: "bug", SenderName: "BUG排查", Source: "channel_mcp", WorkAction: "channel_reply", TriggerID: 469, Hop: 2, Status: channels.MessageDone, Text: "已收到请求，正在核查", CreatedAt: now.Add(-85 * time.Second)},
		{ID: 471, SenderType: channels.SenderMember, SenderID: "bug", SenderName: "BUG排查", Source: "channel_mcp", TriggerID: 469, Hop: 2, Status: channels.MessageDone, Text: "证据 · 交互链路校验通过", CreatedAt: now.Add(-82 * time.Second)},
		{ID: 472, SenderType: channels.SenderMember, SenderID: "bug", SenderName: "BUG排查", TriggerID: 469, Hop: 2, Status: channels.MessageDone, DurationMs: 8700, Text: "正式回应：链路正常，详见 #469。", CreatedAt: now.Add(-80 * time.Second)},
	}
	rows := buildChannelDisplayRows(raw)
	if len(rows) != 3 {
		tst.Fatalf("display rows = %d, want 3 (#468 user, #469 dispatch, #472 main reply)", len(rows))
	}
	if rows[2].msg.ID != 472 || len(rows[2].extraPosts) != 1 || rows[2].extraPosts[0].ID != 470 || len(rows[2].extraNotes) != 1 || rows[2].extraNotes[0].SourceID != 471 {
		tst.Fatalf("folded row = %+v", rows[2])
	}
	if idx := channelRowIndexForMessage(rows, 470); idx != 2 {
		tst.Fatalf("folded post #470 row index = %d, want 2", idx)
	}

	// 2. End-to-end UI check: single #ID in header, duration shown, folded
	// "执行过程 1" popover opens, and clicking reply reference jumps & highlights.
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "第二阶段群"})
	if err != nil {
		tst.Fatal(err)
	}
	mac, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	bug, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "bug", DisplayName: "BUG排查",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	top := ch.Topics[0]
	uMsg, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: "开始测试", Status: channels.MessageDone, CreatedAt: now.Add(-2 * time.Minute),
	})
	if err != nil {
		tst.Fatal(err)
	}
	askMsg, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: "Mac",
		Source: "channel_mcp", TriggerID: uMsg.ID, Hop: 1, Mentions: []string{bug.Handle},
		Text: "@bug 请回应", Status: channels.MessageDone, CreatedAt: now.Add(-90 * time.Second),
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: bug.ID, SenderName: "BUG排查",
		Source: "channel_mcp", TriggerID: askMsg.ID, Hop: 2,
		Text: "中间过程汇报：已收到请求", Status: channels.MessageDone, CreatedAt: now.Add(-85 * time.Second),
	}); err != nil {
		tst.Fatal(err)
	}
	replyMsg, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: bug.ID, SenderName: "BUG排查",
		TriggerID: askMsg.ID, Hop: 2,
		Text: "最终回应：链路正常", Status: channels.MessageDone, CreatedAt: now.Add(-80 * time.Second),
	})
	if err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	// Inject duration metadata on cached message to verify header duration rendering.
	for i := range state.channels.messages[top.ID] {
		if state.channels.messages[top.ID][i].ID == replyMsg.ID {
			state.channels.messages[top.ID][i].DurationMs = 8700
		}
	}
	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	tt.Frame()

	// Folded MCP post should not appear as a standalone bubble, but via "执行过程 1".
	if tt.HasText("中间过程汇报：已收到请求") {
		tst.Fatalf("same-turn MCP post should be folded; texts = %v", tt.Texts())
	}
	if !tt.HasText("最终回应：链路正常") || !tt.HasText("执行过程") {
		tst.Fatalf("expected main reply with folded process pill; texts = %v", tt.Texts())
	}
	// Header must show #replyMsg.ID only once (no duplicate #ID), plus duration.
	idPrefix := "#" + string(rune('0'+replyMsg.ID))
	idHits := 0
	for _, s := range tt.Texts() {
		if strings.HasPrefix(s, idPrefix+" · ") || s == idPrefix {
			idHits++
		}
	}
	if idHits != 1 {
		tst.Fatalf("reply header showed %s %d times, want 1; texts = %v", idPrefix, idHits, tt.Texts())
	}
	joined := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(joined, "8.7s") || strings.Contains(joined, "耗时") {
		tst.Fatalf("expected iconized duration '8.7s' without '耗时' label in header; texts = %v", tt.Texts())
	}

	// Open the folded process popover.
	if err := tt.Click("执行过程 1"); err != nil {
		tst.Fatalf("process pill not clickable: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	if state.channels.postPopMsgID != replyMsg.ID || !tt.HasText("中间过程汇报：已收到请求") {
		tst.Fatalf("folded process popover did not open: postPop=%d texts=%v", state.channels.postPopMsgID, tt.Texts())
	}
	if err := tt.Click("关闭"); err != nil {
		tst.Fatalf("process popover close button not clickable: %v", err)
	}
	tt.Frame()

	// Click the header reply reference button to jump to & highlight askMsg.
	refBtnLabel := state.channelTriggerRefLabel(ch, top.ID, askMsg.ID)
	if err := tt.Click(refBtnLabel); err != nil {
		tst.Fatalf("reply ref button %q not clickable: %v; texts = %v", refBtnLabel, err, tt.Texts())
	}
	tt.Frame()
	if state.channels.highlightMsgID != askMsg.ID {
		tst.Fatalf("highlightMsgID = %d, want %d", state.channels.highlightMsgID, askMsg.ID)
	}
}

func TestChannelMemberStatusViewThreeLayers(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "三层状态群"})
	if err != nil {
		tst.Fatal(err)
	}
	localM, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "deepSeek", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	remoteM, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力",
		AgentKind: "claudeCode", Remote: "vm121", WorkDir: "/home/wu/app", Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	top := ch.Topics[0]
	state.selectTopic(ch.ID, top.ID)

	// 1. Local member running with active tool & elapsed time.
	if _, err := state.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "请执行编译验证", []string{localM.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	req := drv.turns[0]
	emit := func(kind string, v any) {
		raw, _ := json.Marshal(v)
		state.applyChannelAgentEvent(protocol.Event{Type: kind, Payload: raw})
	}
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: req.SessionKey, ChannelAttempt: req.Attempt, Status: acpservice.StatusReady, SessionID: "sess-mac-12345678",
	})
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: req.SessionKey, ChannelAttempt: req.Attempt, Index: 1,
		Entry: acp.Entry{
			Kind: acp.EntryTool,
			Tool: &acp.Tool{ID: "t1", Title: "正在执行编译验证", Status: "running", Command: "go build ./..."},
		},
	})
	rt := state.channels.hub.MemberStatus(ch.ID, top.ID, localM.ID)
	if rt.StartedAt.IsZero() {
		tst.Fatal("expected MemberRuntime.StartedAt populated while running")
	}
	svRun := state.channelMemberStatusView(ch, top, localM, rt.StartedAt.Add(12*time.Second))
	if svRun.Machine.Label != t("本地", "Local") || svRun.Session.Label != t("就绪", "Ready") || svRun.Task.Label != t("执行中", "Running") {
		tst.Fatalf("3-layer running status = (%q, %q, %q), want (本地, 就绪, 执行中)", svRun.Machine.Label, svRun.Session.Label, svRun.Task.Label)
	}
	if svRun.PrimaryLabel != t("执行中", "Running") || !strings.Contains(svRun.Subline, "正在执行编译验证") || !strings.Contains(svRun.Subline, "12s") {
		tst.Fatalf("running primary/subline = (%q, %q)", svRun.PrimaryLabel, svRun.Subline)
	}

	// 2. Idle member with prior completed response shows relative last reply time.
	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: req.SessionKey, ChannelAttempt: req.Attempt, Index: 2,
		Entry: acp.Entry{Kind: acp.EntryAgent, Text: "编译验证通过"},
	})
	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: req.SessionKey, ChannelAttempt: req.Attempt, Status: acpservice.StatusReady, SessionID: "sess-mac-12345678",
	})
	state.refreshChannelsCache(ch.ID, top.ID)
	nowAfter2m := time.Now().Add(2*time.Minute + 5*time.Second)
	svIdle := state.channelMemberStatusView(ch, top, localM, nowAfter2m)
	if svIdle.Task.Label != t("空闲", "Idle") || svIdle.PrimaryLabel != t("空闲", "Idle") {
		tst.Fatalf("idle status = task %q primary %q", svIdle.Task.Label, svIdle.PrimaryLabel)
	}
	if !strings.Contains(svIdle.Subline, "上次响应") || !strings.Contains(svIdle.Subline, "2 分钟前") {
		tst.Fatalf("idle subline = %q, want 上次响应 2 分钟前", svIdle.Subline)
	}

	// 3. Remote member with SSH failure shows 连接失败, error reason, and inline 重新连接.
	state.remotesMu.Lock()
	if state.remoteStates == nil {
		state.remoteStates = map[string]*remoteConnState{}
	}
	state.remoteStates["vm121"] = &remoteConnState{err: "SSH 认证失败\npermission denied"}
	state.remotesMu.Unlock()
	svFail := state.channelMemberStatusView(ch, top, remoteM, time.Now())
	if svFail.Machine.Label != t("连接失败", "Connection failed") || svFail.Session.Label != t("未启动", "Not started") || svFail.Task.Label != t("空闲", "Idle") {
		tst.Fatalf("remote failed 3-layer = (%q, %q, %q)", svFail.Machine.Label, svFail.Session.Label, svFail.Task.Label)
	}
	if svFail.PrimaryLabel != t("连接失败", "Connection failed") || svFail.Subline != "SSH 认证失败" || svFail.ActionLabel != t("重新连接", "Reconnect") || !svFail.NeedsAction {
		tst.Fatalf("remote failed summary = primary %q subline %q action %q needs %v", svFail.PrimaryLabel, svFail.Subline, svFail.ActionLabel, svFail.NeedsAction)
	}

	// 4. Interrupted task (MessageCancelled) reflects 中断 in Task layer.
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: localM.ID, SenderName: "Mac",
		Status: channels.MessageCancelled, CreatedAt: time.Now().Add(-3 * time.Minute),
	}); err != nil {
		tst.Fatal(err)
	}
	state.refreshChannelsCache(ch.ID, top.ID)
	svCancel := state.channelMemberStatusView(ch, top, localM, time.Now())
	if svCancel.Task.Label != t("中断", "Interrupted") || svCancel.PrimaryLabel != t("已中断", "Interrupted") {
		tst.Fatalf("cancelled status = task %q primary %q", svCancel.Task.Label, svCancel.PrimaryLabel)
	}
}

func TestChannelDockMemberStatusRenderAndDetailCard(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "状态展示群"})
	if err != nil {
		tst.Fatal(err)
	}
	mac, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "deepSeek", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := state.channels.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "dev", DisplayName: "开发主力",
		AgentKind: "claudeCode", Remote: "vm121", WorkDir: "/home/wu/app", Enabled: true,
	}); err != nil {
		tst.Fatal(err)
	}
	top := ch.Topics[0]
	if _, err := state.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: mac.ID, SenderName: "Mac",
		Text: "编译已通过", Status: channels.MessageDone, CreatedAt: time.Now().Add(-2 * time.Minute),
	}); err != nil {
		tst.Fatal(err)
	}
	state.remotesMu.Lock()
	if state.remoteStates == nil {
		state.remoteStates = map[string]*remoteConnState{}
	}
	state.remoteStates["vm121"] = &remoteConnState{err: "SSH 认证失败"}
	state.remotesMu.Unlock()

	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)
	state.dockCollapsed = false

	tt := ui.NewTester(state.View, 1400, 900)
	tt.Frame()
	tt.Frame()

	rosterTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"Mac", "本地 · DeepSeek", "上次响应 2 分钟前", "开发主力", "vm121 · Claude Code", "连接失败", "SSH 认证失败", "重新连接"} {
		if !strings.Contains(rosterTexts, want) {
			tst.Fatalf("sidebar missing %q; texts = %v", want, tt.Texts())
		}
	}

	// Open member details for Mac and verify the 3-layer 运行状态 card renders.
	if err := tt.Click("查看成员 Mac"); err != nil {
		tst.Fatalf("click member Mac failed: %v", err)
	}
	tt.Frame()
	detailTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"成员详情", "运行状态", "机器连接", "Agent 会话", "当前任务", "上次响应", "重置会话"} {
		if !strings.Contains(detailTexts, want) {
			tst.Fatalf("member detail missing %q; texts = %v", want, tt.Texts())
		}
	}
}

func TestMemberModalInputsKeepFocusWhileTyping(tst *testing.T) {
	a, _, _, member := policyTestApp(tst, nil)
	st := a.channels
	a.openEditMemberModal(member)
	st.memModalTab = 1
	tt := ui.NewTester(a.channelsModals, 860, 720)
	tt.Frame()

	origDisplay := st.memModalDisplay
	origHandle := st.memModalHandle
	if err := tt.Click(t("显示名", "Display name")); err != nil {
		tst.Fatalf("click display name input: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	for _, ch := range "XYZ" {
		tt.Type(string(ch))
		tt.Frame()
	}
	if !strings.Contains(st.memModalDisplay, "XYZ") || len(st.memModalDisplay) != len(origDisplay)+3 {
		tst.Fatalf("display name lost focus while typing: got %q (orig %q)", st.memModalDisplay, origDisplay)
	}
	if st.memModalHandle != origHandle {
		tst.Fatalf("typing display name jumped to handle: got %q, want %q", st.memModalHandle, origHandle)
	}

	// Switch to Tab 0 (Environment & Agent) and verify both SSH host and Project directory keep focus.
	if err := tt.Click(t("环境与 Agent", "Environment & Agent")); err != nil {
		tst.Fatalf("click env tab: %v", err)
	}
	tt.Frame()
	origRemote := st.memModalRemote
	origWorkDir := st.memModalWorkDir
	if err := tt.Click(t("项目目录", "Project directory")); err != nil {
		tst.Fatalf("click project dir input: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	for _, ch := range "/sub" {
		tt.Type(string(ch))
		tt.Frame()
	}
	if !strings.Contains(st.memModalWorkDir, "/sub") || len(st.memModalWorkDir) != len(origWorkDir)+4 {
		tst.Fatalf("project dir lost focus while typing: got %q (orig %q)", st.memModalWorkDir, origWorkDir)
	}
	if st.memModalRemote != origRemote {
		tst.Fatalf("typing project dir jumped to remote: got %q, want %q", st.memModalRemote, origRemote)
	}

	if err := tt.Click(t("SSH 主机", "SSH host")); err != nil {
		tst.Fatalf("click SSH host input: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	for _, ch := range "dev" {
		tt.Type(string(ch))
		tt.Frame()
	}
	if !strings.Contains(st.memModalRemote, "dev") || len(st.memModalRemote) != len(origRemote)+3 {
		tst.Fatalf("SSH host lost focus while typing: got %q (orig %q)", st.memModalRemote, origRemote)
	}
}
