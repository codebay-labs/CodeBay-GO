package app

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelSendDoesNotBlockWindow(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	*a.channels.draftPtr(top.ID) = "测试发送响应"
	tt := ui.NewTester(a.View, 1280, 760)
	tt.Frame()
	tt.Frame()
	var armed atomic.Bool
	armed.Store(true)
	h.mu.Lock()
	h.beforeMethod = func(method string) {
		if method == protocol.MethodChannelsSend && armed.CompareAndSwap(true, false) {
			time.Sleep(450 * time.Millisecond)
		}
	}
	h.mu.Unlock()
	start := time.Now()
	if err := tt.Click(t("发送", "Send")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	elapsed := time.Since(start)
	tst.Logf("send click+frame wall latency: %v", elapsed)
	if elapsed > 250*time.Millisecond {
		tst.Fatalf("UI blocked by daemon: %v", elapsed)
	}
	waitUntil(tst, tt, func() bool {
		msgs, err := h.store.ListTopicMessages(top.ID, 0)
		if err != nil {
			return false
		}
		for _, msg := range msgs {
			if msg.SenderType == channels.SenderUser && msg.Text == "测试发送响应" {
				return *a.channels.draftPtr(top.ID) == ""
			}
		}
		return false
	}, "confirmed send")
}

func TestChannelSendSlowRefreshAndSwitchKeepsNewDraft(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	other, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "Another topic"})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	*a.channels.draftPtr(top.ID) = "第一次发送"
	tt := ui.NewTester(a.View, 1280, 760)
	tt.Frame()
	tt.Frame()
	var armed atomic.Bool
	entered := make(chan struct{})
	release := make(chan struct{})
	h.mu.Lock()
	h.beforeMethod = func(method string) {
		if method == protocol.MethodChannelsTopicState && armed.CompareAndSwap(true, false) {
			close(entered)
			select {
			case <-release:
			case <-time.After(800 * time.Millisecond):
			}
		}
	}
	h.mu.Unlock()
	armed.Store(true)
	if err := tt.Click(t("发送", "Send")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	}, "delayed refresh started")
	start := time.Now()
	a.selectTopic(ch.ID, other.ID)
	tt.Frame()
	elapsed := time.Since(start)
	tst.Logf("topic switch during blocked refresh: %v", elapsed)
	if elapsed > 250*time.Millisecond {
		tst.Errorf("topic switch blocked by refresh: %v", elapsed)
	}
	*a.channels.draftPtr(other.ID) = "新话题未发送草稿"
	close(release)
	waitUntil(tst, tt, func() bool { return a.channels.sendPending[top.ID] == nil && !a.channels.refreshIO.running }, "send and refresh settled")
	if a.channels.activeTopicID != other.ID || *a.channels.draftPtr(other.ID) != "新话题未发送草稿" {
		tst.Fatal("late snapshot changed new conversation or draft")
	}
	msgs, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil {
		tst.Fatal(err)
	}
	n := 0
	for _, m := range msgs {
		if m.SenderType == channels.SenderUser && m.Text == "第一次发送" {
			n++
		}
	}
	if n != 1 {
		tst.Fatalf("persisted sent message count=%d", n)
	}
}

func TestChannelSendFailureKeepsDraftAndPreventsDoubleSend(tst *testing.T) {
	a, ch, member, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	draft := "@" + member.Handle + " 测试失败"
	*a.channels.draftPtr(top.ID) = draft
	tt := ui.NewTester(a.View, 1280, 760)
	tt.Frame()
	tt.Frame()
	gate := make(chan struct{})
	entered := make(chan struct{})
	var once atomic.Bool
	once.Store(true)
	h.mu.Lock()
	h.beforeMethod = func(method string) {
		if method == protocol.MethodChannelsSend && once.CompareAndSwap(true, false) {
			close(entered)
			select {
			case <-gate:
			case <-time.After(800 * time.Millisecond):
			}
		}
	}
	h.mu.Unlock()
	if err := tt.Click(t("发送", "Send")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	}, "send in flight")
	a.sendChannelDraft(ch.ID, top.ID)
	if err := h.store.SetMemberEnabled(ch.ID, member.ID, false); err != nil {
		close(gate)
		tst.Fatal(err)
	}
	close(gate)
	waitUntil(tst, tt, func() bool { return a.channels.sendPending[top.ID] == nil }, "send failure returned")
	if *a.channels.draftPtr(top.ID) != draft || !tt.HasText(t("发送失败", "Send failed")) {
		tst.Fatal("failure lost draft or did not report error", *a.channels.draftPtr(top.ID), a.err)
	}
	h.mu.Lock()
	n := h.methods[protocol.MethodChannelsSend]
	h.mu.Unlock()
	if n != 1 {
		tst.Fatalf("duplicate RPC count=%d", n)
	}
	msgs, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil {
		tst.Fatal(err)
	}
	for _, m := range msgs {
		if m.SenderType == channels.SenderUser && m.Text == draft {
			tst.Fatal("rejected message persisted")
		}
	}
}

func TestChannelSendLongTimelineResponsiveness(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	payload := strings.Repeat("这是用于验证长会话滚动的合成文本。", 90)
	for i := 0; i < 180; i++ {
		tools := make([]channels.ToolSummary, 6)
		for j := range tools {
			tools[j] = channels.ToolSummary{CallID: fmt.Sprintf("tool-%d-%d", i, j), Name: "Synthetic tool", Status: "completed", Output: strings.Repeat("fixture ", 40)}
		}
		if _, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, Text: payload, Tools: tools, Status: channels.MessageDone}); err != nil {
			tst.Fatal(err)
		}
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	*a.channels.draftPtr(top.ID) = "长会话发送测试"
	tt := ui.NewTester(a.View, 1440, 850)
	tt.Frame()
	tt.Frame()
	start := time.Now()
	if err := tt.Click(t("发送", "Send")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	elapsed := time.Since(start)
	tst.Logf("180-message + 1080-tool timeline click and render: %v", elapsed)
	if elapsed > 250*time.Millisecond {
		tst.Fatalf("long timeline send blocks: %v", elapsed)
	}
	var maxFrame time.Duration
	deadline := time.Now().Add(4 * time.Second)
	for a.channels.sendPending[top.ID] != nil || a.channels.refreshIO.running {
		start := time.Now()
		tt.Frame()
		maxFrame = max(maxFrame, time.Since(start))
		if time.Now().After(deadline) {
			tst.Fatal("long timeline refresh did not complete")
		}
		time.Sleep(time.Millisecond)
	}
	tst.Logf("max frame while applying long timeline updates: %v", maxFrame)
	if maxFrame > 250*time.Millisecond {
		tst.Fatal("long timeline refresh blocked window", maxFrame)
	}
	if a.channels.activeTopicID != top.ID || *a.channels.draftPtr(top.ID) != "" {
		tst.Fatal("send did not settle")
	}
}

func TestChannelRefreshCoalescesEventBurst(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1280, 760)
	tt.Frame()
	tt.Frame()
	var armed atomic.Bool
	armed.Store(true)
	entered := make(chan struct{})
	release := make(chan struct{})
	h.mu.Lock()
	before := h.methods[protocol.MethodChannelsTopicState]
	h.beforeMethod = func(method string) {
		if method == protocol.MethodChannelsTopicState && armed.CompareAndSwap(true, false) {
			close(entered)
			select {
			case <-release:
			case <-time.After(time.Second):
			}
		}
	}
	h.mu.Unlock()
	ev := channels.ChangeEvent{Kind: channels.ChangeWorkspace, ChannelID: ch.ID, TopicID: top.ID}
	a.onChannelHubEvent(ev)
	waitUntil(tst, tt, func() bool {
		select {
		case <-entered:
			return true
		default:
			return false
		}
	}, "refresh entered")
	for i := 0; i < 30; i++ {
		a.onChannelHubEvent(ev)
	}
	tt.Frame()
	close(release)
	waitUntil(tst, tt, func() bool { return !a.channels.refreshIO.running && a.channels.refreshIO.pending.empty() }, "coalesced event batch")
	h.mu.Lock()
	calls := h.methods[protocol.MethodChannelsTopicState] - before
	h.mu.Unlock()
	tst.Logf("30 workspace events plus initial refresh: %d history RPC(s)", calls)
	if calls < 1 || calls > 3 {
		tst.Fatal("event storm caused repeated reads", calls)
	}
}

func TestChannelRefreshPreservesStreamingAndTerminal(tst *testing.T) {
	a, ch, member, _ := policyTestApp(tst, nil)
	top := ch.Topics[0]
	st := a.channels
	m := channels.Message{ID: 99, ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: member.ID, Status: channels.MessageStreaming, Text: "New live streaming text"}
	st.messages[top.ID] = []channels.Message{m}
	old := m
	old.Text = "New"
	a.applyChannelRefresh(st, channelRefreshPlan{}, channelRefreshResult{states: map[string]channelTopicStateResult{top.ID: {Messages: []channels.Message{old}}}})
	if st.messages[top.ID][0].Text != m.Text {
		tst.Fatal("older read replaced streaming text")
	}
	terminal := m
	terminal.Status = channels.MessageDone
	terminal.Text = "Final answer"
	a.applyChannelRefresh(st, channelRefreshPlan{}, channelRefreshResult{states: map[string]channelTopicStateResult{top.ID: {Messages: []channels.Message{terminal}}}})
	a.applyChannelStreamDeltas([]channels.ChangeEvent{{Kind: channels.ChangeStreamDelta, TopicID: top.ID, MessageID: m.ID, Text: "stale partial"}})
	if got := st.messages[top.ID][0]; got.Status != channels.MessageDone || got.Text != terminal.Text {
		tst.Fatal("late delta replaced completed response", got)
	}
}
