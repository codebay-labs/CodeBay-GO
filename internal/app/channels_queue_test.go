package app

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestChannelMemberQueueComposerFlow(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	h := mountChannelsDaemon(tst, state, &stubChannelDriver{})

	ch, err := h.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "队列群"})
	if err != nil {
		tst.Fatal(err)
	}
	m, err := h.store.AddMember(channels.Member{
		ChannelID: ch.ID, Handle: "mac", DisplayName: "Mac",
		AgentKind: "claudeCode", WorkDir: root, Enabled: true,
	})
	if err != nil {
		tst.Fatal(err)
	}
	top, err := h.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "排队测试", Kind: channels.TopicFeature})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, top.ID)
	if _, err := h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "先跑起来", []string{m.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	state.switchMode(workspace.Channels)

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	if err := tt.Click("@Mac"); err != nil {
		tst.Fatalf("quick mention chip missing: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	if !state.hasChannelDraftMention(top.ID, m.ID) {
		tst.Fatal("clicking @Mac should select Mac as a draft mention")
	}
	tt.Type("补充要求")
	tt.Frame()
	waitForCondition(tst, tt, func() bool {
		return tt.HasText("等待发送") && tt.HasText("立即发送") && tt.HasText("目标成员执行中（1）")
	}, "busy composer controls")
	if err := tt.Click(t("等待发送", "Wait")); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	waitForCondition(tst, tt, func() bool {
		rt := h.hub.MemberStatus(ch.ID, top.ID, m.ID)
		return rt.Queued == 1 && len(rt.Queue) == 1 && rt.Queue[0].Text == "@Mac 补充要求"
	}, "wait-send queue")
	waitForCondition(tst, tt, func() bool { return tt.HasText("成员跟进队列 · 1 条待发送") }, "queue tray")

	// Cmd+Enter on a busy target interrupts and runs the new message first.
	if err := tt.Click("@Mac"); err != nil {
		tst.Fatalf("quick mention chip missing: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Type("马上处理")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	h.settle()
	waitForCondition(tst, tt, func() bool {
		rt := h.hub.MemberStatus(ch.ID, top.ID, m.ID)
		return rt.Queued == 2 && len(rt.Queue) == 2 &&
			rt.Queue[0].Text == "@Mac 马上处理" && rt.Queue[1].Text == "@Mac 补充要求"
	}, "immediate queue")
	if got := h.driver.Canceled(); len(got) != 1 {
		tst.Fatalf("canceled = %v, want immediate interrupt", got)
	}
	waitForCondition(tst, tt, func() bool { return tt.HasText("成员跟进队列 · 2 条待发送") }, "updated queue tray")

	// Queue-row cancel removes the promoted item from the wait list.
	if err := tt.Click(t("取消", "Cancel")); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	waitForCondition(tst, tt, func() bool {
		rt := h.hub.MemberStatus(ch.ID, top.ID, m.ID)
		return rt.Queued == 1 && len(rt.Queue) == 1 && rt.Queue[0].Text == "@Mac 补充要求"
	}, "queue after cancel")
	waitForCondition(tst, tt, func() bool { return tt.HasText("成员跟进队列 · 1 条待发送") }, "queue tray after cancel")
	if err := tt.Click("查看成员 Mac"); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { return tt.HasText("执行中 · 队列 1") }, "member detail live queue badge")
	if err := tt.Click("返回群聊"); err != nil {
		tst.Fatal(err)
	}
	waitForCondition(tst, tt, func() bool { return tt.HasText("成员跟进队列 · 1 条待发送") }, "back to group chat")
	// Promoting the remaining queued item interrupts the running turn again.
	if err := tt.Click(t("立即发送", "Send now")); err != nil {
		tst.Fatal(err)
	}
	h.settle()
	waitForCondition(tst, tt, func() bool { return len(h.driver.Canceled()) == 2 }, "promoted interrupt")
}
