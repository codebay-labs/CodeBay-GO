package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelIdleExit(t *testing.T) {
	a, ch, _, m := policyTestApp(t, nil)
	top := ch.Topics[0]
	d := &stubChannelDriver{}
	h := channels.NewHub(a.channels.store, d, nil)
	a.channels.hub = h
	_, err := h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "test", []string{m.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := d.turns[0]
	send := func(k string, e any) {
		raw, _ := json.Marshal(e)
		a.applyChannelAgentEvent(protocol.Event{Type: k, Payload: raw})
	}
	for _, s := range []string{acpservice.StatusRunning, acpservice.StatusReady} {
		send(protocol.EventAgentStatus, acpservice.StatusEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Status: s})
	}
	send(protocol.EventAgentExit, acpservice.ExitEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Code: 1})
	v := a.channelSessionSnapshot(ch.ID, top.ID, m.ID)
	if v.Started || v.LastStatus != acpservice.StatusFailed || h.MemberStatus(ch.ID, top.ID, m.ID).State != channels.MemberIdle {
		t.Fatal("stale idle status", v)
	}
}

func TestChannelHistoryNavigation(t *testing.T) {
	a, ch, _, _ := policyTestApp(t, nil)
	top := ch.Topics[0]
	var first channels.Message
	for i := 0; i < 402; i++ {
		m, err := a.channels.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: fmt.Sprintf("msg-%d", i), Status: channels.MessageDone})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = m
		}
	}
	a.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1300, 870)
	tt.Frame()
	if len(a.channels.messages[top.ID]) != 200 || !a.openChannelLink(channelMessageLink(first)) {
		t.Fatal("unexpected cache or link")
	}
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("msg-0") || a.channels.highlightMsgID != first.ID {
		t.Fatal("missing first message", tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err)
		}
		tt.Advance(250 * time.Millisecond)
	}
	click("较新消息")
	if len(a.channels.history.page) != 200 || a.channels.history.page[0].Text != "msg-1" {
		t.Fatal("incorrect forward page")
	}
	click("回到最新")
	if !tt.HasText("msg-401") {
		t.Fatal("did not return to live page", tt.Texts())
	}
	last := a.channels.messages[top.ID][199]
	click(fmt.Sprintf("消息 #%d 操作", last.ID))
	click("引用回复")
	if a.channels.quotes[top.ID].id != last.ID || !tt.HasText("取消引用") {
		t.Fatal("missing quote")
	}
	click("取消引用")
	if a.channels.quotes[top.ID].id != 0 {
		t.Fatal("quote not removed")
	}
}

func TestChannelRosterManage(t *testing.T) {
	a, ch, vm, mac := policyTestApp(t, nil)
	a.settingsStore = settings.Open(filepath.Join(t.TempDir(), "settings.json"))
	a.settingsLoadOnce()
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	tt := ui.NewTester(a.View, 1400, 960)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err, tt.Texts())
		}
		tt.Advance(250 * time.Millisecond)
	}
	click("管理成员")
	click("调整成员顺序")
	point := func(label string) ui.Point {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatal(label, tt.Texts())
		}
		return ui.Point{X: r.X + 6, Y: r.Y + r.H/2}
	}
	tt.Drag(point("拖动排序 Mac"), point("拖动排序 开发主力"))
	tt.Frame()
	ordered, _ := a.orderedMembers(ch)
	if ordered[0].ID != mac.ID || ch.Members[0].ID != vm.ID {
		t.Fatal("drag did not persist local order")
	}
	click("完成排序")
	click("管理成员")
	click("按启用状态分组")
	mac.Enabled = false
	ordered, grouped := a.orderedMembers(channels.Channel{ID: ch.ID, Members: []channels.Member{mac, vm}})
	if !grouped || ordered[0].ID != vm.ID {
		t.Fatal("not grouped")
	}
	hosts := a.disconnectedMemberHosts([]channels.Member{vm, vm, mac, {Remote: "disabled"}})
	if len(hosts) != 1 || hosts[0] != vm.Remote {
		t.Fatal(hosts)
	}
}

func TestChannelIndependentMCPPosts(t *testing.T) {
	for _, action := range []string{"artifact_publish", "change_publish", "member_notify", "task_complete", "task_block", "verify_report", "task_request_decision"} {
		m := channels.Message{ID: 1, TriggerID: 9, SenderID: "m", SenderType: channels.SenderMember, Status: channels.MessageDone}
		post := m
		post.ID = 2
		post.Source = "channel_mcp"
		post.WorkAction = action
		post.Text = "证据 · 独立消息"
		if rows := buildChannelDisplayRows([]channels.Message{m, post}); len(rows) != 2 {
			t.Fatal(action)
		}
	}
}

func TestChannelReportGrouping(t *testing.T) {
	turn := channels.Message{ID: 2, SenderID: "m", SenderType: channels.SenderMember, TriggerID: 1, TurnGroup: "new", Status: channels.MessageDone, Text: "已回帖 #4"}
	post := turn
	post.Source = "channel_mcp"
	post.ID = 4
	post.WorkAction = "channel_reply"
	post.Text = "具体结果"
	user := channels.Message{ID: 3, SenderType: channels.SenderUser, Text: "another task"}
	if rows := buildChannelDisplayRows([]channels.Message{turn, user, post}); len(rows) != 2 || len(rows[0].extraPosts) != 1 {
		t.Fatal(rows)
	}
	post.TurnGroup = "old"
	if rows := buildChannelDisplayRows([]channels.Message{turn, post}); len(rows) != 2 {
		t.Fatal("folded prior attempt")
	}
	post.TurnGroup = "new"
	turn.Text = "另一项工作"
	if rows := buildChannelDisplayRows([]channels.Message{turn, post}); len(rows) != 2 {
		t.Fatal("folded independent public message")
	}
}

func TestChannelFailureHints(t *testing.T) {
	for _, msg := range []string{"no API key for provider", "SSH permission denied", "model not available", "process exited"} {
		if channelFailureHint(msg) == "" {
			t.Fatal(msg)
		}
	}
	if channelFailureHint("unknown") != "" {
		t.Fatal("unknown error misclassified")
	}
}
