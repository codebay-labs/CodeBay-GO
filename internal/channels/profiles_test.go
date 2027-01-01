package channels

import "testing"

func TestMemberProfilesSyncOverrideAndDeleteFreeze(t *testing.T) {
	st := openTestStore(t)
	ch1, err := st.CreateChannel(Channel{ProjectKey: "p1", Name: "群一"})
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := st.CreateChannel(Channel{ProjectKey: "p2", Name: "群二"})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := st.AddMember(Member{
		ChannelID: ch1.ID, Handle: "dev", DisplayName: "主力开发", AgentKind: "claudeCode",
		Model: "opus", WorkDir: "/repo-1", Role: "写代码", Persona: "原人设", Skills: []string{"go"},
		CompactPercent: 80, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	prof, bound1, err := st.PromoteMemberToProfile(m1.ID, "主力开发")
	if err != nil || bound1.ProfileID != prof.ID || prof.CompactPercent != 80 {
		t.Fatalf("promote failed: %+v prof=%+v %v", bound1, prof, err)
	}

	// Second channel imports the profile with local WorkDir and CompactPercent overrides.
	m2, err := st.AddMember(Member{
		ChannelID: ch2.ID, Handle: "dev", DisplayName: "主力开发", AgentKind: "claudeCode",
		WorkDir: "/repo-2", CompactPercent: 60, ProfileID: prof.ID,
		ProfileOverrides: map[string]bool{"work_dir": true, "compact_percent": true},
		Enabled:          true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ov := ComputeProfileOverrides(m2, prof); !ov["work_dir"] || !ov["compact_percent"] {
		t.Fatalf("expected work_dir and compact_percent overrides, got %+v", ov)
	}
	ver1 := st.ChannelRosterVersion(ch1.ID)
	ver2 := st.ChannelRosterVersion(ch2.ID)

	// Updating the profile syncs non-overridden fields and bumps roster_version on both channels.
	prof.Persona = "新人设v2"
	prof.Model = "sonnet"
	prof.WorkDir = "/repo-new"
	prof.CompactPercent = 90
	if _, err := st.UpdateMemberProfile(prof); err != nil {
		t.Fatal(err)
	}
	if st.ChannelRosterVersion(ch1.ID) <= ver1 || st.ChannelRosterVersion(ch2.ID) <= ver2 {
		t.Fatal("expected roster_version bump on referencing channels")
	}
	got1, _ := st.GetMember(m1.ID)
	got2, _ := st.GetMember(m2.ID)
	if got1.Persona != "新人设v2" || got1.Model != "sonnet" || got1.WorkDir != "/repo-new" || got1.CompactPercent != 90 {
		t.Fatalf("m1 did not sync profile: %+v", got1)
	}
	if got2.Persona != "新人设v2" || got2.Model != "sonnet" || got2.WorkDir != "/repo-2" || got2.CompactPercent != 60 {
		t.Fatalf("m2 override broken: %+v", got2)
	}

	// DeleteMemberProfile freezes resolved values onto channel_members and unbinds profile_id.
	if err := st.DeleteMemberProfile(prof.ID); err != nil {
		t.Fatal(err)
	}
	frozen1, _ := st.GetMember(m1.ID)
	frozen2, _ := st.GetMember(m2.ID)
	if frozen1.ProfileID != "" || frozen1.Persona != "新人设v2" || frozen1.Model != "sonnet" || frozen1.CompactPercent != 90 {
		t.Fatalf("m1 not frozen on delete: %+v", frozen1)
	}
	if frozen2.ProfileID != "" || frozen2.Persona != "新人设v2" || frozen2.WorkDir != "/repo-2" || frozen2.CompactPercent != 60 {
		t.Fatalf("m2 not frozen on delete: %+v", frozen2)
	}

	// Invalid thresholds normalize to 0 (off) across member and profile writes.
	bad, err := st.AddMember(Member{
		ChannelID: ch1.ID, Handle: "norm", AgentKind: "claudeCode", WorkDir: "/repo-3", CompactPercent: 100, Enabled: true,
	})
	if err != nil || bad.CompactPercent != 0 {
		t.Fatalf("expected CompactPercent=100 normalized to 0, got %+v err=%v", bad, err)
	}
	bad.CompactPercent = -5
	if bad, _, err = st.UpdateMember(bad); err != nil || bad.CompactPercent != 0 {
		t.Fatalf("expected CompactPercent=-5 normalized to 0, got %+v err=%v", bad, err)
	}
	chs, err := st.ListChannels()
	if err != nil || len(chs) == 0 {
		t.Fatalf("ListChannels failed: %v", err)
	}
	found := false
	for _, ch := range chs {
		for _, m := range ch.Members {
			if m.ID == frozen1.ID {
				found = true
				if m.CompactPercent != 90 {
					t.Fatalf("ListChannels dropped compact_percent: %+v", m)
				}
			}
		}
	}
	if !found {
		t.Fatalf("frozen1 not found in ListChannels")
	}
}

func TestMemberBillionContextPersistenceProfileAndEndpointChanged(t *testing.T) {
	st := openTestStore(t)
	ch1, err := st.CreateChannel(Channel{ProjectKey: "p1", Name: "群一"})
	if err != nil {
		t.Fatal(err)
	}
	ch2, err := st.CreateChannel(Channel{ProjectKey: "p2", Name: "群二"})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := st.AddMember(Member{
		ChannelID: ch1.ID, Handle: "dev", AgentKind: "claudeCode",
		WorkDir: "/repo-1", BillionContext: true, Enabled: true,
	})
	if err != nil || !m1.BillionContext {
		t.Fatalf("AddMember BillionContext failed: %+v err=%v", m1, err)
	}
	if !m1.EndpointChanged(Member{AgentKind: m1.AgentKind, Remote: m1.Remote, WorkDir: m1.WorkDir, BillionContext: false}) {
		t.Fatal("expected toggling BillionContext to trigger EndpointChanged")
	}
	prof, _, err := st.PromoteMemberToProfile(m1.ID, "长上下文开发")
	if err != nil || !prof.BillionContext {
		t.Fatalf("PromoteMemberToProfile lost BillionContext: %+v err=%v", prof, err)
	}
	m2, err := st.AddMember(Member{
		ChannelID: ch2.ID, Handle: "dev", AgentKind: "claudeCode",
		WorkDir: "/repo-2", BillionContext: false, ProfileID: prof.ID,
		ProfileOverrides: map[string]bool{"billion_context": true},
		Enabled:          true,
	})
	if err != nil || m2.BillionContext {
		t.Fatalf("expected local BillionContext override=false, got %+v err=%v", m2, err)
	}
	if ov := ComputeProfileOverrides(m2, prof); !ov["billion_context"] {
		t.Fatalf("expected billion_context override, got %+v", ov)
	}
	if err := st.DeleteMemberProfile(prof.ID); err != nil {
		t.Fatal(err)
	}
	got1, _ := st.GetMember(m1.ID)
	got2, _ := st.GetMember(m2.ID)
	if !got1.BillionContext || got2.BillionContext {
		t.Fatalf("freeze broken: got1=%v got2=%v", got1.BillionContext, got2.BillionContext)
	}
}

func TestMemberProfileHandleAndEnsureAllMembersHaveProfiles(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "p1", Name: "群一"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMember(Member{
		ChannelID: ch.ID, Handle: "codex-boss", DisplayName: "大佬", AgentKind: "codex",
		WorkDir: "/repo-1", Role: "评审", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dm, err := st.CreateDMChannel(Member{
		Handle: "codex-boss", DisplayName: "大佬", AgentKind: "codex",
		WorkDir: "/repo-1", Role: "评审", Enabled: true,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureAllMembersHaveProfiles(); err != nil {
		t.Fatalf("EnsureAllMembersHaveProfiles failed: %v", err)
	}
	profs, err := st.ListMemberProfiles()
	if err != nil || len(profs) != 1 {
		t.Fatalf("expected 1 unified profile, got %+v err=%v", profs, err)
	}
	if profs[0].Handle != "codex-boss" || profs[0].Name != "大佬" {
		t.Fatalf("unexpected profile handle/name: %+v", profs[0])
	}
	gotM, err := st.GetMember(m.ID)
	if err != nil || gotM.ProfileID != profs[0].ID {
		t.Fatalf("expected group member linked to %s, got %+v err=%v", profs[0].ID, gotM, err)
	}
	gotDM, err := st.GetChannel(dm.ID)
	if err != nil || gotDM.DMProfileID != profs[0].ID {
		t.Fatalf("expected DM channel linked to %s, got dm_profile_id=%q err=%v", profs[0].ID, gotDM.DMProfileID, err)
	}
	dmMem, _ := gotDM.DMMember()
	if dmMem.ProfileID != profs[0].ID {
		t.Fatalf("expected DM member linked to %s, got %+v", profs[0].ID, dmMem)
	}

	// Handle is immutable once assigned; trying to change it returns ErrHandleImmutable.
	origHandle := profs[0].Handle
	profs[0].Handle = "boss-handle"
	if _, err := st.UpdateMemberProfile(profs[0]); err != ErrHandleImmutable {
		t.Fatalf("expected ErrHandleImmutable when changing profile handle, got %v", err)
	}
	reloadedProf, err := st.GetMemberProfile(profs[0].ID)
	if err != nil || reloadedProf.Handle != origHandle {
		t.Fatalf("profile handle changed despite error: got %q want %q err=%v", reloadedProf.Handle, origHandle, err)
	}
	dm2, err := st.FindOrCreateDMByProfile(reloadedProf)
	if err != nil || dm2.ID != dm.ID {
		t.Fatalf("expected FindOrCreateDMByProfile to reuse DM %s, got %s err=%v", dm.ID, dm2.ID, err)
	}

	// After unlinking, subsequent EnsureAllMembersHaveProfiles calls (restarts)
	// must NOT rebind the independent member.
	if _, err := st.UnlinkAllProfileMembers(reloadedProf.ID); err != nil {
		t.Fatalf("UnlinkAllProfileMembers failed: %v", err)
	}
	if err := st.EnsureAllMembersHaveProfiles(); err != nil {
		t.Fatalf("second EnsureAllMembersHaveProfiles failed: %v", err)
	}
	unlinkedM, _ := st.GetMember(m.ID)
	unlinkedDM, _ := st.GetChannel(dm.ID)
	if unlinkedM.ProfileID != "" || unlinkedDM.DMProfileID != "" {
		t.Fatalf("expected members to stay unlinked after restart backfill, got m.ProfileID=%q dm.DMProfileID=%q", unlinkedM.ProfileID, unlinkedDM.DMProfileID)
	}
}

func TestProfileRenameUpdatesDMChannelName(t *testing.T) {
	st := openTestStore(t)
	prof, err := st.CreateMemberProfile(MemberProfile{
		Name:      "OldBotName",
		AgentKind: "claude",
		WorkDir:   "/repo-demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	dm, err := st.FindOrCreateDMByProfile(prof)
	if err != nil {
		t.Fatal(err)
	}
	if dm.Name != "OldBotName" {
		t.Fatalf("initial DM name = %q, want OldBotName", dm.Name)
	}

	prof.Name = "NewBotName"
	if _, err := st.UpdateMemberProfile(prof); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetChannel(dm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "NewBotName" {
		t.Fatalf("DM name after profile rename = %q, want NewBotName", got.Name)
	}
	list, err := st.ListChannels()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ch := range list {
		if ch.ID == dm.ID {
			found = true
			if ch.Name != "NewBotName" {
				t.Fatalf("listed DM name after profile rename = %q, want NewBotName", ch.Name)
			}
		}
	}
	if !found {
		t.Fatal("renamed DM missing from ListChannels")
	}

	// A per-channel display_name override keeps its own title while the profile
	// keeps changing underneath.
	dmMem, ok := got.DMMember()
	if !ok {
		t.Fatal("DM member missing")
	}
	dmMem.DisplayName = "LocalDMBot"
	dmMem.ProfileOverrides = map[string]bool{"display_name": true}
	if _, _, err := st.UpdateMember(dmMem); err != nil {
		t.Fatal(err)
	}
	prof.Name = "RenamedAgainBot"
	if _, err := st.UpdateMemberProfile(prof); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetChannel(dm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "LocalDMBot" {
		t.Fatalf("DM name with local override = %q, want LocalDMBot", got.Name)
	}

	// Even a cached channel row left stale from before this fix resolves to the
	// member's current label on read.
	if _, err := st.db.Exec(`UPDATE channels SET name=? WHERE id=?`, "StaleOldName", dm.ID); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetChannel(dm.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "LocalDMBot" {
		t.Fatalf("stale DM row resolved to %q, want LocalDMBot", got.Name)
	}
	list, err = st.ListChannels()
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range list {
		if ch.ID == dm.ID && ch.Name != "LocalDMBot" {
			t.Fatalf("listed stale DM row resolved to %q, want LocalDMBot", ch.Name)
		}
	}
}

func TestHandleAutoGenerationAndImmutability(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "my-app", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMember(Member{
		ChannelID: ch.ID, DisplayName: "Dev One", AgentKind: "claudeCode",
		WorkDir: "/repo/my-app", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Handle) < 5 || m.Handle[:4] != "bot-" {
		t.Fatalf("expected auto-generated bot-* handle, got %q", m.Handle)
	}
	origHandle := m.Handle
	m.Handle = "renamed-handle"
	if _, _, err := st.UpdateMember(m); err != ErrHandleImmutable {
		t.Fatalf("expected ErrHandleImmutable on member update, got %v", err)
	}
	m.Handle = origHandle
	m.DisplayName = "Dev Renamed"
	updated, _, err := st.UpdateMember(m)
	if err != nil || updated.Handle != origHandle || updated.DisplayName != "Dev Renamed" {
		t.Fatalf("display name update failed: %+v err=%v", updated, err)
	}

	prof, err := st.CreateMemberProfile(MemberProfile{
		Name: "Architect", AgentKind: "codex", WorkDir: "/repo/my-app",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(prof.Handle) < 5 || prof.Handle[:4] != "bot-" {
		t.Fatalf("expected auto-generated profile bot-* handle, got %q", prof.Handle)
	}
	dup, err := st.DuplicateMemberProfile(prof.ID, " (Copy)")
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID == prof.ID || dup.Handle == prof.Handle {
		t.Fatalf("duplicate profile must get new ID and handle: orig=%+v dup=%+v", prof, dup)
	}
	prof.Handle = "other-handle"
	if _, err := st.UpdateMemberProfile(prof); err != ErrHandleImmutable {
		t.Fatalf("expected ErrHandleImmutable on profile update, got %v", err)
	}
}

func TestComputeProfileOverridesNoGhostsAndAutoRecompute(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "my-app", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	prof, err := st.CreateMemberProfile(MemberProfile{
		Name: "Helper", AgentKind: "claudeCode", WorkDir: "", SkillMode: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMember(Member{
		ChannelID: ch.ID, DisplayName: "Helper", AgentKind: "claudeCode",
		WorkDir: "/repo/my-app", SkillMode: SkillAuto, ProfileID: prof.ID, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ProfileOverrides) != 0 {
		t.Fatalf("empty profile work_dir and auto skill_mode must not create ghost overrides: %+v", m.ProfileOverrides)
	}
	// Quick toggle updates without caller setting ProfileOverrides must still persist overrides.
	m.AutoApprove = true
	m.SkillMode = SkillManual
	m.Skills = []string{"lint"}
	updated, _, err := st.UpdateMember(m)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.ProfileOverrides["auto_approve"] || !updated.ProfileOverrides["skill_mode"] || !updated.ProfileOverrides["skills"] {
		t.Fatalf("expected auto-recomputed overrides, got %+v", updated.ProfileOverrides)
	}
	if !updated.AutoApprove || updated.SkillMode != SkillManual || len(updated.Skills) != 1 {
		t.Fatalf("quick toggle values were washed out by profile: %+v", updated)
	}
	// Updating profile must keep local overrides intact.
	prof.AutoApprove = false
	prof.SkillMode = SkillAuto
	if _, err := st.UpdateMemberProfile(prof); err != nil {
		t.Fatal(err)
	}
	reloaded, _ := st.GetMember(m.ID)
	if !reloaded.AutoApprove || reloaded.SkillMode != SkillManual {
		t.Fatalf("profile update overwrote local overrides: %+v", reloaded)
	}
}

func TestProfileCascadeResetSyncUnlinkAndDeleteDMProfile(t *testing.T) {
	st := openTestStore(t)
	prof, err := st.CreateMemberProfile(MemberProfile{
		Name: "Worker", AgentKind: "claudeCode", WorkDir: "/repo/one", Role: "v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := st.CreateChannel(Channel{ProjectKey: "my-app", Name: "group"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMember(Member{
		ChannelID: ch.ID, DisplayName: "Worker", AgentKind: "claudeCode",
		WorkDir: "/repo/one", Role: "v1", ProfileID: prof.ID, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	dm, err := st.FindOrCreateDMByProfile(prof)
	if err != nil {
		t.Fatal(err)
	}
	dmMem, _ := dm.DMMember()
	if err := st.UpdateTopicMemberSession(ch.Topics[0].ID, m.ID, "sess-1"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateTopicMemberSession(dm.Topics[0].ID, dmMem.ID, "sess-dm"); err != nil {
		t.Fatal(err)
	}
	st.setQuotaCooldown(m.ID, "quota")

	// Non-endpoint profile edit bumps config_version without clearing session.
	prof.Role = "v2"
	_, affected, err := st.UpdateMemberProfileWithEffects(prof)
	if err != nil || len(affected) != 2 {
		t.Fatalf("expected 2 affected members, got %d err=%v", len(affected), err)
	}
	for _, eff := range affected {
		if eff.EndpointChanged {
			t.Fatalf("role-only change must not mark endpoint changed: %+v", eff)
		}
	}
	if sid, _, _ := st.GetTopicMemberState(ch.Topics[0].ID, m.ID); sid != "sess-1" {
		t.Fatalf("role change cleared session unexpectedly: %q", sid)
	}

	// Endpoint change (BillionContext) resets topic session state and clears quota cooldown.
	prof.BillionContext = true
	_, affected, err = st.UpdateMemberProfileWithEffects(prof)
	if err != nil || len(affected) != 2 {
		t.Fatalf("expected 2 affected members on bili change, got %d err=%v", len(affected), err)
	}
	for _, eff := range affected {
		if !eff.EndpointChanged {
			t.Fatalf("billion_context change must mark endpoint changed: %+v", eff)
		}
	}
	if sid, _, _ := st.GetTopicMemberState(ch.Topics[0].ID, m.ID); sid != "" {
		t.Fatalf("expected group session cleared on endpoint change, got %q", sid)
	}
	if sid, _, _ := st.GetTopicMemberState(dm.Topics[0].ID, dmMem.ID); sid != "" {
		t.Fatalf("expected DM session cleared on endpoint change, got %q", sid)
	}
	var quotaCount int
	if err := st.db.QueryRow(`SELECT COUNT(1) FROM channel_member_quota WHERE member_id=?`, m.ID).Scan(&quotaCount); err != nil || quotaCount != 0 {
		t.Fatalf("expected quota cooldown cleared on endpoint change, got %d err=%v", quotaCount, err)
	}

	// Unlinking a single DM member clears channels.dm_profile_id.
	dmMemReloaded, _ := st.GetMember(dmMem.ID)
	dmMemReloaded.ProfileID = ""
	if _, _, err := st.UpdateMember(dmMemReloaded); err != nil {
		t.Fatal(err)
	}
	dmAfter, _ := st.GetChannel(dm.ID)
	if dmAfter.DMProfileID != "" {
		t.Fatalf("expected dm_profile_id cleared when DM member unlinked, got %q", dmAfter.DMProfileID)
	}

	// DeleteMemberProfileWithChannels freezes group member and clears any remaining dm_profile_id.
	dm2, err := st.FindOrCreateDMByProfile(prof)
	if err != nil || dm2.ID == dm.ID {
		t.Fatalf("expected a new DM for profile after unlink, got dm2=%s dm=%s err=%v", dm2.ID, dm.ID, err)
	}
	chIDs, err := st.DeleteMemberProfileWithChannels(prof.ID)
	if err != nil || len(chIDs) != 2 {
		t.Fatalf("expected 2 affected channels on delete, got %v err=%v", chIDs, err)
	}
	dm2After, _ := st.GetChannel(dm2.ID)
	mAfter, _ := st.GetMember(m.ID)
	if dm2After.DMProfileID != "" || mAfter.ProfileID != "" || !mAfter.BillionContext || mAfter.Role != "v2" {
		t.Fatalf("delete freeze/cleanup failed: dm2=%q member=%+v", dm2After.DMProfileID, mAfter)
	}
}

func TestMentionAndPromptWithGeneratedHandle(t *testing.T) {
	members := []Member{
		{ID: "m1", Handle: "bot-111111", DisplayName: "Dev", Enabled: true},
		{ID: "m2", Handle: "bot-222222", DisplayName: "Dev", Enabled: true},
	}
	hits := ExtractMentions("@bot-222222 please check", members, "bot-111111")
	if len(hits) != 1 || hits[0].ID != "m2" {
		t.Fatalf("expected exact handle self-exclusion to keep m2, got %+v", hits)
	}
	got := formatSender(Message{
		SenderType:   SenderMember,
		SenderName:   "Dev",
		SenderHandle: "bot-222222",
	})
	if got != "Dev (@bot-222222, local)" {
		t.Fatalf("formatSender = %q, want %q", got, "Dev (@bot-222222, local)")
	}
}
