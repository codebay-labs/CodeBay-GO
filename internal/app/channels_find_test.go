package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelFindOverlayShortcutSearchAndNavigation(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	now := time.Now().Add(-10 * time.Minute)

	mBody, err := h.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: "请排查 AlphaToken 超时问题", Status: channels.MessageDone, CreatedAt: now,
	})
	if err != nil {
		tst.Fatal(err)
	}
	if _, err := h.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: mac.ID, SenderName: mac.Label(),
		Text: "普通回复，不含关键字", Status: channels.MessageDone, CreatedAt: now.Add(time.Minute),
	}); err != nil {
		tst.Fatal(err)
	}
	mTool, err := h.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: mac.ID, SenderName: mac.Label(),
		Text:   "日志已检查完毕",
		Tools:  []channels.ToolSummary{{Name: "bash", Command: "rg token", Output: "found alphatoken in handler.go"}},
		Status: channels.MessageDone, CreatedAt: now.Add(2 * time.Minute),
	})
	if err != nil {
		tst.Fatal(err)
	}

	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = false
	h.refreshChannelsCache(ch.ID, top.ID)

	tt := ui.NewTester(a.View, 1280, 860)
	tt.Frame()

	// Press Cmd+F to open the floating find box in the top-right corner of the message area.
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if !a.channels.findOpen {
		tst.Fatalf("expected Cmd+F to open channel find bar")
	}
	inRect, ok := tt.Find(t("搜索当前话题内容", "Search in this topic"))
	if !ok {
		tst.Fatalf("find input not rendered; texts = %v", tt.Texts())
	}
	if inRect.Y > 140 || inRect.X < 450 {
		tst.Fatalf("expected find input at top-right of timeline, got rect=%+v", inRect)
	}

	// Search for a keyword present in both mBody (text) and mTool (collapsed tool output).
	tt.Type("AlphaToken")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("2/2") {
		tst.Fatalf("expected '2/2' matches counter; texts = %v", tt.Texts())
	}
	if a.channels.highlightMsgID != mTool.ID {
		tst.Fatalf("expected newest match #%d highlighted, got #%d", mTool.ID, a.channels.highlightMsgID)
	}
	if !a.channels.expandedTools[mTool.ID] {
		tst.Fatalf("expected tool-only match #%d to auto-expand its tool group", mTool.ID)
	}

	// Navigate to previous match (1/2 -> mBody).
	if err := tt.Click(t("上一处", "Previous match")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("1/2") || a.channels.highlightMsgID != mBody.ID {
		tst.Fatalf("expected '1/2' and highlight #%d, got highlight=#%d texts=%v", mBody.ID, a.channels.highlightMsgID, tt.Texts())
	}

	// Navigate to next match wraps back to 2/2 -> mTool.
	if err := tt.Click(t("下一处", "Next match")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("2/2") || a.channels.highlightMsgID != mTool.ID {
		tst.Fatalf("expected '2/2' and highlight #%d, got highlight=#%d texts=%v", mTool.ID, a.channels.highlightMsgID, tt.Texts())
	}

	// Non-matching query clears highlight and shows No matches.
	a.channels.findQuery = "NoSuchKeywordXYZ"
	a.onChannelFindQueryChanged(top.ID, "NoSuchKeywordXYZ")
	tt.Frame()
	if !tt.HasText(t("无匹配", "No matches")) || a.channels.highlightMsgID != 0 {
		tst.Fatalf("expected no matches and cleared highlight, got #%d texts=%v", a.channels.highlightMsgID, tt.Texts())
	}

	// Close button closes overlay and clears state.
	if err := tt.Click(t("关闭搜索", "Close find")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.channels.findOpen || a.channels.highlightMsgID != 0 {
		tst.Fatalf("expected close button to dismiss find overlay")
	}

	// Top-bar search toggle button opens it again, and Escape closes it.
	if err := tt.Click(t("搜索当前话题 (⌘F)", "Search in topic (⌘F)")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !a.channels.findOpen {
		tst.Fatalf("expected top-bar search button to open find bar")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.channels.findOpen {
		tst.Fatalf("expected Escape to close find bar")
	}
}

func TestChannelFindLoadsOlderHistoryPage(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	base := time.Now().Add(-10 * time.Hour)

	oldMsg, err := h.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
		Text: "古老的历史线索 DeepArchiveNeedle", Status: channels.MessageDone, CreatedAt: base,
	})
	if err != nil {
		tst.Fatal(err)
	}
	for i := 0; i < channelPageSize+5; i++ {
		if _, err := h.store.AppendMessage(channels.Message{
			ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderUser,
			Text: fmt.Sprintf("填充消息 %d", i), Status: channels.MessageDone, CreatedAt: base.Add(time.Duration(i+1) * time.Minute),
		}); err != nil {
			tst.Fatal(err)
		}
	}

	h.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	h.refreshChannelsCache(ch.ID, top.ID)
	if !a.channels.older[top.ID] {
		tst.Fatalf("expected topic to report older messages")
	}

	a.openChannelFind()
	a.onChannelFindQueryChanged(top.ID, "DeepArchiveNeedle")

	if a.channels.highlightMsgID != oldMsg.ID {
		tst.Fatalf("expected highlight #%d, got #%d", oldMsg.ID, a.channels.highlightMsgID)
	}
	if a.channels.history.topic != top.ID {
		tst.Fatalf("expected older history page to be loaded for topic %s", top.ID)
	}
}
