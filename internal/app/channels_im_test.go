package app

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestChannelIMSidebarFilterAndDMFromProfile(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "SoloBot",
		AgentKind: "claude",
		WorkDir:   member.WorkDir,
	})
	if err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	if !tt.HasText("Crew") {
		tst.Fatal("missing Crew mode")
	}
	chooseDesktopManagement(tst, tt, t("机器人档案", "Bot directory"))
	tt.Frame()
	if !a.channels.profilesModalOpen || !tt.HasText("SoloBot") {
		tst.Fatalf("expected bot directory modal with SoloBot; open=%v texts=%v", a.channels.profilesModalOpen, tt.Texts())
	}

	// Open 1v1 DM directly with SoloBot profile.
	a.openOrCreateDMWithProfile(prof)
	tt.Frame()
	dmCh, _, ok := a.activeTopic()
	if !ok || !dmCh.IsDM() || dmCh.DMProfileID != prof.ID {
		tst.Fatalf("expected active DM channel for SoloBot, got ok=%v dm=%+v", ok, dmCh)
	}
	if !tt.HasText(t("机器人信息", "Bot info")) {
		tst.Fatalf("expected clean DM right dock header; texts=%v", tt.Texts())
	}
	if tt.HasText(t("快捷提及", "Mention")) {
		tst.Fatalf("DM composer should hide @ quick-mention strip")
	}

	// Sidebar filter pills filter groups vs DMs.
	if err := tt.Click(t("私聊", "DMs")); err != nil {
		tst.Fatalf("click DM filter: %v", err)
	}
	tt.Frame()
	if a.channels.sidebarFilter != "dm" || !tt.HasText("SoloBot") {
		tst.Fatalf("expected DM filter to show SoloBot; filter=%q", a.channels.sidebarFilter)
	}
	if err := tt.Click(t("群聊", "Groups")); err != nil {
		tst.Fatalf("click group filter: %v", err)
	}
	tt.Frame()
	if a.channels.sidebarFilter != "group" || !tt.HasText(ch.Name) {
		tst.Fatalf("expected group filter to show %s; filter=%q", ch.Name, a.channels.sidebarFilter)
	}
}

func TestChannelIMFeishuQuickGridPinnedAndTimeFormat(tst *testing.T) {
	now := time.Date(2026, 12, 25, 14, 50, 0, 0, time.Local)
	if got := feishuTimeLabelAt(now, now); got != "14:50" {
		tst.Fatalf("same-day label = %q, want 14:50", got)
	}
	if got := feishuTimeLabelAt(now.AddDate(0, 0, -1), now); got != t("昨天", "Yesterday") {
		tst.Fatalf("yesterday label = %q, want yesterday", got)
	}
	if got := feishuTimeLabelAt(now.AddDate(0, 0, -3), now); got != "12-22" {
		tst.Fatalf("same-year label = %q, want 12-22", got)
	}
	if got := feishuTimeLabelAt(time.Date(2025, 11, 5, 9, 0, 0, 0, time.Local), now); got != "25/11/05" {
		tst.Fatalf("prior-year label = %q, want 25/11/05", got)
	}

	a, ch, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// No redundant avatar grid remains before a conversation is pinned.
	if tt.HasText(t("快捷访问", "Quick access")) {
		tst.Fatal("obsolete quick access grid remains")
	}

	// Pinning switches the header to "置顶会话".
	a.toggleChannelPinned(ch)
	tt.Frame()
	if !tt.HasText(t("置顶", "Pinned")) {
		tst.Fatalf("expected pinned grid header after pinning; texts=%v", tt.Texts())
	}

	// The pinned conversation remains accessible and is not repeated below.
	if !tt.HasText(ch.Name) {
		tst.Fatal("pinned conversation lost")
	}

}

func TestChannelSidebarReflectsDMProfileRename(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "OldBotName",
		AgentKind: "claude",
		WorkDir:   tst.TempDir(),
	})
	if err != nil {
		tst.Fatal(err)
	}
	dm, err := h.store.FindOrCreateDMByProfile(prof)
	if err != nil {
		tst.Fatal(err)
	}
	if err := h.store.SetChannelPinned(dm.ID, true); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(dm.ID, "")
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if count := countText(tt, "OldBotName"); count == 0 {
		tst.Fatalf("expected old DM name in sidebar/pinned grid before rename; texts=%v", tt.Texts())
	}

	prof.Name = "NewBotName"
	if _, err := h.store.UpdateMemberProfile(prof); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(dm.ID, a.channels.activeTopicID)
	tt.Frame()
	if old := countText(tt, "OldBotName"); old != 0 {
		tst.Fatalf("old DM name still shown %d times after profile rename; texts=%v", old, tt.Texts())
	}
	if got := countText(tt, "NewBotName"); got != 1 {
		tst.Fatalf("new DM name shown %d times, want one non-duplicated pinned row; texts=%v", got, tt.Texts())
	}
}

func TestPushMemberToProfileClearsOverridesAndRenamesDM(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "ArchiveBot",
		AgentKind: "claude",
		WorkDir:   tst.TempDir(),
		Role:      "Archive role",
	})
	if err != nil {
		tst.Fatal(err)
	}
	dm, err := h.store.FindOrCreateDMByProfile(prof)
	if err != nil {
		tst.Fatal(err)
	}
	dmCh, err := h.store.GetChannel(dm.ID)
	if err != nil {
		tst.Fatal(err)
	}
	dmMem, ok := dmCh.DMMember()
	if !ok {
		tst.Fatal("DM member missing")
	}
	dmMem.DisplayName = "LocalName"
	dmMem.Role = "Local role"
	dmMem.ProfileOverrides = map[string]bool{"display_name": true, "role": true}
	if _, _, err := h.store.UpdateMember(dmMem); err != nil {
		tst.Fatal(err)
	}
	current, err := h.store.GetMember(dmMem.ID)
	if err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(dm.ID, "")
	a.openEditMemberModal(current)
	a.channels.memModalDisplay = "PushedName"
	a.channels.memModalRole = "Pushed role"
	saved, err := a.pushMemberToProfile(a.channels)
	if err != nil {
		tst.Fatal(err)
	}
	if saved.Name != "PushedName" || saved.Role != "Pushed role" {
		tst.Fatalf("saved profile = %+v, want pushed values", saved)
	}
	got, err := h.store.GetChannel(dm.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if got.Name != "PushedName" {
		tst.Fatalf("DM name after push = %q, want PushedName", got.Name)
	}
	mem, err := h.store.GetMember(dmMem.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if len(mem.ProfileOverrides) != 0 || mem.Label() != "PushedName" || mem.Role != "Pushed role" {
		tst.Fatalf("member after push = display:%q role:%q ov:%+v, want no overrides and pushed values", mem.Label(), mem.Role, mem.ProfileOverrides)
	}
}

func TestMemberModalExplainsSyncStateAndRestoresFollow(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "GlobalBot",
		AgentKind: "claude",
		WorkDir:   tst.TempDir(),
		Role:      "Global role",
	})
	if err != nil {
		tst.Fatal(err)
	}
	dm, err := h.store.FindOrCreateDMByProfile(prof)
	if err != nil {
		tst.Fatal(err)
	}
	dmCh, err := h.store.GetChannel(dm.ID)
	if err != nil {
		tst.Fatal(err)
	}
	dmMem, ok := dmCh.DMMember()
	if !ok {
		tst.Fatal("DM member missing")
	}
	dmMem.DisplayName = "LocalBot"
	dmMem.Role = "Local role"
	dmMem.ProfileOverrides = map[string]bool{"display_name": true, "role": true}
	if _, _, err := h.store.UpdateMember(dmMem); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(dm.ID, "")
	a.switchMode(workspace.Channels)
	cur, err := h.store.GetMember(dmMem.ID)
	if err != nil {
		tst.Fatal(err)
	}
	a.openEditMemberModal(cur)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	foundStatus, foundFollow := false, false
	for _, text := range tt.Texts() {
		if strings.Contains(text, t("以下字段已本地覆写，不会跟随全局档案：名称、职责", "Locally overridden and will not follow the global profile: name、role")) {
			foundStatus = true
		}
		if strings.Contains(text, t("恢复跟随档案", "Follow profile")) {
			foundFollow = true
		}
	}
	if !foundStatus || !foundFollow {
		tst.Fatalf("expected member sync banner to list overridden fields and offer Follow profile; texts=%v", tt.Texts())
	}
	a.channels.memModalTab = 1
	tt.Frame()
	if !tt.HasText(t("本地覆写", "local override")) {
		tst.Fatalf("expected local override badge on overridden field; texts=%v", tt.Texts())
	}
	a.channels.memModalTab = 0
	tt.Frame()
	if err := tt.Click(t("恢复跟随档案", "Follow profile")); err != nil {
		tst.Fatalf("open follow-profile confirm: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		return tt.HasText(fmt.Sprintf(t("将丢弃本成员的本地覆写，并按全局档案「%s」恢复以下字段：", "Discard this member's local overrides and restore these fields from global profile %q:"), "GlobalBot")) &&
			tt.HasText(t("将按全局档案恢复的字段", "Fields restored from the profile")) &&
			tt.HasText(t("恢复跟随", "Follow profile"))
	}, "follow-profile preview dialog")
	if !tt.HasText(t("名称", "name")) || !tt.HasText(t("职责", "role")) {
		tst.Fatalf("expected follow preview to list overridden fields; texts=%v", tt.Texts())
	}
	if err := tt.Click(t("恢复跟随", "Follow profile")); err != nil {
		tst.Fatalf("confirm follow-profile: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		got, err := h.store.GetMember(dmMem.ID)
		return err == nil && len(got.ProfileOverrides) == 0 && got.Label() == "GlobalBot" && got.Role == "Global role"
	}, "member restored to profile")
	got, err := h.store.GetMember(dmMem.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if len(got.ProfileOverrides) != 0 || got.Label() != "GlobalBot" || got.Role != "Global role" {
		tst.Fatalf("member after restore = label:%q role:%q ov:%+v, want profile values and no overrides", got.Label(), got.Role, got.ProfileOverrides)
	}
}

func TestSyncConfirmOverwriteLinkedPreviewsAndApplies(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "GlobalBot",
		AgentKind: "claude",
		WorkDir:   tst.TempDir(),
		Role:      "Old role",
		Model:     "old-model",
	})
	if err != nil {
		tst.Fatal(err)
	}
	dm, err := h.store.FindOrCreateDMByProfile(prof)
	if err != nil {
		tst.Fatal(err)
	}
	dmCh, err := h.store.GetChannel(dm.ID)
	if err != nil {
		tst.Fatal(err)
	}
	dmMem, ok := dmCh.DMMember()
	if !ok {
		tst.Fatal("DM member missing")
	}
	dmMem.DisplayName = "LocalBot"
	dmMem.Role = "Local role"
	dmMem.ProfileOverrides = map[string]bool{"display_name": true, "role": true}
	if _, _, err := h.store.UpdateMember(dmMem); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(dm.ID, "")
	a.switchMode(workspace.Channels)
	prof, err = h.store.GetMemberProfile(prof.ID)
	if err != nil {
		tst.Fatal(err)
	}
	a.openEditProfileModal(botDirectoryEntry{profile: prof})
	a.channels.memModalRole = "New role"
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if err := tt.Click(t("覆盖关联成员", "Overwrite linked")); err != nil {
		tst.Fatalf("open overwrite-linked confirm: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		return tt.HasText(t("将用当前档案覆盖 1 个关联成员（GlobalBot），并清除它们的本地覆写。",
			"Will overwrite 1 linked members with profile \"GlobalBot\" and clear their local overrides.")) &&
			tt.HasText(t("将同步的字段", "Fields to sync")) &&
			tt.HasText(t("将清除 1 个成员的本地覆写：", "Local overrides to clear on 1 members:")) &&
			tt.HasText(t("覆盖 1 个成员", "Overwrite 1 members"))
	}, "overwrite-linked preview dialog")
	if !tt.HasText(t("名称", "name")) || !tt.HasText(t("职责", "role")) {
		tst.Fatalf("expected overwrite preview to list synced fields; texts=%v", tt.Texts())
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "LocalBot") {
		tst.Fatalf("expected overwrite preview to name the member whose overrides clear; texts=%v", tt.Texts())
	}
	if err := tt.Click(t("覆盖 1 个成员", "Overwrite 1 members")); err != nil {
		tst.Fatalf("confirm overwrite-linked: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		saved, err := h.store.GetMemberProfile(prof.ID)
		got, merr := h.store.GetMember(dmMem.ID)
		return err == nil && merr == nil && saved.Role == "New role" && got.Role == "New role" && got.Label() == "GlobalBot" && len(got.ProfileOverrides) == 0
	}, "overwrite linked member applied")
}

func TestSyncConfirmPushMemberPreviewsAndApplies(tst *testing.T) {
	a, _, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "GlobalBot",
		AgentKind: "claude",
		WorkDir:   tst.TempDir(),
		Role:      "Global role",
	})
	if err != nil {
		tst.Fatal(err)
	}
	dm, err := h.store.FindOrCreateDMByProfile(prof)
	if err != nil {
		tst.Fatal(err)
	}
	dmCh, err := h.store.GetChannel(dm.ID)
	if err != nil {
		tst.Fatal(err)
	}
	dmMem, ok := dmCh.DMMember()
	if !ok {
		tst.Fatal("DM member missing")
	}
	dmMem.DisplayName = "LocalBot"
	dmMem.Role = "Local role"
	dmMem.ProfileOverrides = map[string]bool{"display_name": true, "role": true}
	if _, _, err := h.store.UpdateMember(dmMem); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(dm.ID, "")
	a.switchMode(workspace.Channels)
	cur, err := h.store.GetMember(dmMem.ID)
	if err != nil {
		tst.Fatal(err)
	}
	a.openEditMemberModal(cur)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()
	if err := tt.Click(t("写回全局档案", "Save to profile")); err != nil {
		tst.Fatalf("open push-profile confirm: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		return tt.HasText(t("将把当前成员配置写入全局档案「GlobalBot」，并清除本成员的本地覆写；其他关联成员会跟随档案更新（有本地覆写的字段除外）。",
			"Write this member's settings to global profile \"GlobalBot\" and clear this member's local overrides; other linked members follow the profile except fields overridden locally.")) &&
			tt.HasText(t("将写入档案的字段", "Fields to write to the profile")) &&
			tt.HasText(t("将清除本成员的本地覆写：名称、职责", "Local overrides to clear on this member: name、role")) &&
			tt.HasText(t("写回档案", "Save to profile"))
	}, "push-profile preview dialog")
	if !tt.HasText(t("名称", "name")) || !tt.HasText(t("职责", "role")) {
		tst.Fatalf("expected push preview to list name and role as changed fields; texts=%v", tt.Texts())
	}
	// Cancel leaves the profile and member untouched.
	if err := tt.Click(t("取消", "Cancel")); err != nil {
		tst.Fatalf("cancel push-profile: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		_, err := h.store.GetMemberProfile(prof.ID)
		m, merr := h.store.GetMember(dmMem.ID)
		return err == nil && merr == nil && len(m.ProfileOverrides) == 2 && !tt.HasText(t("将写入档案的字段", "Fields to write to the profile"))
	}, "push-profile cancel")
	savedBefore, _ := h.store.GetMemberProfile(prof.ID)
	if savedBefore.Name != "GlobalBot" || savedBefore.Role != "Global role" {
		tst.Fatalf("profile changed after cancel: %+v", savedBefore)
	}
	// Reopen and confirm.
	if err := tt.Click(t("写回全局档案", "Save to profile")); err != nil {
		tst.Fatalf("reopen push-profile confirm: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { return tt.HasText(t("写回档案", "Save to profile")) }, "push-profile preview reopened")
	if err := tt.Click(t("写回档案", "Save to profile")); err != nil {
		tst.Fatalf("confirm push-profile: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		saved, err := h.store.GetMemberProfile(prof.ID)
		m, merr := h.store.GetMember(dmMem.ID)
		return err == nil && merr == nil && saved.Name == "LocalBot" && saved.Role == "Local role" && len(m.ProfileOverrides) == 0 && m.Role == "Local role"
	}, "push-profile applied")
}

func TestChannelIMGroupAvatarPickerAndNameGenerate(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	a.openEditChannelModalTab(ch, 0)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// Verify renamed heading and fields.
	if !tt.HasText(t("编辑群聊设置", "Group settings")) {
		tst.Fatalf("expected renamed group settings title; texts=%v", tt.Texts())
	}
	if !tt.HasText(t("群聊名称", "Group name")) {
		tst.Fatalf("expected renamed group name label; texts=%v", tt.Texts())
	}

	// Open the group avatar popover.
	if err := tt.Click(t("更换群聊头像", "Change group avatar")); err != nil {
		tst.Fatalf("click group avatar button: %v", err)
	}
	tt.Frame()
	if !tt.HasText(t("用群名生成", "Generate")) {
		tst.Fatalf("expected name-avatar generate button inside popover; texts=%v", tt.Texts())
	}

	// Generate a name-based avatar and confirm it persists.
	if err := tt.Click(t("用群名生成", "Generate")); err != nil {
		tst.Fatalf("click generate name avatar: %v", err)
	}
	tt.Frame()
	gotCh, err := h.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if _, _, ok := parseGroupTextAvatar(gotCh.Avatar); !ok {
		tst.Fatalf("expected text:* avatar after generate, got %q", gotCh.Avatar)
	}

	// Select preset group:3 and confirm persistence.
	if err := tt.Click(t("群头像 3", "Group avatar 3")); err != nil {
		tst.Fatalf("click preset avatar 3: %v", err)
	}
	tt.Frame()
	gotCh, err = h.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if gotCh.Avatar != "group:3" {
		tst.Fatalf("expected persisted preset avatar group:3, got %q", gotCh.Avatar)
	}
}

func TestChannelIMGroupTabsAndThreadDrawer(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	mainTop, err := h.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	msg, err := h.store.AppendMessage(channels.Message{
		ChannelID:  ch.ID,
		TopicID:    mainTop.ID,
		SenderType: channels.SenderUser,
		SenderName: "你",
		Text:       "请帮我排查主群消息里的超时问题",
		Status:     channels.MessageDone,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(ch.ID, mainTop.ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.refreshChannelsCache(ch.ID, mainTop.ID)

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// Group header must NOT expose mutual [群消息 | 话题 (N)] tab switcher.
	if tt.HasText(t("话题 (0)", "Topics (0)")) {
		tst.Fatalf("expected mutual group/topics switcher removed; texts=%v", tt.Texts())
	}

	// Open an isolated thread drawer from the message.
	curCh, _, _ := a.activeTopic()
	a.openOrCreateMessageThread(curCh, msg)
	tt.Frame()
	if a.channels.threadTopicID == "" {
		tst.Fatalf("expected threadTopicID to be set")
	}
	if !tt.HasText(t("话题串", "Thread")) || !tt.HasText(t("独立上下文", "Isolated")) {
		tst.Fatalf("expected right thread drawer; texts=%v", tt.Texts())
	}

	// Append a reply inside the thread and verify the chip updates on the main feed.
	thID := a.channels.threadTopicID
	if _, err := h.store.AppendMessage(channels.Message{
		ChannelID:  ch.ID,
		TopicID:    thID,
		SenderType: channels.SenderMember,
		SenderID:   member.ID,
		SenderName: member.Label(),
		Text:       "已定位到慢查询",
		Status:     channels.MessageDone,
		CreatedAt:  time.Now(),
	}); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt.Frame()
	if !tt.HasText("已定位到慢查询") {
		tst.Fatalf("expected thread reply inside drawer; texts=%v", tt.Texts())
	}
	if !tt.HasText(t("1 条回复", "1 replies")) {
		tst.Fatalf("expected thread reply chip on main feed bubble; texts=%v", tt.Texts())
	}

	// Send a reply from the thread drawer composer and confirm it stays isolated from the main feed.
	mainBefore := len(a.channels.messages[mainTop.ID])
	*a.channels.draftPtr(thID) = "抽屉内追加一条排查记录"
	tt.Frame()
	if err := tt.Click(t("发送话题回复", "Send thread reply")); err != nil {
		tst.Fatalf("click send thread reply: %v", err)
	}
	waitUntil(tst, tt, func() bool { return a.channels.sendPending[thID] == nil }, "thread send confirmed")
	if got := len(a.channels.messages[mainTop.ID]); got != mainBefore {
		tst.Fatalf("expected main feed message count to stay %d, got %d", mainBefore, got)
	}
	foundInThread := false
	for _, m := range a.channels.messages[thID] {
		if m.Text == "抽屉内追加一条排查记录" {
			foundInThread = true
			break
		}
	}
	if !foundInThread {
		tst.Fatalf("expected sent reply inside thread topic %s; msgs=%+v", thID, a.channels.messages[thID])
	}

	// Message threads remain accessible from their root, not as recent
	// conversations. Only an explicitly expanded current thread is listed.
	if tt.HasText(t("话题 (1)", "Topics (1)")) {
		tst.Fatal(tt.Texts())
	}
	thTop, err := h.store.GetTopic(thID)
	if err != nil {
		tst.Fatal(err)
	}
	a.closeThreadDrawer()
	tt.Frame()
	if got := countText(tt, thTop.Title); got != 1 {
		tst.Fatalf("thread title duplicated by recent/sidebar: %d", got)
	}
	thTop.Status = channels.TopicResolved
	if _, err := h.store.UpdateTopic(thTop); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt.Frame()
	if err := tt.Click(t("话题", "Topics")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(t("已完成 (1)", "Resolved (1)")) {
		tst.Fatal("closed message thread in ordinary topics")
	}
	if err := tt.Click(t("2 条回复", "2 replies")); err != nil {
		tst.Fatal(err, tt.Texts())
	}
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if err := tt.Click(t("在主区展开话题", "Open thread in main pane")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()

	if a.channels.activeTopicID != thID {
		tst.Fatalf("expected activeTopicID=%q, got %q", thID, a.channels.activeTopicID)
	}
}

func TestChannelIMTopicRowHoverQuickResolve(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	mainTop, err := h.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	top, err := h.store.CreateTopic(channels.Topic{
		ChannelID: ch.ID,
		Title:     "排查 hover 快捷完成",
		Kind:      channels.TopicInvestigate,
		Status:    channels.TopicOpen,
	})
	if err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(ch.ID, mainTop.ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false
	a.refreshChannelsCache(ch.ID, mainTop.ID)

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	resolveLabel := t("完成话题", "Resolve topic") + " " + top.Title
	reopenLabel := t("重新打开", "Reopen topic") + " " + top.Title

	if _, found := tt.Find(resolveLabel); found {
		tst.Fatalf("expected resolve button hidden before hover")
	}

	rect, ok := tt.Find(top.Title)
	if !ok {
		tst.Fatalf("expected open topic %q in sidebar All list; texts=%v", top.Title, tt.Texts())
	}
	tt.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
	tt.Frame()

	if _, found := tt.Find(resolveLabel); !found {
		tst.Fatalf("expected resolve button visible on hover; texts=%v", tt.Texts())
	}
	if err := tt.Click(resolveLabel); err != nil {
		tst.Fatalf("click resolve button: %v", err)
	}
	tt.Frame()

	got, err := h.store.GetTopic(top.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if got.Status != channels.TopicResolved {
		tst.Fatalf("expected topic resolved, got %q", got.Status)
	}
	if a.channels.activeTopicID != mainTop.ID {
		tst.Fatalf("expected activeTopicID to stay %q, got %q", mainTop.ID, a.channels.activeTopicID)
	}
	if tt.HasText(top.Title) {
		tst.Fatalf("expected resolved topic %q removed from sidebar All list; texts=%v", top.Title, tt.Texts())
	}

	if err := tt.Click(t("话题", "Topics")); err != nil {
		tst.Fatalf("click sidebar topics tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText(t("已完成 (1)", "Resolved (1)")) || !tt.HasText(top.Title) {
		tst.Fatalf("expected resolved topic under Topics tab; texts=%v", tt.Texts())
	}

	rect, ok = tt.Find(top.Title)
	if !ok {
		tst.Fatalf("expected resolved topic %q under Topics tab", top.Title)
	}
	tt.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
	tt.Frame()

	if err := tt.Click(reopenLabel); err != nil {
		tst.Fatalf("click reopen button: %v", err)
	}
	tt.Frame()

	got, err = h.store.GetTopic(top.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if got.Status != channels.TopicOpen {
		tst.Fatalf("expected topic reopened, got %q", got.Status)
	}
	if a.channels.activeTopicID != mainTop.ID {
		tst.Fatalf("expected activeTopicID to stay %q after reopen, got %q", mainTop.ID, a.channels.activeTopicID)
	}
}

func TestBotDirectorySearchKeepsFocusWhileTyping(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	if _, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "SoloBot",
		AgentKind: "claude",
		WorkDir:   member.WorkDir,
	}); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.openProfilesDMModal()
	tt := ui.NewTester(a.botDirectoryView, 860, 720)
	tt.Frame()

	if err := tt.Click(t("筛选机器人", "Filter bots")); err != nil {
		tst.Fatalf("click bot dir search: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	for _, r := range "Solo" {
		tt.Type(string(r))
		tt.Frame()
	}
	if a.channels.profilesModalQuery != "Solo" {
		tst.Fatalf("bot dir search lost focus while typing: got %q, want %q", a.channels.profilesModalQuery, "Solo")
	}
	if !tt.HasText("SoloBot") {
		tst.Fatalf("expected SoloBot visible after filtering; texts=%v", tt.Texts())
	}
}

func TestQuickTogglesRecordOverridesAndStayUnlinkedAfterRestart(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{
		Name:           "SyncedBot",
		AgentKind:      "claudeCode",
		WorkDir:        member.WorkDir,
		SkillMode:      channels.SkillAuto,
		AutoApprove:    false,
		CompactPercent: 0,
		BillionContext: false,
	})
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	var linked channels.Member
	withAppState(a, func() { linked, err = a.copyProfileToChannel(prof.ID, ch.ID) })
	h.settle()
	if err != nil {
		tst.Fatal(err)
	}
	h.refreshChannelsCache(ch.ID, ch.Topics[0].ID)

	// Quick toggles must write ProfileOverrides and survive profile reads.
	withAppState(a, func() { a.channelSetMemberAutoApprove(ch.ID, linked, true) })
	h.settle()
	got, _ := h.store.GetMember(linked.ID)
	if !got.AutoApprove || !got.ProfileOverrides["auto_approve"] {
		tst.Fatalf("auto_approve toggle lost override: %+v", got)
	}
	withAppState(a, func() { a.channelSetMemberCompactPercent(ch.ID, got, 75) })
	h.settle()
	got, _ = h.store.GetMember(linked.ID)
	if got.CompactPercent != 75 || !got.ProfileOverrides["compact_percent"] {
		tst.Fatalf("compact_percent toggle lost override: %+v", got)
	}
	withAppState(a, func() { a.adoptSkill(ch.ID, got, "lint") })
	h.settle()
	got, _ = h.store.GetMember(linked.ID)
	if got.SkillMode != channels.SkillManual || len(got.Skills) != 1 || !got.ProfileOverrides["skill_mode"] || !got.ProfileOverrides["skills"] {
		tst.Fatalf("adoptSkill lost override: %+v", got)
	}
	withAppState(a, func() { a.channelSetMemberBillionContext(ch.ID, got, true) })
	h.settle()
	got, _ = h.store.GetMember(linked.ID)
	if !got.BillionContext || !got.ProfileOverrides["billion_context"] {
		tst.Fatalf("billion_context toggle lost override: %+v", got)
	}

	// Unlinking and simulating restart (loaded=false -> ensureChannelsLoaded) must not rebind.
	if _, err := h.store.UnlinkAllProfileMembers(prof.ID); err != nil {
		tst.Fatal(err)
	}
	withAppState(a, func() {
		a.channels.loaded = false
		a.ensureChannelsLoaded()
	})
	h.settle()
	afterRestart, _ := h.store.GetMember(linked.ID)
	if afterRestart.ProfileID != "" {
		tst.Fatalf("unlinked member was rebound on restart: %+v", afterRestart)
	}
}

// withAppState serializes direct test-thread app mutations with daemon
// broadcasts delivered by the headless channels test pump.
func withAppState(a *App, fn func()) {
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	fn()
}

func TestChannelSidebarAddButtonWellAndMenu(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		tst.Run(themeLabel(dark), func(tst *testing.T) {
			a, _, _ := newWorkspaceCardChannelsApp(tst, dark)
			tt := renderWorkspaceTester(tst, a)
			label := t("新建群聊或私聊", "New chat")
			r, ok := tt.Find(label)
			if !ok || r.W != 28 || r.H != 28 {
				tst.Fatalf("missing compact add control: %+v found=%v", r, ok)
			}
			pixel := func() style.Color { return homePixel(tt.Image(), int(r.X)+2, int(r.Y+r.H/2)) }
			if got := pixel(); !homeNear(got, a.palette.Drawer) {
				tst.Fatalf("resting add fill = %v, want %v", got, a.palette.Drawer)
			}
			if err := tt.Hover(label); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if got := pixel(); homeNear(got, a.palette.Drawer) {
				tst.Fatalf("hover add fill did not change: %v", got)
			}
			if err := tt.Click(label); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText(t("发起会话", "Start conversation")) || !tt.HasText(t("新建话题", "New topic")) || !tt.HasText(t("发起私聊", "New direct message")) || !tt.HasText(t("新建群聊", "New group chat")) {
				tst.Fatal("add menu missing direct and group chat actions")
			}
			if err := tt.Click(t("新建群聊", "New group chat")); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if !a.channels.chModalOpen {
				tst.Fatal("new group action did not open editor")
			}
		})
	}
}

func TestDesktopNewConversationAllPaths(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	prof, err := h.store.CreateMemberProfile(channels.MemberProfile{Name: "设计助手", AgentKind: "claude", WorkDir: member.WorkDir, Avatar: "portrait:2"})
	if err != nil {
		tst.Fatal(err)
	}
	_, err = h.store.CreateMemberProfile(channels.MemberProfile{Name: "开发助手", AgentKind: "codex", WorkDir: member.WorkDir, Avatar: "portrait:1"})
	if err != nil {
		tst.Fatal(err)
	}
	other, err := h.store.CreateChannel(channels.Channel{Name: "另一个群", ProjectKey: ch.ProjectKey})
	if err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	tt := ui.NewTester(a.View, 1440, 840)
	tt.Frame()
	click := func(label string) {
		tst.Helper()
		if err := tt.Click(label); err != nil {
			tst.Fatal(err, tt.Texts())
		}
		tt.Frame()
		tt.Advance(250 * time.Millisecond)
		tt.Frame()
	}
	show := func() {
		click(t("新建群聊或私聊", "New chat"))
		if !tt.HasText("发起会话") {
			tst.Fatal(tt.Texts())
		}
	}
	capture := os.Getenv("CODEBAY_SAGE_CAPTURE")
	write := func(name string) {
		if capture == "" {
			return
		}
		f, e := os.Create(filepath.Join(capture, name+".png"))
		if e != nil {
			tst.Fatal(e)
		}
		defer f.Close()
		if e = png.Encode(f, tt.Image()); e != nil {
			tst.Fatal(e)
		}
	}
	show()
	write("soft9-round6-new-conversation")
	if capture != "" {
		a.appearance = "dark"
		a.palette = Dark()
		tt.SetDark(true)
		a.refreshModel()
		tt.Frame()
		write("soft9-round6-new-conversation-dark")
		a.appearance = "light"
		a.palette = Light()
		tt.SetDark(false)
		a.refreshModel()
		tt.Frame()
	}
	tt.Resize(760, 520)
	tt.Frame()
	if r, ok := tt.Find("发起会话"); !ok || r.X < 80 || r.X+r.W > 740 || r.Y < 24 {
		tst.Fatal("narrow dialog overflow", r)
	}
	tt.Resize(1440, 840)
	tt.Frame()
	rect, ok := tt.Find("发起会话")
	if !ok || rect.X < 400 || rect.Y < 100 {
		tst.Fatal("conversation actions should be in a centered dialog", rect)
	}
	click("新建群聊")
	if !a.channels.chModalOpen || !tt.HasText("并发写入隔离") {
		tst.Fatal(tt.Texts())
	}
	write("soft9-round6-new-group")
	a.channels.chModalName = "新建演示群"
	a.channels.chModalProject = ch.ProjectKey
	tt.Frame()
	click("并发写入隔离")
	click("强制 Worktree 隔离")
	click("创建群聊")
	if c, ok := a.activeChannel(); !ok || c.Name != "新建演示群" || c.IsolationMode != channels.IsolationWorktree {
		tst.Fatal("new group did not persist", c.Name, c.IsolationMode)
	}
	show()
	click("新建话题")
	if !a.channels.topicModalOpen || !tt.HasText("所属群聊") {
		tst.Fatal(tt.Texts())
	}
	write("soft9-round6-new-topic")
	click("所属群聊")
	click(other.Name)
	if a.channels.topicModalChannelID != other.ID {
		tst.Fatal("topic group selector failed")
	}
	a.channels.topicModalTitle = "演示话题"
	tt.Frame()
	click("创建话题")
	if c, topic, ok := a.activeTopic(); !ok || c.ID != other.ID || topic.Title != "演示话题" {
		tst.Fatal("wrong topic target", c.Name, topic.Title)
	}
	show()
	click("发起私聊")
	if a.channels.profilesModalOpen || !a.channels.desktopDMPickerOpen || !tt.HasText("选择私聊对象") {
		tst.Fatal("expected dedicated picker", tt.Texts())
	}
	write("soft9-round6-new-dm")
	tt.Type("设计助手")
	tt.Frame()
	if !tt.HasText("设计助手") || tt.HasText("开发助手") {
		tst.Fatal("search should filter picker", tt.Texts())
	}
	click("与 设计助手")
	if a.channels.desktopDMPickerOpen {
		tst.Fatal("picker not dismissed")
	}
	if c, ok := a.activeChannel(); !ok || !c.IsDM() || c.DMProfileID != prof.ID {
		tst.Fatal("wrong direct conversation")
	}
}
