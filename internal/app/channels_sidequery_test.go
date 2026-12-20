package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestChannelSideQueryDialogPreservesDraft(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	top := ch.Topics[0]
	draft := a.channels.draftPtr(top.ID)
	*draft = "主任务草稿"
	a.channels.draftMentions[top.ID] = []string{mac.ID}
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Button("open side").OnClick(func() { a.openChannelSideQuery(ch.ID, top.ID, mac.ID, "") })
			a.channelSideQueryModal()
		})
	}, 800, 600)
	tt.Frame()
	if err := tt.Click("open side"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("旁路提问", "Side question")) {
		tst.Fatalf("dialog not shown: %v", tt.Texts())
	}
	if err := tt.Click(t("查看进度", "Progress")); err != nil {
		tst.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if a.channels.sideDialog != nil && !a.channels.sideDialog.busy && strings.Contains(a.channels.sideDialog.result, "Mac") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if a.channels.sideDialog == nil || a.channels.sideDialog.busy || !strings.Contains(a.channels.sideDialog.result, "Mac") {
		tst.Fatalf("query result missing: %+v", a.channels.sideDialog)
	}
	if err := tt.Click(t("关闭", "Close")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.channels.sideDialog != nil || *draft != "主任务草稿" || !a.hasChannelDraftMention(top.ID, mac.ID) {
		tst.Fatalf("dialog or draft changed: %s", *draft)
	}
	messages, _ := a.channels.store.ListTopicMessages(top.ID, 0)
	if len(messages) != 0 {
		tst.Fatalf("side query created messages: %+v", messages)
	}
}
