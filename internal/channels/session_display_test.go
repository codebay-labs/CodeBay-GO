package channels

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestChannelHiddenInAllLifecycleAndMainTopicRestore(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	mainID := ch.Topics[0].ID
	sub, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "standalone", Kind: TopicGeneral, Status: TopicOpen})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}
	base := time.Now().Add(-3 * time.Hour)
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderUser, Text: "main hello", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	before, err := st.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	rosterBefore := st.ChannelRosterVersion(ch.ID)
	if err := st.SetChannelHiddenInAll(ch.ID, true); err != nil {
		t.Fatalf("SetChannelHiddenInAll: %v", err)
	}
	hidden, err := st.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !hidden.HiddenInAll {
		t.Fatal("expected channel hidden in all")
	}
	if !hidden.UpdatedAt.Equal(before.UpdatedAt) || st.ChannelRosterVersion(ch.ID) != rosterBefore {
		t.Fatalf("hide mutated timestamp/roster: before=%+v after=%+v", before, hidden)
	}
	// Editing channel metadata must not clear the hidden flag.
	hidden.Name = "team renamed"
	updated, err := st.UpdateChannel(hidden)
	if err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	if !updated.HiddenInAll {
		t.Fatal("UpdateChannel cleared hidden_in_all")
	}
	if got, _ := st.GetChannel(ch.ID); !got.HiddenInAll {
		t.Fatal("hidden flag not persisted across UpdateChannel")
	}

	// A standalone sub-topic message must not restore the hidden group row.
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: sub.ID, SenderType: SenderUser, Text: "sub hello", CreatedAt: base.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetChannel(ch.ID); !got.HiddenInAll {
		t.Fatal("sub-topic message restored hidden group")
	}

	// Archived / system / channel_mcp main-topic messages must not restore it either.
	for _, msg := range []Message{
		{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderUser, Text: "archived", Status: MessageStatus("archived"), CreatedAt: base.Add(2 * time.Minute)},
		{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderSystem, Text: "system", CreatedAt: base.Add(3 * time.Minute)},
		{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderUser, Source: "channel_mcp", Text: "mcp", CreatedAt: base.Add(4 * time.Minute)},
	} {
		if _, err := st.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := st.GetChannel(ch.ID); !got.HiddenInAll {
		t.Fatal("non-user main-topic message restored hidden group")
	}

	// A fresh main-topic user message restores the group in All.
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderUser, Text: "new main", CreatedAt: base.Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetChannel(ch.ID); got.HiddenInAll {
		t.Fatal("main-topic message did not restore hidden group")
	}

	// DM hide/restore follows the same contract.
	dm, err := st.CreateDMChannel(Member{Handle: "bot", AgentKind: "codex", WorkDir: t.TempDir()}, "")
	if err != nil {
		t.Fatalf("CreateDMChannel: %v", err)
	}
	dmMain := dm.Topics[0].ID
	if _, err := st.AppendMessage(Message{ChannelID: dm.ID, TopicID: dmMain, SenderType: SenderUser, Text: "hi", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetChannelHiddenInAll(dm.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetChannel(dm.ID); !got.HiddenInAll {
		t.Fatal("DM not hidden")
	}
	if _, err := st.AppendMessage(Message{ChannelID: dm.ID, TopicID: dmMain, SenderType: SenderUser, Text: "again", CreatedAt: base.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetChannel(dm.ID); got.HiddenInAll {
		t.Fatal("DM message did not restore hidden DM")
	}

	if err := st.SetChannelHiddenInAll("missing", true); err != ErrNotFound {
		t.Fatalf("missing hide err = %v, want ErrNotFound", err)
	}
}

func TestSetTopicStatusPreservesUpdatedAtAndNormalizes(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "sort me", Kind: TopicBug, Status: TopicOpen})
	if err != nil {
		t.Fatal(err)
	}
	before, err := st.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTopicStatus(top.ID, TopicResolved); err != nil {
		t.Fatalf("SetTopicStatus resolved: %v", err)
	}
	got, err := st.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != TopicResolved {
		t.Fatalf("status = %q, want resolved", got.Status)
	}
	if !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("SetTopicStatus changed updated_at: %v -> %v", before.UpdatedAt, got.UpdatedAt)
	}
	if err := st.SetTopicStatus(top.ID, TopicStatus("unexpected")); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != TopicOpen {
		t.Fatalf("status = %q, want normalized open", got.Status)
	}
	if !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("reopen changed updated_at: %v", got.UpdatedAt)
	}
}

func TestOpenMigratesMissingMainTopicFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	mainID := ch.Topics[0].ID
	if _, err := st.db.Exec(`UPDATE channel_topics SET is_main=0 WHERE channel_id=?`, ch.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	top, err := st.GetTopic(mainID)
	if err != nil {
		t.Fatal(err)
	}
	if !top.IsMain {
		t.Fatal("Open did not migrate is_main for legacy channel")
	}
	// Idempotent second open.
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatalf("second reopen: %v", err)
	}
	defer st.Close()
	top, err = st.GetTopic(mainID)
	if err != nil || !top.IsMain {
		t.Fatalf("second reopen lost is_main: %+v err=%v", top, err)
	}
}

func TestChannelPreviewUsesOnlyMainTopicAndFiltersNoise(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	mainID := ch.Topics[0].ID
	sub, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "child", Kind: TopicGeneral, Status: TopicOpen})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-2 * time.Hour).Truncate(time.Millisecond)
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: mainID, SenderName: "Dev", SenderType: SenderMember, Text: "main message", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	// Newer standalone topic message must not become the channel preview.
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: sub.ID, SenderType: SenderUser, Text: "child message", CreatedAt: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	// Newer noise on the main topic must be skipped.
	for i, msg := range []Message{
		{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderUser, Text: "archived", Status: MessageStatus("archived")},
		{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderSystem, Text: "system"},
		{ChannelID: ch.ID, TopicID: mainID, SenderType: SenderUser, Source: "channel_mcp", Text: "mcp"},
	} {
		msg.CreatedAt = base.Add(time.Duration(2+i) * time.Minute)
		if _, err := st.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	previews, err := st.ListChannelPreviews()
	if err != nil {
		t.Fatalf("ListChannelPreviews: %v", err)
	}
	pv, ok := previews[ch.ID]
	if !ok || pv.Text != "main message" || pv.SenderName != "Dev" {
		t.Fatalf("preview = %+v ok=%v, want main message", pv, ok)
	}
	if !pv.CreatedAt.Equal(base) {
		t.Fatalf("preview time = %v, want %v", pv.CreatedAt, base)
	}

	// Topic previews must also skip archived/system/channel_mcp noise.
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, TopicID: sub.ID, SenderType: SenderMember, Text: "child visible", CreatedAt: base.Add(20 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for i, msg := range []Message{
		{ChannelID: ch.ID, TopicID: sub.ID, SenderType: SenderUser, Text: "archived", Status: MessageStatus("archived")},
		{ChannelID: ch.ID, TopicID: sub.ID, SenderType: SenderSystem, Text: "system"},
		{ChannelID: ch.ID, TopicID: sub.ID, SenderType: SenderUser, Source: "channel_mcp", Text: "mcp"},
	} {
		msg.CreatedAt = base.Add(time.Duration(21+i) * time.Minute)
		if _, err := st.AppendMessage(msg); err != nil {
			t.Fatal(err)
		}
	}
	items, err := st.TopicPreviews(context.Background())
	if err != nil {
		t.Fatalf("TopicPreviews: %v", err)
	}
	if got := items[sub.ID]; got.Text != "child visible" {
		t.Fatalf("sub topic preview = %+v, want child visible", got)
	}
}
