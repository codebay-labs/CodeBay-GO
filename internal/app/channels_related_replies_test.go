package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelRelatedRepliesOnlyDirectKnownReferences(tst *testing.T) {
	ch := channels.Channel{ID: "group"}
	top := channels.Topic{ID: "parent", ChannelID: ch.ID}
	base := channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, Status: channels.MessageDone, TriggerID: 7}
	msg := func(id int64, act string) channels.Message {
		m := base
		m.ID = id
		m.WorkAction = act
		m.Text = "actual reply"
		return m
	}
	turns := []channels.WorkTurn{
		{ID: 10, Trigger: 7, Member: "dev", Status: channels.MessageDone, Summary: "historical reply"},
		{ID: 11, Trigger: 7, Member: "dev", Status: channels.MessageDone, Action: "task_complete"},
		{ID: 12, Trigger: 7, Member: "dev", Status: channels.MessageDone, Action: "artifact_publish"},
		{ID: 13, Trigger: 7, Member: "dev", Status: channels.MessageDone, Action: "channel_reply", Summary: "third"},
		{ID: 14, Trigger: 7, Member: "dev", Status: channels.MessageStreaming},
		{ID: 20, Trigger: 10, Member: "dev", Status: channels.MessageDone, Summary: "indirect"},
	}
	foreign := msg(19, "")
	foreign.TopicID = "other"
	quoted := msg(17, "")
	quoted.SenderType = channels.SenderUser
	quoted.SenderName = ""
	archived := msg(11, "")
	archived.Status = "archived"
	replies := buildChannelRelatedReplies(ch, top, turns, [][]channels.Message{{msg(10, ""), msg(15, "channel_reply"), msg(16, "task_update"), quoted, foreign, archived}, {msg(10, "")}}, map[int64]bool{13: true})
	got := replies[7]
	if len(got) != 3 || got[0].id != 10 || got[1].id != 15 || got[2].id != 17 || got[0].preview != "actual reply" {
		tst.Fatalf("historical direct projection was inaccurate: %+v", got)
	}
	if len(replies[10]) != 1 || replies[10][0].id != 20 {
		tst.Fatal("indirect reference was not preserved on its true parent")
	}
}

func TestDesktopHistoricalLinkedRepliesAndFirstThread(tst *testing.T) {
	a, ch, designer, dev := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "关联回复验证", Kind: channels.TopicFeature})
	if err != nil {
		tst.Fatal(err)
	}
	add := func(topic string, member channels.Member, text string, parent int64) channels.Message {
		tst.Helper()
		m, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderMember, SenderID: member.ID, SenderName: member.Label(), Text: text, Status: channels.MessageDone, TriggerID: parent, CreatedAt: time.Now()})
		if err != nil {
			tst.Fatal(err)
		}
		return m
	}
	root := add(top.ID, designer, "原稿有两个版本，欢迎反馈。", 0)
	first := add(top.ID, dev, "第一条明确关联", root.ID)
	add(top.ID, designer, "第二条明确关联", root.ID)
	add(top.ID, dev, "第三条明确关联", root.ID)
	for i := 0; i < 205; i++ {
		if _, err = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser, Text: fmt.Sprintf("后续独立对话 %d", i), Status: channels.MessageDone, CreatedAt: time.Now()}); err != nil {
			tst.Fatal(err)
		}
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	if _, ok := a.channels.latestMessage(top.ID, root.ID); ok {
		tst.Fatal("root must be outside latest page")
	}
	a.jumpToChannelMessage(top.ID, root.ID)
	waitForCondition(tst, tt, func() bool { return tt.HasText("3 条关联回复") && tt.HasText(root.Text) }, "historic relationship from workspace projection")
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err, tt.Texts())
		}
		tt.Advance(200 * time.Millisecond)
		tt.Frame()
	}
	capture := func(name string) {
		if dir := os.Getenv("CODEBAY_THREAD_CAPTURE"); dir != "" {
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
	capture("historic-related-count")
	click("3 条关联回复")
	capture("historic-linked-replies")
	if !tt.HasText(first.Text) || !tt.HasText("第三条明确关联") || !tt.HasText("开启独立话题串") {
		tst.Fatal("linked preview missing historical replies", tt.Texts())
	}
	threads, err := h.store.ListThreadSummaries(ch.ID)
	if err != nil || len(threads) != 0 {
		tst.Fatal("reading linked replies created a topic", threads, err)
	}
	click(fmt.Sprintf("定位回复 #%d", first.ID))
	waitForCondition(tst, tt, func() bool { return a.channels.highlightMsgID == first.ID && tt.HasText(first.Text) }, "jump to real linked message")
	a.jumpToChannelMessage(top.ID, root.ID)
	waitForCondition(tst, tt, func() bool { return a.channels.highlightMsgID == root.ID && tt.HasText("3 条关联回复") }, "locate source again")
	click("3 条关联回复")
	click("开启独立话题串")
	waitForCondition(tst, tt, func() bool { return a.channels.threadTopicID != "" && tt.HasText("独立上下文 · 0 条回复") }, "create true new empty thread")
	threadID := a.channels.threadTopicID
	threads, err = h.store.ListThreadSummaries(ch.ID)
	if err != nil || len(threads) != 1 || threads[root.ID].TopicID != threadID || threads[root.ID].ReplyCount != 0 {
		tst.Fatal("linked history must not be copied", threads, err)
	}
	add(threadID, dev, "真实串内回复", 0)
	a.refreshChannelsCache(ch.ID, threadID)
	waitForCondition(tst, tt, func() bool { return tt.HasText("1 条回复") && tt.HasText("真实串内回复") }, "real isolated reply count updated")
	capture("historic-created-thread")
}

func TestDesktopEmptyThreadEntryVisible(tst *testing.T) {
	a, ch, designer, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	root, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: designer.ID, SenderName: designer.Label(), Text: "新消息，还没有回复", Status: channels.MessageDone, CreatedAt: time.Now()})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	if !tt.HasText("串内回复") {
		tst.Fatal("entry must be visible without hover", tt.Texts())
	}
	if err := tt.Click("串内回复"); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	waitForCondition(tst, tt, func() bool { return a.channels.threadTopicID != "" && tt.HasText("独立上下文 · 0 条回复") }, "real first thread")
	sum, err := h.store.ListThreadSummaries(ch.ID)
	if err != nil || sum[root.ID].TopicID != a.channels.threadTopicID || sum[root.ID].ReplyCount != 0 {
		tst.Fatal(sum, err)
	}
}
