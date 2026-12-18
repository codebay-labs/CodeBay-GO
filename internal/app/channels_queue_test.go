package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestChannelMemberQueueComposerFlow(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { state.closeChannels() })

	drv := &stubChannelDriver{}
	state.channels.hub = channels.NewHub(state.channels.store, drv, func(chID, topicID string) {
		state.post(func() { state.refreshChannelsCache(chID, topicID) })
	})
	ch, err := state.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "队列群"})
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
	top, err := state.channels.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "排队测试", Kind: channels.TopicFeature})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := state.channels.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "先跑起来", []string{m.ID}, nil); err != nil {
		tst.Fatal(err)
	}
	state.selectTopic(ch.ID, top.ID)
	state.switchMode(workspace.Channels)

	tt := ui.NewTester(state.View, 1400, 860)
	tt.Frame()
	tt.Frame()

	if err := tt.Click("查看成员 Mac"); err != nil {
		tst.Fatalf("member row missing: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click(t("发消息", "Message")); err != nil {
		tst.Fatalf("member message action missing: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	if state.channels.memModalOpen || state.channels.dock.memberID != "" {
		tst.Fatal("messaging a member should return to the roster")
	}
	tt.Type("补充要求")
	tt.Frame()
	if !tt.HasText("等待发送") || !tt.HasText("立即发送") || !tt.HasText("目标成员执行中（1）") {
		tst.Fatalf("busy composer controls missing; texts = %v", tt.Texts())
	}
	if err := tt.Click(t("等待发送", "Wait")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	rt := state.channels.hub.MemberStatus(ch.ID, top.ID, m.ID)
	if rt.Queued != 1 || len(rt.Queue) != 1 || rt.Queue[0].Text != "补充要求" {
		tst.Fatalf("wait-send queue = %+v, want 补充要求", rt)
	}
	if !tt.HasText("成员跟进队列 · 1 条待发送") {
		tst.Fatalf("queue tray missing; texts = %v", tt.Texts())
	}

	// Cmd+Enter on a busy target interrupts and runs the new message first.
	if err := tt.Click("查看成员 Mac"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(t("发消息", "Message")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	tt.Type("马上处理")
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	rt = state.channels.hub.MemberStatus(ch.ID, top.ID, m.ID)
	if rt.Queued != 2 || rt.Queue[0].Text != "马上处理" || rt.Queue[1].Text != "补充要求" {
		tst.Fatalf("immediate queue = %+v", rt.Queue)
	}
	if len(drv.canceled) != 1 {
		tst.Fatalf("canceled = %v, want immediate interrupt", drv.canceled)
	}
	if !tt.HasText("成员跟进队列 · 2 条待发送") {
		tst.Fatalf("updated queue tray missing; texts = %v", tt.Texts())
	}

	// Queue-row cancel removes the promoted item from the wait list.
	if err := tt.Click(t("取消", "Cancel")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	rt = state.channels.hub.MemberStatus(ch.ID, top.ID, m.ID)
	if rt.Queued != 1 || rt.Queue[0].Text != "补充要求" {
		tst.Fatalf("queue after cancel = %+v", rt.Queue)
	}
	if err := tt.Click("查看成员 Mac"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("运行中 · 队列 1") {
		tst.Fatalf("member detail missing live queue badge; texts = %v", tt.Texts())
	}
	if err := tt.Click("返回频道"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	// Promoting the remaining queued item interrupts the running turn again.
	if err := tt.Click(t("立即发送", "Send now")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if len(drv.canceled) != 2 {
		tst.Fatalf("canceled = %v, want promoted interrupt", drv.canceled)
	}
}
