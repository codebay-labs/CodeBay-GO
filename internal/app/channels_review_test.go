package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelIdleExit(t *testing.T) {
	a, ch, _, m := policyTestApp(t, nil)
	h := daemonFor(t, a)
	top := ch.Topics[0]
	_, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "test", []string{m.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	turns := h.driver.Turns()
	if len(turns) != 1 {
		t.Fatalf("expected one turn, got %d", len(turns))
	}
	r := turns[0]
	for _, s := range []string{acpservice.StatusRunning, acpservice.StatusReady} {
		h.emit(protocol.EventAgentStatus, acpservice.StatusEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Status: s})
	}
	// An idle process exiting after its committed turn must not poison the
	// daemon Hub state or the completed reply.
	h.emit(protocol.EventAgentExit, acpservice.ExitEvent{ID: r.SessionKey, ChannelAttempt: r.Attempt, Code: 1})
	if got := h.hub.MemberStatus(ch.ID, top.ID, m.ID).State; got != channels.MemberIdle {
		t.Fatalf("member state after idle exit = %v, want idle", got)
	}
	msgs, err := h.store.ListTopicMessages(top.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	replies := 0
	for _, msg := range msgs {
		if msg.SenderType != channels.SenderMember || msg.SenderID != m.ID {
			continue
		}
		replies++
		if msg.Status == channels.MessageError || strings.Contains(msg.Error, "process exited") {
			t.Fatalf("idle exit marked reply failed: %+v", msg)
		}
	}
	if replies != 1 {
		t.Fatalf("expected one member reply, got %d", replies)
	}
	if v := a.channelSessionSnapshot(ch.ID, top.ID, m.ID); v.Started || v.LastStatus != "" {
		t.Fatalf("app mirrored raw lifecycle events: %+v", v)
	}
}

func TestChannelHistoryNavigation(t *testing.T) {
	a, ch, _, _ := policyTestApp(t, nil)
	h := daemonFor(t, a)
	top := ch.Topics[0]
	var first channels.Message
	for i := 0; i < 402; i++ {
		m, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: fmt.Sprintf("msg-%d", i), Status: channels.MessageDone})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = m
		}
	}
	h.selectTopic(ch.ID, top.ID)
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
	if _, ok := tt.Find(fmt.Sprintf("消息 #%d 操作", last.ID)); ok {
		t.Fatal("duplicate message menu")
	}
	if err := tt.Hover(last.Text); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	click(fmt.Sprintf("消息操作 #%d", last.ID))
	click(fmt.Sprintf("复制消息链接 #%d", last.ID))
	if tt.Clipboard() != channelMessageLink(last) {
		t.Fatal("wrong message link")
	}
}

func TestChannelRosterManage(t *testing.T) {
	settingsTestHome(t)
	a, ch, vm, mac := policyTestApp(t, nil)
	// Roster order and grouping persist through the daemon settings RPC; wire
	// the in-process daemon for settings while channels keep using the harness.
	isolateDaemonData(t)
	wireTestRPC(t, a)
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
	// Same-turn artifact/patch publications fold under their owning member bubble.
	for _, action := range []string{"artifact_publish", "change_publish"} {
		m := channels.Message{ID: 1, TriggerID: 9, SenderID: "m", SenderType: channels.SenderMember, Status: channels.MessageDone}
		post := m
		post.ID = 2
		post.Source = "channel_mcp"
		post.WorkAction = action
		post.Text = "E2 v1 · sample.patch · 120 B"
		rows := buildChannelDisplayRows([]channels.Message{m, post})
		if len(rows) != 1 || len(rows[0].extraFiles) != 1 || rows[0].extraFiles[0].ID != 2 {
			t.Fatalf("expected %s to fold into extraFiles, got %+v", action, rows)
		}
		// Without an owning member message, keep the file row visible on its own.
		if orphan := buildChannelDisplayRows([]channels.Message{post}); len(orphan) != 1 || len(orphan[0].extraFiles) != 0 {
			t.Fatalf("expected orphan %s to stay standalone, got %+v", action, orphan)
		}
	}
	// Same-turn status reports fold under the reply; orphan evidence stays visible.
	for _, action := range []string{"member_notify", "task_complete", "task_block", "verify_report", "task_request_decision"} {
		m := channels.Message{ID: 1, TriggerID: 9, SenderID: "m", SenderType: channels.SenderMember, Status: channels.MessageDone}
		post := m
		post.ID = 2
		post.Source = "channel_mcp"
		post.WorkAction = action
		post.Text = "证据 · 独立消息"
		if rows := buildChannelDisplayRows([]channels.Message{m, post}); len(rows) != 1 || len(rows[0].extraPosts) != 1 || !channelRowContainsMessage(rows[0], post.ID) {
			t.Fatal(action)
		}
		if rows := buildChannelDisplayRows([]channels.Message{post}); len(rows) != 1 || rows[0].msg.ID != post.ID {
			t.Fatal("lost orphan", action)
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

func TestChannelSentQuote(t *testing.T) {
	a, ch, _, m := policyTestApp(t, nil)
	h := daemonFor(t, a)
	top := ch.Topics[0]
	source, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: m.ID, SenderName: m.Label(), Text: "第一行\n第二行", Status: channels.MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1300, 870)
	tt.Frame()
	for _, icon := range []string{"quote", "copy", "link", "reply"} {
		if Chrome(icon) == nil {
			t.Errorf("missing icon %s", icon)
		}
	}
	reply := "回复 @" + m.Label()
	hoverSource := func() {
		if err := tt.Hover("第一行 第二行"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	hoverSource()
	more := fmt.Sprintf("消息操作 #%d", source.ID)
	first, ok := tt.Find(more)
	if !ok {
		t.Fatal("missing message action rail")
	}
	var end float32
	for _, label := range []string{more, "开启话题", "引用"} {
		box, found := tt.Find(label)
		if !found || box.W != first.W || box.H != first.H || box.X != first.X || box.Y < end {
			t.Fatalf("unexpected vertical rail button %s: %v, first %v", label, box, first)
		}
		end = box.Y + box.H
	}
	if err := tt.Click(more); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(fmt.Sprintf("复制消息链接 #%d", source.ID)) || !tt.HasText("复制") {
		t.Fatal("missing accessible actions")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	hoverSource()
	if err := tt.Click("引用"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if q := a.channels.quotes[top.ID]; q.id != source.ID || q.autoMention != m.ID || !tt.HasText("取消引用") {
		t.Fatalf("quote not selected: %+v", q)
	}
	*a.channels.draftPtr(top.ID) += " 继续"
	a.sendChannelDraft(ch.ID, top.ID)
	waitUntil(t, tt, func() bool { return a.channels.sendPending[top.ID] == nil }, "quoted message confirmed")
	tt.Advance(250 * time.Millisecond)
	title := fmt.Sprintf("引用 %s · #%d", m.Label(), source.ID)
	if !tt.HasText(title) || !tt.HasText("第一行 第二行") || tt.HasText("取消引用") {
		t.Fatal("missing sent quote", a.err, tt.Texts())
	}
	if err := tt.Click(title); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.channels.highlightMsgID != source.ID {
		t.Fatal("quote did not jump to original")
	}
	hoverSource()
	if err := tt.Click(more); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(reply); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.hasChannelDraftMention(top.ID, m.ID) {
		t.Fatal("reply did not mention sender")
	}
}

func TestChannelSidebarContextMenu(t *testing.T) {
	for _, action := range []string{"编辑群聊", "删除群聊…"} {
		t.Run(action, func(t *testing.T) {
			a, ch, _, _ := policyTestApp(t, nil)
			st := a.channels
			h := daemonFor(t, a)
			other, err := h.store.CreateChannel(channels.Channel{ProjectKey: ch.ProjectKey, Name: "测试右键频道"})
			if err != nil {
				t.Fatal(err)
			}
			st.collapsedChannels[other.ID] = true
			a.selectTopic(ch.ID, ch.Topics[0].ID)
			a.switchMode(workspace.Channels)
			tt := ui.NewTester(a.View, 1400, 900)
			tt.Frame()
			if err := tt.RightClick(other.Name); err != nil {
				t.Fatal(err, tt.Texts())
			}
			if err := tt.ChooseMenuItem(action); err != nil {
				t.Fatal(err, tt.Menu())
			}
			tt.Advance(250 * time.Millisecond)
			if st.activeID != ch.ID || !st.collapsedChannels[other.ID] {
				t.Fatal("right click changed selection or expansion")
			}
			if action == "编辑群聊" {
				if !tt.HasText("编辑群聊设置") || st.chModalEditID != other.ID || st.chModalName != other.Name {
					t.Fatal("wrong editor", tt.Texts())
				}
			} else {
				if !tt.HasText("删除群聊") || st.confirmDeleteID != other.ID || st.confirmDeleteName != other.Name {
					t.Fatal("wrong delete confirmation", tt.Texts())
				}
				if err := tt.Click("取消"); err != nil {
					t.Fatal(err)
				}
				tt.Advance(250 * time.Millisecond)
				if _, err := h.store.GetChannel(other.ID); err != nil || st.confirmDeleteID != "" {
					t.Fatal("cancel did not preserve channel", err)
				}
			}
		})
	}
}

func TestChannelDispatchBadges(tst *testing.T) {
	for _, tc := range []struct{ action, mode, want string }{
		{"member_notify", "notify", t("仅通知 · 不唤醒", "Notification only · No wake-up")},
		{"member_ask", "followup", t("追加指令 · 忙时排队", "Follow-up · Queues if busy")},
		{"member_assign", "assign_review", t("派单 · 回复后自动验收", "Assignment · Review on reply")},
	} {
		_, badge, _, _ := channelStatusRowMeta(channels.Channel{}, channels.Message{WorkAction: tc.action, DispatchMode: tc.mode}, Palette{})
		if badge != tc.want {
			tst.Errorf("%s = %q", tc.mode, badge)
		}
	}
}
