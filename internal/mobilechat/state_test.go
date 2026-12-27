package mobilechat

import (
	"errors"
	"testing"
)

func msgs(ids ...int64) []Message {
	out := make([]Message, 0, len(ids))
	for _, id := range ids {
		out = append(out, Message{ID: id, Sender: "Dev", Kind: KindMember, Text: "m", Status: StatusDone})
	}
	return out
}

func ids(list []Message) []int64 {
	out := make([]int64, 0, len(list))
	for _, m := range list {
		out = append(out, m.ID)
	}
	return out
}

func equalIDs(t *testing.T, got []Message, want []int64) {
	t.Helper()
	g := ids(got)
	if len(g) != len(want) {
		t.Fatalf("ids = %v, want %v", g, want)
	}
	for i := range g {
		if g[i] != want[i] {
			t.Fatalf("ids = %v, want %v", g, want)
		}
	}
}

func TestApplyLatestMergesAndUpdatesStatus(t *testing.T) {
	c := &Chat{}
	c.ApplyLatest(MessagesResponse{
		Messages: []Message{
			{ID: 2, Sender: "Dev", Kind: KindMember, Text: "partial", Status: StatusRunning},
			{ID: 1, Sender: "You", Kind: KindUser, Text: "hi", Status: StatusDone},
		},
		HasMore: true,
	})
	equalIDs(t, c.Messages, []int64{1, 2})
	if !c.Loaded || !c.HasMore {
		t.Fatalf("Loaded=%v HasMore=%v", c.Loaded, c.HasMore)
	}
	// Streaming update for ID 2 plus a new ID 3 and another duplicate.
	c.ApplyLatest(MessagesResponse{
		Messages: []Message{
			{ID: 3, Sender: "Dev", Kind: KindMember, Text: "new", Status: StatusDone},
			{ID: 2, Sender: "Dev", Kind: KindMember, Text: "final answer", Status: StatusDone},
			{ID: 2, Sender: "Dev", Kind: KindMember, Text: "final answer", Status: StatusDone},
		},
		HasMore: false,
	})
	equalIDs(t, c.Messages, []int64{1, 2, 3})
	if c.Messages[1].Text != "final answer" || c.Messages[1].Status != StatusDone {
		t.Fatalf("message 2 not updated: %+v", c.Messages[1])
	}
	if c.HasMore {
		t.Fatal("has_more should follow latest window before any older page")
	}
}

func TestOlderPagingAndHasMore(t *testing.T) {
	c := &Chat{}
	c.ApplyLatest(MessagesResponse{Messages: msgs(10, 11), HasMore: true})
	before, err := c.BeginOlder()
	if err != nil || before != 10 {
		t.Fatalf("BeginOlder() = %d, %v; want 10", before, err)
	}
	if _, err := c.BeginOlder(); !errors.Is(err, ErrOlderInFlight) {
		t.Fatalf("second BeginOlder() error = %v, want ErrOlderInFlight", err)
	}
	// Failure clears the flag and can be retried manually.
	boom := errors.New("boom")
	c.FailOlder(boom)
	if !c.LoadingOlder && errors.Is(c.OlderErr, boom) {
		// ok
	} else {
		t.Fatalf("FailOlder state: loading=%v err=%v", c.LoadingOlder, c.OlderErr)
	}
	before, err = c.BeginOlder()
	if err != nil || before != 10 {
		t.Fatalf("retry BeginOlder() = %d, %v", before, err)
	}
	c.ApplyOlder(MessagesResponse{Messages: msgs(8, 9), HasMore: true})
	equalIDs(t, c.Messages, []int64{8, 9, 10, 11})
	if c.LoadingOlder {
		t.Fatal("LoadingOlder should clear after ApplyOlder")
	}
	if before, err := c.BeginOlder(); err != nil || before != 8 {
		t.Fatalf("next BeginOlder() = %d, %v", before, err)
	}
	c.ApplyOlder(MessagesResponse{Messages: msgs(7), HasMore: false})
	equalIDs(t, c.Messages, []int64{7, 8, 9, 10, 11})
	if c.HasMore {
		t.Fatal("HasMore should be false after final page")
	}
	// A later latest-poll must not resurrect HasMore after paging back.
	c.ApplyLatest(MessagesResponse{Messages: msgs(11, 12), HasMore: true})
	equalIDs(t, c.Messages, []int64{7, 8, 9, 10, 11, 12})
	if c.HasMore {
		t.Fatal("latest poll must not overwrite HasMore after older pages were applied")
	}
	if _, err := c.BeginOlder(); !errors.Is(err, ErrNoOlder) {
		t.Fatalf("BeginOlder at start error = %v, want ErrNoOlder", err)
	}
}

func TestBeginOlderWithoutMessages(t *testing.T) {
	c := &Chat{HasMore: true}
	if _, err := c.BeginOlder(); !errors.Is(err, ErrNoOlder) {
		t.Fatalf("BeginOlder() error = %v, want ErrNoOlder", err)
	}
}

func TestSendDraftLifecycle(t *testing.T) {
	c := &Chat{}
	c.SetDraft("  hello  ")
	sent, err := c.BeginSend(c.Draft)
	if err != nil || sent != "hello" {
		t.Fatalf("BeginSend() = %q, %v", sent, err)
	}
	if _, err := c.BeginSend("another"); !errors.Is(err, ErrSendInFlight) {
		t.Fatalf("duplicate send error = %v, want ErrSendInFlight", err)
	}
	// Failure keeps the draft and records the error.
	netErr := errors.New("offline")
	if cleared := c.FinishSend(sent, netErr); cleared {
		t.Fatal("failed send must not clear draft")
	}
	if c.Draft != "  hello  " || !errors.Is(c.SendErr, netErr) || c.Sending {
		t.Fatalf("state after failed send: draft=%q err=%v sending=%v", c.Draft, c.SendErr, c.Sending)
	}
	// Retry succeeds and clears the unchanged draft.
	sent, err = c.BeginSend(c.Draft)
	if err != nil {
		t.Fatal(err)
	}
	if c.SendErr != nil {
		t.Fatal("BeginSend should clear previous error")
	}
	if cleared := c.FinishSend(sent, nil); !cleared || c.Draft != "" || c.SendErr != nil {
		t.Fatalf("state after success: cleared=%v draft=%q err=%v", cleared, c.Draft, c.SendErr)
	}
}

func TestSendKeepsDraftEditedInFlight(t *testing.T) {
	c := &Chat{}
	c.SetDraft("first")
	sent, err := c.BeginSend(c.Draft)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDraft("first\nsecond line")
	if cleared := c.FinishSend(sent, nil); cleared {
		t.Fatal("draft changed in flight must not be cleared")
	}
	if c.Draft != "first\nsecond line" {
		t.Fatalf("draft = %q", c.Draft)
	}
}

func TestSendValidation(t *testing.T) {
	c := &Chat{}
	if _, err := c.BeginSend("   "); !errors.Is(err, ErrEmptyMessage) {
		t.Fatalf("empty send error = %v", err)
	}
	if c.Sending {
		t.Fatal("invalid send must not claim the send slot")
	}
}

func TestChatsAreIsolatedPerGroupAndTopic(t *testing.T) {
	m := NewManager()
	a := m.Chat("g1", "t1")
	b := m.Chat("g1", "t2")
	c := m.Chat("g2", "t1")
	if a == b || a == c || b == c {
		t.Fatal("chats must be distinct per group+topic")
	}
	a.ApplyLatest(MessagesResponse{Messages: []Message{{ID: 1, Sender: "A", Kind: KindSystem, Text: "a", Status: StatusDone}}})
	b.ApplyLatest(MessagesResponse{Messages: []Message{{ID: 1, Sender: "B", Kind: KindSystem, Text: "b", Status: StatusDone}}})
	if a.Messages[0].Text != "a" || b.Messages[0].Text != "b" {
		t.Fatal("messages leaked across topics")
	}
	a.SetDraft("draft a")
	b.SetDraft("draft b")
	if a.Draft != "draft a" || b.Draft != "draft b" {
		t.Fatal("drafts leaked across topics")
	}
	if m.Chat("g1", "t1") != a {
		t.Fatal("Chat must return the same instance for the same key")
	}
}

func TestManagerGroupsTopicsMembers(t *testing.T) {
	m := NewManager()
	m.SetGroups([]Group{{ID: "g1", Name: "Group", Members: []Member{{Handle: "dev", Name: "Dev"}}}})
	if g, ok := m.Group("g1"); !ok || g.Name != "Group" {
		t.Fatalf("Group() = %+v, %v", g, ok)
	}
	members := m.Members("g1")
	if len(members) != 1 || members[0].Handle != "dev" {
		t.Fatalf("Members() = %+v", members)
	}
	members[0].Handle = "mutated"
	if got, _ := m.Group("g1"); got.Members[0].Handle != "dev" {
		t.Fatal("Groups/Members must return copies")
	}
	m.SetTopics("g1", []Topic{{ID: "t1", Title: "One"}})
	m.AddTopic("g1", Topic{ID: "t2", Title: "Two"})
	topics := m.Topics("g1")
	if len(topics) != 2 || topics[0].ID != "t2" || topics[1].ID != "t1" {
		t.Fatalf("Topics() = %+v", topics)
	}
	m.AddTopic("g1", Topic{ID: "t1", Title: "One renamed"})
	if original, _ := m.Topic("g1", "t1"); original.Title != "One renamed" {
		t.Fatalf("AddTopic did not update existing topic: %+v", original)
	}
	if len(m.Topics("g1")) != 2 {
		t.Fatal("AddTopic duplicated existing topic")
	}
}
