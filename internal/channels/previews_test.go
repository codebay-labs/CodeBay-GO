package channels

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestMobileTopicPreviews(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "chat.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.CreateChannel(Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	id := ch.Topics[0].ID
	for _, text := range []string{"first", strings.Repeat("文", 150), "archived"} {
		msg, err := store.AppendMessage(Message{ChannelID: ch.ID, TopicID: id, SenderType: "user", Text: text})
		if err != nil {
			t.Fatal(err)
		}
		if text == "archived" {
			if _, err := store.db.Exec("UPDATE channel_messages SET status='archived' WHERE id=?", msg.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	items, err := store.TopicPreviews(context.Background())
	if err != nil || items[id].Text != strings.Repeat("文", 120) || items[id].CreatedAt <= 0 {
		t.Fatal(items, err)
	}
}
