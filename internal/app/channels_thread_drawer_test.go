package app

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestDesktopOrdinaryTopicThreadIsolated(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, ch, designer, dev := policyTestApp(tst, nil)
			h := daemonFor(tst, a)
			top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "搜索体验优化", Kind: channels.TopicFeature})
			if err != nil {
				tst.Fatal(err)
			}
			appendMsg := func(topic string, typ channels.SenderType, mem channels.Member, text string) channels.Message {
				tst.Helper()
				m, e := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: typ, SenderID: mem.ID, SenderName: mem.Label(), Text: text, Status: channels.MessageDone, CreatedAt: time.Now()})
				if e != nil {
					tst.Fatal(e)
				}
				return m
			}
			appendMsg(top.ID, channels.SenderUser, channels.Member{}, "搜索无结果时能不能给用户下一步？")
			root := appendMsg(top.ID, channels.SenderMember, designer, "我做了两个版本。A 保留简短提示，B 可以直接修改关键词。")
			appendMsg(top.ID, channels.SenderMember, dev, "两份方案都可以实现。")
			h.selectTopic(ch.ID, top.ID)
			a.switchMode(workspace.Channels)
			a.dockCollapsed = true
			a.dockWidth = 400
			a.dockSt().widthRestored = true
			a.palette = PaletteFor("", dark)
			a.appearance = themeLabel(dark)
			tt := ui.NewTester(a.View, 1440, 840)
			tt.SetDark(dark)
			tt.Frame()
			click := func(label string) {
				tst.Helper()
				if e := tt.Click(label); e != nil {
					tst.Fatal(e, tt.Texts())
				}
				tt.Frame()
				tt.Advance(250 * time.Millisecond)
				tt.Frame()
			}
			if e := tt.Hover(root.Text); e != nil {
				tst.Fatal(e)
			}
			tt.Frame()
			click(t("开启话题", "Start thread"))
			waitForCondition(tst, tt, func() bool { return a.channels.threadTopicID != "" && tt.HasText(t("话题串", "Thread")) }, "open thread from ordinary topic")
			threadID := a.channels.threadTopicID
			thread, err := h.store.GetTopic(threadID)
			if err != nil || thread.ParentMsgID != root.ID || a.channels.activeTopicID != top.ID {
				tst.Fatal("not isolated", thread, err)
			}
			if !tt.HasText(root.Text) || !tt.HasText(t("仅发送到此串", "Send only to this thread")) {
				tst.Fatal(tt.Texts())
			}
			m1 := appendMsg(threadID, channels.SenderMember, dev, "点击修改以后，要全选关键词吗？")
			appendMsg(threadID, channels.SenderUser, channels.Member{}, "如果只改一个字，保留原文。")
			appendMsg(threadID, channels.SenderMember, designer, "同意，把光标放在末尾就好。")
			a.refreshChannelsCache(ch.ID, threadID)
			waitForCondition(tst, tt, func() bool {
				return tt.HasText(t("3 条回复", "3 replies")) && tt.HasText("同意，把光标放在末尾就好。")
			}, "real count and replies")
			capture := func(name string) {
				if dir := os.Getenv("CODEBAY_THREAD_CAPTURE"); dir != "" {
					f, e := os.Create(filepath.Join(dir, name+"-"+themeLabel(dark)+".png"))
					if e != nil {
						tst.Fatal(e)
					}
					if e = png.Encode(f, tt.Image()); e != nil {
						f.Close()
						tst.Fatal(e)
					}
					f.Close()
				}
			}
			if got := countText(tt, thread.Title); got != 0 && thread.Title != root.Text {
				tst.Fatal("message thread polluted the recent sidebar", thread.Title, tt.Texts())
			}
			capture("thread-open")
			*a.channels.draftPtr(top.ID) = "主会话草稿"
			*a.channels.draftPtr(threadID) = "仅在串内补充反馈"
			a.channels.history = channelHistory{topic: top.ID, page: []channels.Message{root}, older: true}
			a.syncChannelTimeline()
			tt.Frame()
			click(t("关闭话题抽屉", "Close thread drawer"))
			if a.channels.threadTopicID != "" || !a.dockCollapsed || a.channels.activeTopicID != top.ID || a.channels.history.topic != top.ID {
				tst.Fatal("close lost parent")
			}
			if _, err := h.hub.SendUserReply(context.Background(), ch.ID, threadID, "关闭后新增的串内回复", nil, nil, false, 0); err != nil {
				tst.Fatal(err)
			}
			waitForCondition(tst, tt, func() bool { return tt.HasText(t("4 条回复", "4 replies")) }, "closed thread count updated by hub event")
			click(t("4 条回复", "4 replies"))
			if a.channels.threadTopicID != threadID || *a.channels.draftPtr(threadID) != "仅在串内补充反馈" {
				tst.Fatal("reopen lost draft")
			}
			// Load an older page using the real topic paging path, independent of main.
			a.channels.history = channelHistory{topic: top.ID, page: []channels.Message{root}, older: true}
			a.pageThreadHistory(threadID, m1.ID, false, a.scrollState("ch-thread-scroll:"+threadID))
			tt.Frame()
			if a.channels.threadHistory.topic != threadID || a.channels.history.topic != top.ID || !tt.HasText(m1.Text) {
				tst.Fatal("thread paging damaged parent")
			}
			click(t("回到最新回复", "Latest replies"))
			click(t("发送话题回复", "Send thread reply"))
			waitUntil(tst, tt, func() bool { return a.channels.sendPending[threadID] == nil }, "side reply confirmed")
			latest, e := h.store.ListTopicMessages(threadID, 20)
			if e != nil {
				tst.Fatal(e)
			}
			found := false
			for _, m := range latest {
				if m.Text == "仅在串内补充反馈" {
					found = true
				}
			}
			if !found || *a.channels.draftPtr(top.ID) != "主会话草稿" || a.channels.history.topic != top.ID {
				tst.Fatal("side reply leaked or reset parent draft/history", latest)
			}
			// Real deliverables scope follows the independent thread, not its parent.
			if e = h.hub.PublishFile(threadID, "thread-notes.md", []byte("reviewed")); e != nil {
				tst.Fatal(e)
			}
			a.refreshChannelsCache(ch.ID, threadID)
			click(t("阶段成果", "Deliverables"))
			waitForCondition(tst, tt, func() bool {
				d := a.channels.dock.deliverables
				return d != nil && d.selected && d.topicID == threadID && !d.loading && strings.Contains(strings.Join(tt.Texts(), "|"), "thread-notes.md")
			}, "thread deliverables")
			capture("thread-results")
			click(t("话题消息", "Thread messages"))
			waitForCondition(tst, tt, func() bool { return tt.HasText("仅在串内补充反馈") }, "return to thread messages")
			click(t("在主区展开话题", "Open thread in main pane"))
			if a.channels.activeTopicID != threadID || a.channels.threadTopicID != "" {
				tst.Fatal("expand did not navigate")
			}
			click(t("返回原消息", "Return to parent message"))
			if a.channels.activeTopicID != top.ID || a.channels.highlightMsgID != root.ID {
				tst.Fatal("expanded thread did not return to exact parent message", a.channels.activeTopicID, a.channels.highlightMsgID)
			}
		})
	}
}

func TestMessageThreadEligibility(tst *testing.T) {
	ch := channels.Channel{ID: "group", Topics: []channels.Topic{{ID: "main", IsMain: true}, {ID: "feature", Kind: channels.TopicFeature}, {ID: "thread", ParentMsgID: 7}}}
	msg := channels.Message{ID: 9, ChannelID: ch.ID, TopicID: "feature", SenderType: channels.SenderMember, Status: channels.MessageDone}
	if !canOpenMessageThread(ch, msg) {
		tst.Fatal("ordinary group topic rejected")
	}
	msg.TopicID = "thread"
	if canOpenMessageThread(ch, msg) {
		tst.Fatal("nested thread exposed")
	}
	msg.TopicID = "feature"
	msg.ChannelID = "other"
	if canOpenMessageThread(ch, msg) {
		tst.Fatal("foreign message exposed")
	}
}
