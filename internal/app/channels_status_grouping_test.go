package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestChannelStatusGroupingAssignmentReport(t *testing.T) {
	owner := publicationFixtureReply(100, 90, "dev")
	post := publicationFixtureReply(102, 77, "dev")
	post.Source, post.WorkAction, post.Text = "channel_mcp", "task_complete", "exact result"
	other := publicationFixtureReply(103, 77, "dev")
	user := publicationFixtureUser(101)
	evidence := []channels.WorkTurn{
		{ID: 100, Member: "dev", Trigger: 90, Group: "a"},
		{ID: 102, Member: "dev", Trigger: 77, Group: "a", PublicationTurn: 100},
		{ID: 103, Member: "dev", Trigger: 77, Group: "b"},
	}
	msgs := []channels.Message{owner, user, post, other}
	rows := buildChannelDisplayRows(msgs, evidence)
	if len(rows) != 3 || len(rows[0].extraPosts) != 1 || channelRowIndexForMessage(rows, post.ID) != 0 {
		t.Fatalf("assignment completion should fold into the actual turn, not the later prompt: %+v", rows)
	}
	if found, _ := channelRowMatches(channels.Channel{}, rows[0], "exact result"); !found {
		t.Fatal("folded record no longer searchable")
	}
	rows = buildChannelDisplayRows(msgs[1:], evidence)
	if len(rows) != 3 || rows[1].msg.ID != post.ID {
		t.Fatal("missing exact owner must not be guessed")
	}
	// A different sender or topic can never own the event.
	foreign := owner
	foreign.SenderID = "other"
	rows = buildChannelDisplayRows([]channels.Message{foreign, post}, evidence)
	if len(rows) != 2 {
		t.Fatal("foreign sender attached")
	}
}

func TestChannelStatusGroupingHistoricalLateCompletion(t *testing.T) {
	owner := publicationFixtureReply(10, 9, "dev")
	owner.Hop = 1
	progress := publicationFixtureReply(12, 9, "dev")
	progress.Source, progress.WorkAction, progress.Hop = "channel_mcp", "task_update", 1
	complete := progress
	complete.ID, complete.WorkAction = 13, "task_complete"
	laterPrompt := publicationFixtureUser(11)
	msgs := []channels.Message{owner, laterPrompt, progress, complete}
	// Historical schema has a stable group, but no PublicationTurn.
	turns := []channels.WorkTurn{
		{ID: 10, Member: "dev", Trigger: 9, Group: "old"},
		{ID: 12, Member: "dev", Trigger: 9, Group: "old"},
		{ID: 13, Member: "dev", Trigger: 9, Group: "old"},
	}
	rows := buildChannelDisplayRows(msgs, turns)
	if len(rows) != 2 || len(rows[0].extraPosts) != 2 || channelRowIndexForMessage(rows, 13) != 0 {
		t.Fatalf("late completion not folded into its historical reply: %+v", rows)
	}
	// The source response may have fallen outside the loaded history page.
	rows = buildChannelDisplayRows(msgs[1:], turns)
	if len(rows) != 2 || rows[1].msg.ID != 12 || len(rows[1].extraPosts) != 1 || channelRowIndexForMessage(rows, 13) != 1 {
		t.Fatalf("orphan records should remain reachable in one neutral batch: %+v", rows)
	}
}
