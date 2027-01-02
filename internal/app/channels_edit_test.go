package app

import (
	"encoding/base64"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/egoist/mygo/transfer"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelEditAndRerun(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	st := a.channels
	drv := h.driver
	topic := ch.Topics[0].ID
	original := "@Mac 检查旧版"
	edited := "@Mac 检查新版"
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderUser, Text: original})
	if err != nil {
		tst.Fatal(err)
	}
	_, err = h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderMember, SenderID: mac.ID, SenderKind: mac.AgentKind, Text: "旧回答"})
	if err != nil {
		tst.Fatal(err)
	}
	*st.draftPtr(topic) = "未发送的草稿"
	h.selectTopic(ch.ID, topic)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if label == fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID) {
			if err := tt.Hover(msg.Text); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
		}
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
	}
	label := fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID)
	click(label)
	click(t("取消", "Cancel"))
	if len(drv.Turns()) != 0 || !tt.HasText("旧回答") {
		tst.Fatal("cancel changed history")
	}
	click(label)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(edited)
	tt.Frame()
	click(t("保存并重新运行", "Save and rerun"))
	if len(drv.Turns()) != 0 || !tt.HasText("旧回答") {
		tst.Fatal("deleted without confirmation")
	}
	click(t("确认重新运行", "Confirm rerun"))
	waitUntil(tst, tt, func() bool {
		turns := drv.Turns()
		return len(turns) == 1 && !tt.HasText("旧回答") && tt.HasText("检查新版")
	}, "edit and rerun")
	turns := drv.Turns()
	if turns[0].Member.ID != mac.ID || !turns[0].ResetSession || *st.draftPtr(topic) != "未发送的草稿" {
		tst.Fatalf("bad edit result: %s %v", a.err, tt.Texts())
	}
}

func TestChannelEditMentionsAndImages(tst *testing.T) {
	a, ch, vm, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	st := a.channels
	drv := h.driver
	topic := ch.Topics[0].ID
	old := makeTestPNGBase64(tst, 20, 22, color.RGBA{R: 200, A: 255})
	replacement := makeTestPNGBase64(tst, 20, 22, color.RGBA{B: 200, A: 255})
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderUser, Text: "@Mac 检查", Images: []acp.Image{{MimeType: "image/png", Data: old}}})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, topic)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if label == fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID) {
			if err := tt.Hover(msg.Text); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
		}
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
	}
	click(fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID))
	click(t("移除图片", "Remove image"))
	click(t("提及成员", "Mention member"))
	click("@" + mac.Label())
	if strings.Contains(st.edit.request.Text, "@Mac") {
		tst.Fatal("picker did not remove member")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("@dev")
	tt.Frame()
	tt.Key(0, ui.KeyTab)
	tt.Type("看图")
	tt.Frame()
	if !strings.Contains(st.edit.request.Text, "@"+vm.Label()) {
		tst.Fatal("completion failed", st.edit.request.Text)
	}
	png, _ := base64.StdEncoding.DecodeString(replacement)
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, png))))
	tt.Key(ui.Cmd, ui.KeyV)
	waitUntil(tst, tt, func() bool { return tt.HasText(t("粘贴的图片", "Pasted image")) }, "edit image paste")
	click(t("保存并重新运行", "Save and rerun"))
	click(t("返回编辑", "Back to edit"))
	click(t("保存并重新运行", "Save and rerun"))
	click(t("确认重新运行", "Confirm rerun"))
	waitUntil(tst, tt, func() bool {
		return len(drv.Turns()) == 1 && st.edit == nil
	}, "edit mentions and images rerun")
	got, err := h.store.TopicMessage(topic, msg.ID)
	turns := drv.Turns()
	if err != nil || len(turns) != 1 || turns[0].Member.ID != vm.ID || len(got.Images) != 1 || got.Images[0].Data == old || len(st.draftImages[topic]) != 0 || *st.draftPtr(topic) != "" {
		tst.Fatal("wrong edited images or recipient", err, got.Text, len(got.Images))
	}
}

func TestChannelEditImageOnlyRefreshAndEmptyDisabled(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	st := a.channels
	drv := h.driver
	topic := ch.Topics[0].ID
	old := makeTestPNGBase64(tst, 20, 22, color.RGBA{R: 200, A: 255})
	replacement := makeTestPNGBase64(tst, 20, 22, color.RGBA{G: 200, A: 255})
	msg, err := h.store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: topic, SenderType: channels.SenderUser, Text: "@Mac 看图", Images: []acp.Image{{MimeType: "image/png", Data: old}}})
	if err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, topic)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if label == fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID) {
			if err := tt.Hover(msg.Text); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if err := tt.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), msg.ID)); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
		}
		if err := tt.Click(label); err != nil {
			tst.Fatal(err)
		}
		tt.Advance(250 * time.Millisecond)
	}
	editLabel := fmt.Sprintf(t("编辑消息 #%d", "Edit message #%d"), msg.ID)
	saveLabel := t("保存并重新运行", "Save and rerun")

	// Clear both text and image: save button must stay disabled.
	click(editLabel)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	tt.Frame()
	click(t("移除图片", "Remove image"))
	tt.Frame()
	if strings.TrimSpace(st.edit.request.Text) != "" || len(st.edit.images) != 0 {
		tst.Fatalf("expected empty edit before save check, got text=%q images=%d", st.edit.request.Text, len(st.edit.images))
	}
	click(saveLabel)
	if st.edit == nil || st.edit.confirm {
		tst.Fatal("empty edit should keep save button disabled")
	}

	// Replace image only with original text.
	click(t("取消", "Cancel"))
	click(editLabel)
	click(t("移除图片", "Remove image"))
	if err := tt.Click(t("输入消息，输入 @ 选择成员…", "Message, @ to mention…")); err != nil {
		// Text is non-empty, click the text itself to restore focus before pasting.
		if err2 := tt.Click(st.edit.request.Text); err2 != nil {
			tst.Fatalf("could not focus edit input: %v / %v", err, err2)
		}
	}
	tt.Frame()
	png, _ := base64.StdEncoding.DecodeString(replacement)
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, png))))
	tt.Key(ui.Cmd, ui.KeyV)
	waitUntil(tst, tt, func() bool { return tt.HasText(t("粘贴的图片", "Pasted image")) }, "replacement image paste")
	click(saveLabel)
	if st.edit == nil || !st.edit.confirm {
		tst.Fatal("edit with text and pasted image should enable save")
	}
	oldSig := st.rowListEntries[len(st.rowListEntries)-1].imagesSig
	click(t("确认重新运行", "Confirm rerun"))
	waitUntil(tst, tt, func() bool {
		return len(st.rowListEntries) > 0 && st.rowListEntries[len(st.rowListEntries)-1].imagesSig != oldSig
	}, "timeline image signature update after image-only edit")
	turns := drv.Turns()
	got, err := h.store.TopicMessage(topic, msg.ID)
	if err != nil || len(turns) != 1 || turns[0].Member.ID != mac.ID || len(got.Images) != 1 || got.Images[0].Data == old {
		tst.Fatalf("image-only edit failed: err=%v turns=%d imgs=%d", err, len(turns), len(got.Images))
	}
}

func TestChannelMessageFooterKnowledgeAction(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	topic := ch.Topics[0].ID
	done, err := h.store.AppendMessage(channels.Message{
		ChannelID:    ch.ID,
		TopicID:      topic,
		SenderType:   channels.SenderMember,
		SenderID:     mac.ID,
		SenderName:   mac.Label(),
		SenderHandle: mac.Handle,
		SenderKind:   mac.AgentKind,
		Status:       channels.MessageDone,
		Text:         "日志无异常。",
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.AppendMessage(channels.Message{
		ChannelID:    ch.ID,
		TopicID:      topic,
		SenderType:   channels.SenderMember,
		SenderID:     mac.ID,
		SenderName:   mac.Label(),
		SenderHandle: mac.Handle,
		SenderKind:   mac.AgentKind,
		Status:       channels.MessageCancelled,
		Text:         "中断前的部分输出",
	}); err != nil {
		tst.Fatal(err)
	}
	h.selectTopic(ch.ID, topic)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	tt.Frame()
	if tt.HasText(t("保存到群聊知识库", "Save to group knowledge")) {
		tst.Fatal("knowledge action should not appear in the normal footer")
	}
	if err := tt.Hover("日志无异常。"); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(fmt.Sprintf(t("消息操作 #%d", "Message actions #%d"), done.ID)); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{t("保存到群聊知识库", "Save to group knowledge"), t("引用", "Quote"), t("复制", "Copy")} {
		if !tt.HasText(label) {
			tst.Fatalf("missing message action %s: %v", label, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	resendRect, ok := tt.Find(t("重新发送", "Resend"))
	if !ok || resendRect.H != 24 {
		tst.Fatalf("interrupted response recovery missing: %v %v", ok, resendRect)
	}
}
