package channels

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestStoreMessageImagesRoundtrip(t *testing.T) {
	st := openTestStore(t)
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "图片频道"})
	if err != nil {
		t.Fatal(err)
	}
	imgs := []acp.Image{
		{MimeType: "image/png", Data: "aGk="},
		{MimeType: "image/jpeg", Data: "/9j/4AAQ"},
	}
	sent, err := st.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "看图", Images: imgs})
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range [][]Message{mustList(t, st, sent.TopicID), mustListAfter(t, st, sent.TopicID, 0)} {
		if len(list) != 1 || len(list[0].Images) != 2 {
			t.Fatalf("list = %+v, want one message with 2 images", list)
		}
		for i, im := range list[0].Images {
			if im.MimeType != imgs[i].MimeType || im.Data != imgs[i].Data {
				t.Fatalf("image %d = %+v, want %+v", i, im, imgs[i])
			}
		}
	}
	if _, err := st.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "无图"}); err != nil {
		t.Fatal(err)
	}
	list := mustList(t, st, sent.TopicID)
	if len(list) != 2 || len(list[1].Images) != 0 {
		t.Fatalf("imageless message read back with images: %+v", list[1])
	}
}

func mustList(t *testing.T, st *Store, topicID string) []Message {
	t.Helper()
	list, err := st.ListTopicMessages(topicID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func mustListAfter(t *testing.T, st *Store, topicID string, after int64) []Message {
	t.Helper()
	list, err := st.ListTopicMessagesAfter(topicID, after)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// TestStoreImagesColumnMigration opens a database whose channel_messages table
// predates images_json: Open must add the column and keep reads/writes working.
func TestStoreImagesColumnMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.sqlite")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE channel_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		channel_id TEXT NOT NULL,
		topic_id TEXT NOT NULL DEFAULT '',
		sender_type TEXT NOT NULL,
		sender_id TEXT NOT NULL DEFAULT '',
		sender_name TEXT NOT NULL DEFAULT '',
		sender_handle TEXT NOT NULL DEFAULT '',
		sender_kind TEXT NOT NULL DEFAULT '',
		sender_remote TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL DEFAULT 'codebay_ui',
		text TEXT NOT NULL DEFAULT '',
		mentions_json TEXT NOT NULL DEFAULT '[]',
		tools_json TEXT NOT NULL DEFAULT '[]',
		status TEXT NOT NULL DEFAULT 'done',
		error TEXT NOT NULL DEFAULT '',
		hop INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open on pre-images database: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "旧库频道"})
	if err != nil {
		t.Fatal(err)
	}
	sent, err := st.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Images: []acp.Image{{MimeType: "image/png", Data: "aGk="}}})
	if err != nil {
		t.Fatal(err)
	}
	list := mustList(t, st, sent.TopicID)
	if len(list) != 1 || len(list[0].Images) != 1 || list[0].Images[0].Data != "aGk=" {
		t.Fatalf("migrated store read back %+v, want the appended image", list)
	}
}
