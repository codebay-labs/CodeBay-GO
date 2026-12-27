package channels

import (
	"context"
	"errors"
	"testing"
	"time"
)

type archiveTestDriver struct{}

func (archiveTestDriver) SendTurn(context.Context, TurnRequest) error { return nil }
func (archiveTestDriver) CancelMember(string, string, string)         {}
func (archiveTestDriver) CloseMember(string, string, string)          {}

func TestArchiveAndClearTopic(t *testing.T) {
	st := openTestStore(t)
	hub := NewHub(st, archiveTestDriver{}, nil)
	ch, err := st.CreateChannel(Channel{ProjectKey: "demo", Name: "team-dev"})
	if err != nil {
		t.Fatal(err)
	}
	main, ok := ch.MainTopic()
	if !ok {
		t.Fatal("main topic missing")
	}
	member, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "dev-a", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	if _, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: SenderUser, SenderName: "User One",
		Text: "  hello\nworld  ", Status: MessageDone, CreatedAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: SenderMember, SenderID: member.ID,
		SenderName: member.Label(), Text: "second message", Status: MessageDone, CreatedAt: base.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMessage(Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: SenderUser, SenderName: "User One",
		Text: "third message", Status: MessageDone, CreatedAt: base.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateTopicMemberSession(main.ID, member.ID, "sess-archive"); err != nil {
		t.Fatal(err)
	}

	arc, err := hub.ArchiveAndClearTopic(ch.ID, main.ID, "Release Backup")
	if err != nil {
		t.Fatal(err)
	}
	if arc.ID == "" || arc.ChannelID != ch.ID || arc.TopicID != main.ID || arc.TopicTitle != main.Title || arc.Title != "Release Backup" {
		t.Fatalf("unexpected archive metadata: %+v", arc)
	}
	if arc.MessageCount != 3 || arc.Preview != "hello world" || !arc.FirstAt.Equal(base) || !arc.LastAt.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("unexpected archive summary: %+v", arc)
	}

	active, err := st.ListTopicMessages(main.ID, 0)
	if err != nil || len(active) != 0 {
		t.Fatalf("active messages not cleared: %v err=%v", active, err)
	}
	sid, _, err := st.GetTopicMemberState(main.ID, member.ID)
	if err != nil || sid != "" {
		t.Fatalf("member session state not cleared: %q err=%v", sid, err)
	}

	archives, err := st.ListTopicArchives(ch.ID)
	if err != nil || len(archives) != 1 {
		t.Fatalf("ListTopicArchives = %+v err=%v, want 1", archives, err)
	}
	if got := archives[0]; got.MessageCount != 3 || got.Preview != "hello world" ||
		got.FirstAt.UnixMilli() != base.UnixMilli() || got.LastAt.UnixMilli() != base.Add(2*time.Minute).UnixMilli() ||
		len(got.Messages) != 0 {
		t.Fatalf("unexpected listed archive: %+v", got)
	}
	updated, err := st.GetChannel(ch.ID)
	if err != nil || updated.ArchiveCount != 1 {
		t.Fatalf("ArchiveCount = %d err=%v, want 1", updated.ArchiveCount, err)
	}
	all, err := st.ListChannels()
	if err != nil {
		t.Fatal(err)
	}
	foundCount := false
	for _, item := range all {
		if item.ID == ch.ID && item.ArchiveCount == 1 {
			foundCount = true
		}
	}
	if !foundCount {
		t.Fatalf("ListChannels missing ArchiveCount: %+v", all)
	}

	full, err := st.GetTopicArchive(arc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Messages) != 3 {
		t.Fatalf("archived messages = %d, want 3", len(full.Messages))
	}
	if full.Messages[0].Text != "  hello\nworld  " || full.Messages[1].Text != "second message" || full.Messages[2].Text != "third message" {
		t.Fatalf("archived messages changed: %+v", full.Messages)
	}

	emptyArc, err := hub.ArchiveAndClearTopic(ch.ID, main.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if emptyArc.ID != "" || emptyArc.MessageCount != 0 {
		t.Fatalf("empty topic should not create an archive: %+v", emptyArc)
	}
	archives, err = st.ListTopicArchives(ch.ID)
	if err != nil || len(archives) != 1 {
		t.Fatalf("empty clear created duplicate archive: %+v err=%v", archives, err)
	}

	chID, err := st.DeleteTopicArchive(arc.ID)
	if err != nil || chID != ch.ID {
		t.Fatalf("DeleteTopicArchive = %q err=%v", chID, err)
	}
	if got := st.CountTopicArchives(ch.ID); got != 0 {
		t.Fatalf("CountTopicArchives = %d, want 0", got)
	}
	updated, err = st.GetChannel(ch.ID)
	if err != nil || updated.ArchiveCount != 0 {
		t.Fatalf("ArchiveCount after delete = %d err=%v", updated.ArchiveCount, err)
	}
	if _, err := st.GetTopicArchive(arc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTopicArchive after delete = %v, want ErrNotFound", err)
	}
	if _, err := hub.ArchiveAndClearTopic(ch.ID, "missing-topic", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ArchiveAndClearTopic missing topic = %v, want ErrNotFound", err)
	}
}
