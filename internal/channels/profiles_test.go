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
		Model: "opus", WorkDir: "/repo-1", Role: "写代码", Persona: "原人设", Skills: []string{"go"}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	prof, bound1, err := st.PromoteMemberToProfile(m1.ID, "主力开发")
	if err != nil || bound1.ProfileID != prof.ID {
		t.Fatalf("promote failed: %+v %v", bound1, err)
	}

	// Second channel imports the profile with a local WorkDir override.
	m2, err := st.AddMember(Member{
		ChannelID: ch2.ID, Handle: "dev", DisplayName: "主力开发", AgentKind: "claudeCode",
		WorkDir: "/repo-2", ProfileID: prof.ID,
		ProfileOverrides: map[string]bool{"work_dir": true},
		Enabled:          true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ver1 := st.ChannelRosterVersion(ch1.ID)
	ver2 := st.ChannelRosterVersion(ch2.ID)

	// Updating the profile syncs non-overridden fields and bumps roster_version on both channels.
	prof.Persona = "新人设v2"
	prof.Model = "sonnet"
	prof.WorkDir = "/repo-new"
	if _, err := st.UpdateMemberProfile(prof); err != nil {
		t.Fatal(err)
	}
	if st.ChannelRosterVersion(ch1.ID) <= ver1 || st.ChannelRosterVersion(ch2.ID) <= ver2 {
		t.Fatal("expected roster_version bump on referencing channels")
	}
	got1, _ := st.GetMember(m1.ID)
	got2, _ := st.GetMember(m2.ID)
	if got1.Persona != "新人设v2" || got1.Model != "sonnet" || got1.WorkDir != "/repo-new" {
		t.Fatalf("m1 did not sync profile: %+v", got1)
	}
	if got2.Persona != "新人设v2" || got2.Model != "sonnet" || got2.WorkDir != "/repo-2" {
		t.Fatalf("m2 override broken: %+v", got2)
	}

	// DeleteMemberProfile freezes resolved values onto channel_members and unbinds profile_id.
	if err := st.DeleteMemberProfile(prof.ID); err != nil {
		t.Fatal(err)
	}
	frozen1, _ := st.GetMember(m1.ID)
	frozen2, _ := st.GetMember(m2.ID)
	if frozen1.ProfileID != "" || frozen1.Persona != "新人设v2" || frozen1.Model != "sonnet" {
		t.Fatalf("m1 not frozen on delete: %+v", frozen1)
	}
	if frozen2.ProfileID != "" || frozen2.Persona != "新人设v2" || frozen2.WorkDir != "/repo-2" {
		t.Fatalf("m2 not frozen on delete: %+v", frozen2)
	}
}
