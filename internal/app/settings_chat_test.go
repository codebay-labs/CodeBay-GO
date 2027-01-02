package app

import (
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/egoist/mygo/ui"
)

func TestSettingsChatLivePreview(tst *testing.T) {
	settingsTestHome(tst)
	state := New()
	state.settingsPage = settingsPageIndex("chat")
	tt := ui.NewTester(state.settingsWindowView, 1050, 940)
	tt.Frame()
	if !tt.HasText("10:24") || !state.chatAppearance().avatars || state.chatAppearance().open {
		tst.Fatalf("unexpected defaults: %v", tt.Texts())
	}
	captureSoft9ReviewTest(tst, tt, "soft9-review-chat-preferences-default")
	for _, labels := range [][2]string{{"开放阅读", "Open reading"}, {"显示头像", "Show avatars"}, {"显示时间", "Show timestamps"}} {
		if err := tt.Click(t(labels[0], labels[1])); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	captureSoft9ReviewTest(tst, tt, "soft9-review-chat-preferences")
	appearance := state.chatAppearance()
	if tt.HasText("10:24") || !appearance.open || appearance.avatars || appearance.time {
		tst.Fatalf("preview not updated: %+v, %v", appearance, tt.Texts())
	}
	reopened := New()
	reopened.settingsLoadOnce()
	if reopened.chatAppearance() != appearance {
		tst.Fatalf("lost chat preferences: %+v", reopened.chatAppearance())
	}
}

func TestChatPreferenceBehavior(tst *testing.T) {
	state := &App{channels: &channelsState{}}
	enter := ui.TextKey{Key: ui.KeyEnter}
	cmd := ui.TextKey{Key: ui.KeyEnter, Mods: ui.Cmd}
	if send, now := state.chatSendKey(enter); !send || now {
		tst.Fatal("Enter must queue by default")
	}
	if send, now := state.chatSendKey(cmd); !send || !now {
		tst.Fatal("existing send-now shortcut changed")
	}
	v := map[string]any{"modifierToSend": true, "chatFontSize": 18, "expandChatTools": true, "compactConversations": true, "showCollaborationSummary": true}
	state.settingsValues = map[string]any{"ui": v}
	if send, _ := state.chatSendKey(enter); send {
		tst.Fatal("Enter must insert a newline")
	}
	for _, key := range []ui.TextKey{cmd, {Key: ui.KeyEnter, Mods: ui.Ctrl}} {
		if send, now := state.chatSendKey(key); !send || now {
			tst.Fatal("modified send must queue without interrupting a busy member")
		}
	}
	if state.conversationHeight(true) >= 50 || state.conversationHeight(false) >= 36 {
		tst.Fatal("compact list ignored")
	}
	state.channels.expandedTools = map[int64]bool{1: false}
	if state.chatToolsExpanded(1) || !state.chatToolsExpanded(2) {
		tst.Fatal("manual disclosure must override global preference")
	}
	ch := channels.Channel{ID: "group"}
	top := channels.Topic{ID: "topic"}
	if size := state.channelMarkdownOptions(ch, top, 2).Theme.FontSize; size != 18 {
		tst.Fatalf("font size %g", size)
	}
	state.channels.dock.topicID = top.ID
	state.channels.dock.work.Turns = []channels.WorkTurn{{ID: 2, Root: 1, Author: "A", Status: channels.MessageDone}, {ID: 3, Root: 1, Author: "B", Status: channels.MessageStreaming}}
	if summary := state.chatTaskSummaries(ch, top)[1]; !strings.Contains(summary, "A, B") {
		tst.Fatalf("missing task participants: %q", summary)
	}
	v["showCollaborationSummary"] = false
	if len(state.chatTaskSummaries(ch, top)) != 0 {
		tst.Fatal("summary should be hidden")
	}
}

func TestSettingsNotificationCategoryPreferences(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.settingsPage = settingsPageIndex("notifications")
	tt := ui.NewTester(a.settingsWindowView, 1050, 940)
	tt.Frame()
	for _, kind := range []noticeKind{noticeInput, noticeDone, noticeFailure, noticeMesh, noticeQuota} {
		if !a.reminderEnabled(kind) {
			tst.Fatalf("default disabled notification kind %s", kind)
		}
	}
	if err := tt.Click(t("失败与异常", "Failures and errors")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.reminderEnabled(noticeFailure) || !a.reminderEnabled(noticeInput) {
		tst.Fatal("category muting must be independent")
	}
	if err := tt.Click(t("免打扰", "Do not disturb")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	for _, kind := range []noticeKind{noticeInput, noticeDone, noticeFailure, noticeMesh, noticeQuota} {
		if a.reminderEnabled(kind) {
			tst.Fatalf("DND allowed notification %s", kind)
		}
	}
	if err := tt.Click(t("免打扰", "Do not disturb")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.reminderEnabled(noticeFailure) || !a.reminderEnabled(noticeQuota) {
		tst.Fatal("leaving DND must preserve individual choices")
	}
	reopened := New()
	reopened.settingsLoadOnce()
	if reopened.reminderEnabled(noticeFailure) || !reopened.reminderEnabled(noticeQuota) {
		tst.Fatal("notification choices not persisted")
	}
}

func TestChatTopicRowLivePreview(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	top := ch.Topics[0]
	a.channels.topicPreviews = map[string]channels.TopicPreview{top.ID: {ID: 1, Text: "Latest topic message for preview", CreatedAt: 123456}}
	tt := ui.NewTester(func() {
		channelRegion(a, func() bool { return settingsBool(a.settingsValues, false, "ui", "conversationPreviews") }, func() { a.channelIMTopicRow(ch, top) })
	}, 350, 150)
	tt.Frame()
	if tt.HasText("Latest topic message for preview") {
		tst.Fatal("preview should be opt-in")
	}
	a.settingsValues = map[string]any{"ui": map[string]any{"conversationPreviews": true}}
	a.notifyChannelsUI()
	tt.Frame()
	if !tt.HasText("Latest topic message for preview") {
		tst.Fatalf("latest topic content missing, %v", tt.Texts())
	}
}

func TestSettingsChatPreferencesOnlyOnChatPage(tst *testing.T) {
	settingsTestHome(tst)
	a := New()
	a.setSettingsValues(map[string]any{})
	tt := ui.NewTester(a.settingsWindowView, 1060, 940)
	labels := []string{t("列表密度", "List density"), t("消息字号", "Message text size"), t("消息呈现", "Message style")}
	for _, key := range []string{"general", "chat"} {
		a.navigateSettingsPage(settingsPageIndex(key))
		tt.Frame()
		for _, label := range labels {
			count := 0
			for _, shown := range tt.Texts() {
				if shown == label {
					count++
				}
			}
			if key == "chat" && count != 1 || key == "general" && count != 0 {
				tst.Fatalf("%s: %q shown %d times", key, label, count)
			}
			results := settingsSearchResults(label)
			if len(results) != 1 || results[0].page != settingsPageIndex("chat") {
				tst.Fatalf("search misroutes %s: %+v", label, results)
			}
		}
	}
	for _, label := range []string{t("群聊图标", "group icon"), t("状态栏", "status bar"), t("消息底栏样式", "message footer style")} {
		if len(settingsSearchResults(label)) > 0 {
			tst.Fatalf("obsolete setting still searchable: %s", label)
		}
	}
}
