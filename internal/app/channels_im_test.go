package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestChannelIMSidebarFilterAndDMFromProfile(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	prof, err := a.channels.store.CreateMemberProfile(channels.MemberProfile{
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

	// Left sidebar header is "消息" and shows the bottom bot directory entry.
	if !tt.HasText(t("消息", "Messages")) {
		tst.Fatalf("expected Messages sidebar header; texts=%v", tt.Texts())
	}
	if err := tt.Click(t("机器人档案", "Bot directory")); err != nil {
		tst.Fatalf("click bot directory: %v", err)
	}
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

	// Without manual pins, top grid shows "快捷访问".
	if !tt.HasText(t("快捷访问", "Quick access")) {
		tst.Fatalf("expected quick access grid header; texts=%v", tt.Texts())
	}

	// Pinning switches the header to "置顶会话".
	a.toggleChannelPinned(ch)
	tt.Frame()
	if !tt.HasText(t("置顶会话", "Pinned")) {
		tst.Fatalf("expected pinned grid header after pinning; texts=%v", tt.Texts())
	}

	// Collapsing persists in channelsState.
	a.channels.pinnedGridCollapsed = true
	a.notifyChannelsUI()
	tt.Frame()
	if !a.channels.pinnedGridCollapsed {
		tst.Fatalf("expected pinnedGridCollapsed=true")
	}
}

func TestChannelIMGroupAvatarPickerAndNameGenerate(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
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
	gotCh, err := a.channels.store.GetChannel(ch.ID)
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
	gotCh, err = a.channels.store.GetChannel(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	if gotCh.Avatar != "group:3" {
		tst.Fatalf("expected persisted preset avatar group:3, got %q", gotCh.Avatar)
	}
}

func TestChannelIMGroupTabsAndThreadDrawer(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	msg, err := a.channels.store.AppendMessage(channels.Message{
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
	if _, err := a.channels.store.AppendMessage(channels.Message{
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
	if !tt.HasText(t("1 条话题回复", "1 thread replies")) {
		tst.Fatalf("expected thread reply chip on main feed bubble; texts=%v", tt.Texts())
	}

	// Send a reply from the thread drawer composer and confirm it stays isolated from the main feed.
	mainBefore := len(a.channels.messages[mainTop.ID])
	*a.channels.draftPtr(thID) = "抽屉内追加一条排查记录"
	if err := tt.Click(t("发送话题回复", "Send thread reply")); err != nil {
		tst.Fatalf("click send thread reply: %v", err)
	}
	tt.Frame()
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

	// The open thread topic must appear directly in the left sidebar All list.
	if tt.HasText(t("话题 (1)", "Topics (1)")) {
		tst.Fatalf("expected mutual group/topics switcher removed; texts=%v", tt.Texts())
	}
	thTop, err := a.channels.store.GetTopic(thID)
	if err != nil {
		tst.Fatal(err)
	}
	// Close the thread drawer so thTop.Title only appears in the main feed bubble
	// and (while open) in the left sidebar All list.
	a.channels.threadTopicID = ""
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt.Frame()
	if got := countText(tt, thTop.Title); got != 2 {
		tst.Fatalf("expected open topic %q in both sidebar All list and main feed (2), got %d; texts=%v", thTop.Title, got, tt.Texts())
	}

	// Mark the topic resolved: it must disappear from All (leaving only the main
	// feed bubble) and remain visible under the Topics tab.
	thTop.Status = channels.TopicResolved
	if _, err := a.channels.store.UpdateTopic(thTop); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, mainTop.ID)
	tt.Frame()
	if got := countText(tt, thTop.Title); got != 1 {
		tst.Fatalf("resolved topic %q should be hidden from sidebar All list (only main feed bubble left: 1), got %d; texts=%v", thTop.Title, got, tt.Texts())
	}
	if err := tt.Click(t("话题", "Topics")); err != nil {
		tst.Fatalf("click sidebar topics tab: %v", err)
	}
	tt.Frame()
	if !tt.HasText(t("已完成 (1)", "Resolved (1)")) || !tt.HasText(thTop.Title) {
		tst.Fatalf("expected resolved topic under sidebar Topics tab; texts=%v", tt.Texts())
	}
	if err := tt.Click(thTop.Title); err != nil {
		tst.Fatalf("open resolved topic from sidebar Topics tab: %v", err)
	}
	tt.Frame()
	if a.channels.activeTopicID != thID {
		tst.Fatalf("expected activeTopicID=%q, got %q", thID, a.channels.activeTopicID)
	}
}

func TestChannelIMTopicRowHoverQuickResolve(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	mainTop, err := a.channels.store.EnsureMainTopic(ch.ID)
	if err != nil {
		tst.Fatal(err)
	}
	top, err := a.channels.store.CreateTopic(channels.Topic{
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

	got, err := a.channels.store.GetTopic(top.ID)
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

	got, err = a.channels.store.GetTopic(top.ID)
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
	if _, err := a.channels.store.CreateMemberProfile(channels.MemberProfile{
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
