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

	// Updating handle persists cleanly.
	profs[0].Handle = "boss-handle"
	updated, err := st.UpdateMemberProfile(profs[0])
	if err != nil || updated.Handle != "boss-handle" {
		t.Fatalf("UpdateMemberProfile handle failed: %+v err=%v", updated, err)
	}
	dm2, err := st.FindOrCreateDMByProfile(updated)
	if err != nil || dm2.ID != dm.ID {
		t.Fatalf("expected FindOrCreateDMByProfile to reuse DM %s, got %s err=%v", dm.ID, dm2.ID, err)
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
