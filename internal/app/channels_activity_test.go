package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestChannelConversationActionScopes(tst *testing.T) {
	a := New()
	ch := channels.Channel{ID: "group", Name: "team", Topics: []channels.Topic{
		{ID: "main", IsMain: true}, {ID: "one", Title: "One"}, {ID: "two", Title: "Two"}, {ID: "thread", ParentMsgID: 21},
	}}
	st := &channelsState{loaded: true, activeID: ch.ID, list: []channels.Channel{ch}}
	a.channels = st
	actions := func(id string) map[string]func() {
		st.activeTopicID = id
		result := map[string]func(){}
		for _, item := range a.desktopConversationActions() {
			result[item.label] = item.run
		}
		return result
	}
	groupDelete := t("删除群聊…", "Delete group…")
	topicDelete := t("删除话题", "Delete topic")
	if actions("main")[groupDelete] == nil {
		tst.Fatal("missing group action")
	}
	for _, id := range []string{"one", "two"} {
		menu := actions(id)
		if menu[groupDelete] != nil || menu[t("置顶会话", "Pin conversation")] != nil || menu[topicDelete] == nil || menu[t("验收标准", "Acceptance")] == nil {
			tst.Fatal(id, menu)
		}
		menu[topicDelete]()
		if st.confirmDeleteTopicID != id || st.confirmDeleteID != "" {
			tst.Fatal("wrong deletion target", id)
		}
	}
	if menu := actions("thread"); menu[t("返回原消息", "Return to parent message")] == nil || menu[groupDelete] != nil || menu[topicDelete] != nil {
		tst.Fatal(menu)
	}
	st.list[0].Kind = channels.ChannelDM
	dm := actions("main")
	if dm[groupDelete] != nil || dm[t("删除私聊…", "Delete DM…")] == nil {
		tst.Fatal(dm)
	}
	dm[t("删除私聊…", "Delete DM…")]()
	if !st.confirmDeleteDM || st.confirmDeleteID != ch.ID {
		tst.Fatal("wrong DM target")
	}
}

func TestChannelDMClearCancelAndRetry(tst *testing.T) {
	a, group, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{Name: "Assistant", AgentKind: "claude", WorkDir: member.WorkDir})
	if err != nil {
		tst.Fatal(err)
	}
	a.openOrCreateDMWithProfile(prof)
	ch, top, ok := a.activeTopic()
	if !ok || !ch.IsDM() {
		tst.Fatal("missing DM")
	}
	for _, c := range []channels.Channel{ch, group} {
		main, _ := c.MainTopic()
		if _, err := h.store.AppendMessage(channels.Message{ChannelID: c.ID, TopicID: main.ID, SenderType: channels.SenderUser, SenderName: "User", Text: "hello", Status: channels.MessageDone, CreatedAt: time.Now()}); err != nil {
			tst.Fatal(err)
		}
	}
	tt := ui.NewTester(a.channelsModals, 1000, 740)
	tt.Frame()
	direct := t("不备份清空", "Clear without backup")
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err, tt.Texts())
		}
	}
	show := func() {
		a.openConfirmArchiveClear(ch, top)
		waitUntil(tst, tt, func() bool { return tt.HasText(direct) }, "DM confirmation")
	}
	show()
	click(t("取消", "Cancel"))
	waitUntil(tst, tt, func() bool { return a.channels.confirmClearTopicID == "" && !tt.HasText(direct) }, "cancel")
	if msgs, err := h.store.ListTopicMessages(top.ID, 0); err != nil || len(msgs) != 1 {
		tst.Fatal("cancel cleared messages", err)
	}
	show()
	a.daemonUnavailable = true
	click(direct)
	waitUntil(tst, tt, func() bool { return tt.HasText(errChannelDaemonUnavailable.Error()) }, "clear failure")
	if a.channels.confirmClearTopicID != top.ID {
		tst.Fatal("lost retry target")
	}
	a.daemonUnavailable = false
	click(direct)
	waitUntil(tst, tt, func() bool { return a.channels.confirmClearTopicID == "" && !a.channels.clearBusy }, "clear completion")
	if msgs, err := h.store.ListTopicMessages(top.ID, 0); err != nil || len(msgs) != 0 {
		tst.Fatal("DM not cleared", err)
	}
	if arcs, err := h.store.ListTopicArchives(ch.ID); err != nil || len(arcs) != 0 {
		tst.Fatal("unexpected archive", err)
	}
	main, _ := group.MainTopic()
	if msgs, err := h.store.ListTopicMessages(main.ID, 0); err != nil || len(msgs) != 1 {
		tst.Fatal("unrelated messages changed", err)
	}
}

func TestChannelActivityDockSources(tst *testing.T) {
	a, ch, member, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	if err := h.hub.PublishFile(top.ID, "report.txt", []byte("done")); err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: member.ID, SenderName: member.DisplayName, Status: channels.MessageDone, Tools: []channels.ToolSummary{{CallID: "channel-input:8", Kind: "channel_question", Name: "Select", Status: "answered", Output: "B"}}}); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	a.refreshChannelsCache(ch.ID, top.ID)
	a.openTopicActivity(top.ID)
	if !a.channels.dock.workOpen || a.dockCollapsed || len(a.channels.dock.artifacts) == 0 {
		tst.Fatal("activity data missing", a.err)
	}
	tt := ui.NewTester(a.channelsDock, 420, 1300)
	tt.Frame()
	for _, label := range []string{t("本话题活动", "Topic activity"), t("提问", "Question"), t("成果来源", "Deliverable sources"), t("任务记录", "Task history")} {
		if !tt.HasText(label) {
			tst.Fatal(label, tt.Texts())
		}
	}
	if err := tt.Click(t("返回详情", "Back to details")); err != nil {
		tst.Fatal(err)
	}
	waitUntil(tst, tt, func() bool { return !a.channels.dock.workOpen }, "activity closed")
}
