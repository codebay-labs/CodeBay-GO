package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func TestBotDirectoryRightPaneAndMutualExclusion(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	if _, err := a.channels.store.CreateMemberProfile(channels.MemberProfile{
		Name:      "Architect",
		AgentKind: "claude",
		WorkDir:   member.WorkDir,
		Role:      "System architecture reviews",
	}); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.switchMode(workspace.Channels)
	a.railCollapsed = false
	a.dockCollapsed = false

	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// Click bottom Bot Directory entry -> opens right pane view.
	if err := tt.Click(t("机器人档案", "Bot directory")); err != nil {
		tst.Fatalf("click bot directory: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !a.channels.profilesModalOpen || a.channels.cronOpen {
		tst.Fatalf("expected bot dir open and cron closed, bot=%v cron=%v", a.channels.profilesModalOpen, a.channels.cronOpen)
	}
	if !tt.HasText("Architect") || !tt.HasText("System architecture reviews") {
		tst.Fatalf("expected Architect detail in right pane; texts=%v", tt.Texts())
	}

	// Switch to Scheduled Tasks -> mutually excludes Bot Directory.
	if err := tt.Click(t("定时任务", "Scheduled tasks")); err != nil {
		tst.Fatalf("click scheduled tasks: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !a.channels.cronOpen || a.channels.profilesModalOpen {
		tst.Fatalf("expected cron open and bot dir closed, bot=%v cron=%v", a.channels.profilesModalOpen, a.channels.cronOpen)
	}

	// Switch back to Bot Directory.
	if err := tt.Click(t("机器人档案", "Bot directory")); err != nil {
		tst.Fatalf("click bot directory again: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !a.channels.profilesModalOpen || a.channels.cronOpen {
		tst.Fatalf("expected bot dir open again, bot=%v cron=%v", a.channels.profilesModalOpen, a.channels.cronOpen)
	}
}

func TestBotDirectoryCreateEditJoinGroupAndDelete(tst *testing.T) {
	a, ch, _, member := policyTestApp(tst, nil)
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.switchMode(workspace.Channels)
	a.openProfilesDMModal()
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	// Create a new global profile via the unified member editor modal.
	beforeProfs, _ := a.channels.store.ListMemberProfiles()
	a.openCreateProfileModal()
	tt.Frame()
	if !a.channels.memModalOpen || !a.channels.memModalProfileOnly {
		tst.Fatal("expected unified member modal opened in profile-only mode")
	}
	if !tt.HasText(t("新建机器人档案", "New bot profile")) {
		tst.Fatalf("expected profile modal title; texts=%v", tt.Texts())
	}
	a.channels.memModalHandle = "reviewer-bot"
	a.channels.memModalDisplay = "ReviewerBot"
	a.channels.memModalWorkDir = member.WorkDir
	a.channels.memModalRole = "Code review"
	a.channels.memModalModel = "claude-sonnet-4-6"
	if !a.commitMemberModal() {
		tst.Fatalf("commitMemberModal create failed: %s", a.channels.memModalErr)
	}
	a.channels.memModalOpen = false
	tt.Frame()

	profs, err := a.channels.store.ListMemberProfiles()
	if err != nil || len(profs) != len(beforeProfs)+1 {
		tst.Fatalf("expected %d profiles after create, got %+v err=%v", len(beforeProfs)+1, profs, err)
	}
	var createdProf channels.MemberProfile
	for _, p := range profs {
		if p.Name == "ReviewerBot" {
			createdProf = p
			break
		}
	}
	if createdProf.ID == "" || createdProf.Handle != "reviewer-bot" || createdProf.Model != "claude-sonnet-4-6" {
		tst.Fatalf("expected created profile ReviewerBot with handle/model, got %+v", createdProf)
	}

	// Edit profile through the same unified modal.
	entry, ok := a.botDirEntryByKey("prof:" + createdProf.ID)
	if !ok {
		tst.Fatal("created profile missing from bot directory entries")
	}
	a.openEditProfileModal(entry)
	tt.Frame()
	if !a.channels.memModalOpen || !a.channels.memModalProfileOnly || !tt.HasText(t("编辑机器人档案", "Edit bot profile")) {
		tst.Fatalf("expected unified edit profile modal; open=%v profileOnly=%v", a.channels.memModalOpen, a.channels.memModalProfileOnly)
	}
	// Header actions and global profile sync bar must be visible when editing a profile.
	if !tt.HasText(t("复制到…", "Copy…")) || !tt.HasText(t("更多操作", "More")) || !tt.HasText(t("全局档案 · 尚未关联任何群聊或私聊", "Global profile · not linked to any group or DM yet")) {
		tst.Fatalf("expected Copy…, More, and profile sync bar when editing profile; texts=%v", tt.Texts())
	}
	// Tab 0 in profile edit mode must match member edit mode (no duplicate quick name/role blocks).
	if !tt.HasText(t("工作环境与项目目录", "Environment & project directory")) {
		tst.Fatalf("expected env section on tab 0; texts=%v", tt.Texts())
	}
	if tt.HasText(t("成员职责", "Member responsibilities")) ||
		tt.HasText(t("技能默认自动发现", "Skills auto-discovered")) ||
		tt.HasText(t("机器人名称", "Bot name")) {
		tst.Fatalf("unexpected duplicate quick name/role block on tab 0 when editing profile; texts=%v", tt.Texts())
	}
	// Tab 1 is unified across profile and member editing: both @handle and display name appear.
	a.channels.memModalTab = 1
	tt.Frame()
	if !tt.HasText(t("@ 标识 · 仅本群", "@Handle · group only")) || !tt.HasText(t("显示名", "Display name · shown first")) {
		tst.Fatalf("expected unified @handle and display name fields on tab 1; texts=%v", tt.Texts())
	}
	// Tab 2 shows member responsibilities.
	a.channels.memModalTab = 2
	tt.Frame()
	if !tt.HasText(t("成员职责", "Member responsibilities")) {
		tst.Fatalf("expected member responsibilities on tab 2; texts=%v", tt.Texts())
	}
	// Clearing name in edit mode jumps validation back to tab 1.
	savedName := a.channels.memModalDisplay
	savedHandle := a.channels.memModalHandle
	a.channels.memModalDisplay = ""
	a.channels.memModalHandle = ""
	if a.commitMemberModal() || a.channels.memModalTab != 1 {
		tst.Fatalf("expected empty name in edit mode to fail and jump to tab 1, got tab=%d", a.channels.memModalTab)
	}
	a.channels.memModalDisplay = savedName
	a.channels.memModalHandle = savedHandle
	a.channels.memModalErr = ""
	a.channels.memModalRole = "Strict code review"
	a.channels.memModalThought = "high"
	if !a.commitMemberModal() {
		tst.Fatalf("commitMemberModal update failed: %s", a.channels.memModalErr)
	}
	a.channels.memModalOpen = false
	updated, err := a.channels.store.GetMemberProfile(createdProf.ID)
	if err != nil || updated.Role != "Strict code review" || updated.ThoughtLevel != "high" || updated.Handle != "reviewer-bot" {
		tst.Fatalf("expected updated profile, got %+v err=%v", updated, err)
	}

	// All directory entries (including upgraded existing group members) open the exact same profile editor.
	allEntries := a.collectBotDirectoryEntries()
	if len(allEntries) == 0 {
		tst.Fatal("expected bot directory entries to include upgraded group members")
	}
	for _, item := range allEntries {
		a.openEditProfileModal(item)
		if !a.channels.memModalOpen || !a.channels.memModalProfileOnly || a.channels.memModalProfileID != item.profile.ID {
			tst.Fatalf("expected unified profile editor for %s, got open=%v profileOnly=%v profID=%q", item.name, a.channels.memModalOpen, a.channels.memModalProfileOnly, a.channels.memModalProfileID)
		}
		a.channels.memModalOpen = false
	}

	// Adding a member in a group automatically creates and links a global profile.
	a.openAddMemberModal(ch.ID)
	a.channels.memModalHandle = "auto-global"
	a.channels.memModalDisplay = "AutoGlobal"
	a.channels.memModalWorkDir = member.WorkDir
	if !a.commitMemberModal() {
		tst.Fatalf("commitMemberModal add group member failed: %s", a.channels.memModalErr)
	}
	chAfter, _ := a.channels.store.GetChannel(ch.ID)
	var addedMem channels.Member
	for _, m := range chAfter.Members {
		if m.Handle == "auto-global" {
			addedMem = m
			break
		}
	}
	if addedMem.ID == "" || addedMem.ProfileID == "" {
		tst.Fatalf("expected newly added member to auto-create and link a global profile, got %+v", addedMem)
	}

	// Duplicate profile.
	dupsBefore, _ := a.channels.store.ListMemberProfiles()
	entry, _ = a.botDirEntryByKey("prof:" + createdProf.ID)
	a.botDirDuplicate(entry)
	if profs2, _ := a.channels.store.ListMemberProfiles(); len(profs2) != len(dupsBefore)+1 {
		tst.Fatalf("expected %d profiles after duplicate, got %d", len(dupsBefore)+1, len(profs2))
	}

	// Add to group and remove from group.
	a.botDirAddToGroup(entry, ch)
	groups := a.botDirGroupsFor(entry)
	if len(groups) != 1 || groups[0].channelID != ch.ID {
		tst.Fatalf("expected bot joined group %s, got %+v", ch.ID, groups)
	}
	// Re-open profile edit modal while linked: sync bar shows linked status and actions.
	a.openEditProfileModal(entry)
	tt.Frame()
	if !tt.HasText(t("覆盖关联成员", "Overwrite linked")) || !tt.HasText(t("解除全部关联", "Unlink all")) {
		tst.Fatalf("expected sync bar actions when linked; texts=%v", tt.Texts())
	}
	// Override linked member locally, then sync from profile to clear override and propagate role.
	linkedMem, err := a.channels.store.GetMember(groups[0].memberID)
	if err != nil {
		tst.Fatal(err)
	}
	linkedMem.Role = "Local override role"
	linkedMem.ProfileOverrides = map[string]bool{"role": true}
	if _, _, err := a.channels.store.UpdateMember(linkedMem); err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.openEditProfileModal(entry)
	tt.Frame()
	foundStatus, foundSummary := false, false
	for _, text := range tt.Texts() {
		if strings.Contains(text, t("以下字段在部分关联成员有本地覆写，修改档案不会同步到它们：职责", "These fields are locally overridden on some linked members and will not follow profile changes: role")) {
			foundStatus = true
		}
		if strings.Contains(text, t("已关联", "linked")) {
			foundSummary = true
		}
	}
	if !foundStatus || !foundSummary {
		tst.Fatalf("expected profile sync bar to show linked summary and name the locally overridden field; texts=%v", tt.Texts())
	}
	a.channels.memModalRole = "Synced global role"
	if count, err := a.syncProfileToAllLinked(a.channels); err != nil || count != 1 {
		tst.Fatalf("syncProfileToAllLinked count=%d err=%v", count, err)
	}
	syncedMem, err := a.channels.store.GetMember(groups[0].memberID)
	if err != nil || syncedMem.Role != "Synced global role" || len(syncedMem.ProfileOverrides) != 0 {
		tst.Fatalf("expected override cleared and role synced, got role=%q ov=%+v err=%v", syncedMem.Role, syncedMem.ProfileOverrides, err)
	}
	// Unlink all linked members while preserving their effective config.
	if count, err := a.unlinkAllProfileMembers(a.channels); err != nil || count != 1 {
		tst.Fatalf("unlinkAllProfileMembers count=%d err=%v", count, err)
	}
	unlinkedMem, err := a.channels.store.GetMember(groups[0].memberID)
	if err != nil || unlinkedMem.ProfileID != "" || unlinkedMem.Role != "Synced global role" {
		tst.Fatalf("expected unlinked member to retain role, got profileID=%q role=%q err=%v", unlinkedMem.ProfileID, unlinkedMem.Role, err)
	}
	a.channels.memModalOpen = false
	a.botDirRemoveFromGroup(groups[0].memberID)
	if got := a.botDirGroupsFor(entry); len(got) != 0 {
		tst.Fatalf("expected bot removed from group, got %+v", got)
	}

	// Copy profile to channel & duplicate profile helper.
	if copied, err := a.copyProfileToChannel(createdProf.ID, ch.ID); err != nil || copied.ProfileID != createdProf.ID {
		tst.Fatalf("copyProfileToChannel got %+v err=%v", copied, err)
	}
	if dup, err := a.duplicateProfileByID(createdProf.ID); err != nil || dup.ID == createdProf.ID {
		tst.Fatalf("duplicateProfileByID got %+v err=%v", dup, err)
	}

	// Delete profile.
	a.botDirDeleteProfile(createdProf.ID)
	if _, ok := a.botDirEntryByKey("prof:" + createdProf.ID); ok {
		tst.Fatal("deleted profile still present in directory")
	}
}

func TestFormatModelAndThoughtDisplay(tst *testing.T) {
	if got := formatModelDisplay(`"gemini-pro-orchestrator-neon"`); got != "GEMINI-PRO-ORCHESTRATOR-NEON" {
		tst.Fatalf("formatModelDisplay quoted = %q", got)
	}
	if got := formatModelDisplay(`"provider/claude-sonnet-4-6"`); got != "CLAUDE-SONNET-4-6" {
		tst.Fatalf("formatModelDisplay prefixed = %q", got)
	}
	if got := formatModelDisplay(""); got != "" {
		tst.Fatalf("formatModelDisplay empty = %q", got)
	}
	if got := formatThoughtDisplay(`"high"`); got != "HIGH" {
		tst.Fatalf("formatThoughtDisplay quoted = %q", got)
	}
	if got := formatThoughtDisplay("low"); got != "LOW" {
		tst.Fatalf("formatThoughtDisplay plain = %q", got)
	}
	if got := formatThoughtDisplay(" "); got != "" {
		tst.Fatalf("formatThoughtDisplay blank = %q", got)
	}

	a, ch, _, member := policyTestApp(tst, nil)
	prof, err := a.channels.store.CreateMemberProfile(channels.MemberProfile{
		Name:         "DisplayBot",
		AgentKind:    "antigravity",
		Model:        `"gemini-pro-orchestrator-neon"`,
		ThoughtLevel: `"high"`,
		WorkDir:      member.WorkDir,
	})
	if err != nil {
		tst.Fatal(err)
	}
	a.refreshChannelsCache(ch.ID, ch.Topics[0].ID)
	a.openProfilesDMModal()
	a.channels.botDir.selectedKey = "prof:" + prof.ID
	tt := ui.NewTester(a.botDirectoryView, 900, 700)
	tt.Frame()
	if !tt.HasText("GEMINI-PRO-ORCHESTRATOR-NEON · HIGH") {
		tst.Fatalf("expected unquoted uppercased model & thought in bot directory detail; texts=%v", tt.Texts())
	}
	if tt.HasText(`"gemini-pro-orchestrator-neon"`) || tt.HasText(`"high"`) {
		tst.Fatalf("unexpected quoted raw value rendered; texts=%v", tt.Texts())
	}
}
