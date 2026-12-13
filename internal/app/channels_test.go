package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

type stubChannelDriver struct {
	turns []channels.TurnRequest
}

func (d *stubChannelDriver) SendTurn(_ context.Context, req channels.TurnRequest) error {
	d.turns = append(d.turns, req)
	return nil
}

func (d *stubChannelDriver) CancelMember(string, string, string) {}
func (d *stubChannelDriver) CloseMember(string, string, string)  {}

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
		state.refreshChannelsCache(chID, topicID)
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

	joined := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"跨端联调群", "新增报表导出", "修复登录超时", "Dev", "@Dev", "@Mac", "vm121", "允许一次 ⌘↵", "等待权限审批 (2)", "自动改代码", "自动审批"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("Channels view missing %q; texts = %v", want, tt.Texts())
		}
	}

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

	// Enter confirms 2nd member as structured chip and clears '@'.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := *state.channels.draftPtr(topic.ID); got != "" {
		t.Fatalf("after Enter draft = %q, want empty", got)
	}
	if !state.hasChannelDraftMention(topic.ID, secondMember.ID) {
		t.Fatalf("expected 2nd member (%s) to be selected as mention chip, got %v", secondMember.ID, state.channels.draftMentions[topic.ID])
	}

	// Backspace on empty draft removes the last mention chip.
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	if state.hasChannelDraftMention(topic.ID, secondMember.ID) {
		t.Fatalf("expected Backspace to remove mention chip, still have %v", state.channels.draftMentions[topic.ID])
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
		state.refreshChannelsCache(chID, topicID)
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
	*state.channels.draftPtr(curTop.ID) = "帮我排查一下测试库订单为什么超时"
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
