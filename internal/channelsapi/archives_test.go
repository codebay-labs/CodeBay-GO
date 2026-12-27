package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func callArchivesTestRPC(t *testing.T, reg *rpc.Registry, method string, params map[string]any) json.RawMessage {
	t.Helper()
	req, err := json.Marshal(map[string]any{"id": "1", "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	raw := reg.Handle(context.Background(), req)
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("%s: decode response: %v (%s)", method, err, raw)
	}
	if resp.Error != nil {
		t.Fatalf("%s: rpc error: %v", method, resp.Error)
	}
	return resp.Result
}

func TestChannelArchivesRPC(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	reg := rpc.NewRegistry()
	svc.Register(reg)

	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team-dev"})
	if err != nil {
		t.Fatal(err)
	}
	main, ok := ch.MainTopic()
	if !ok {
		t.Fatal("main topic missing")
	}
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	if _, err := svc.Store().AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: channels.SenderUser, SenderName: "User One",
		Text: "first archived message", Status: channels.MessageDone, CreatedAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store().AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: channels.SenderMember, SenderName: "dev-a",
		Text: "second archived message", Status: channels.MessageDone, CreatedAt: base.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	clearRaw := callArchivesTestRPC(t, reg, protocol.MethodChannelsTopicClear, map[string]any{
		"channel_id": ch.ID,
		"topic_id":   main.ID,
		"backup":     true,
		"title":      "RPC Backup",
	})
	var clearOut struct {
		OK      bool                  `json:"ok"`
		Archive channels.TopicArchive `json:"archive"`
	}
	if err := json.Unmarshal(clearRaw, &clearOut); err != nil {
		t.Fatal(err)
	}
	if !clearOut.OK || clearOut.Archive.ID == "" || clearOut.Archive.MessageCount != 2 || clearOut.Archive.Title != "RPC Backup" {
		t.Fatalf("topic clear with backup = %+v", clearOut)
	}
	active, err := svc.Store().ListTopicMessages(main.ID, 0)
	if err != nil || len(active) != 0 {
		t.Fatalf("active messages after RPC clear = %+v err=%v", active, err)
	}

	listRaw := callArchivesTestRPC(t, reg, protocol.MethodChannelsArchivesList, map[string]any{"channel_id": ch.ID})
	var listed []channels.TopicArchive
	if err := json.Unmarshal(listRaw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != clearOut.Archive.ID || listed[0].MessageCount != 2 || len(listed[0].Messages) != 0 {
		t.Fatalf("archives list = %+v", listed)
	}

	getRaw := callArchivesTestRPC(t, reg, protocol.MethodChannelsArchiveGet, map[string]any{"archive_id": clearOut.Archive.ID})
	var full channels.TopicArchive
	if err := json.Unmarshal(getRaw, &full); err != nil {
		t.Fatal(err)
	}
	if len(full.Messages) != 2 || full.Messages[0].Text != "first archived message" || full.Messages[1].Text != "second archived message" {
		t.Fatalf("archive get = %+v", full)
	}

	deleteRaw := callArchivesTestRPC(t, reg, protocol.MethodChannelsArchiveDelete, map[string]any{"archive_id": clearOut.Archive.ID})
	var deleted struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(deleteRaw, &deleted); err != nil || !deleted.OK {
		t.Fatalf("archive delete = %s err=%v", deleteRaw, err)
	}
	listRaw = callArchivesTestRPC(t, reg, protocol.MethodChannelsArchivesList, map[string]any{"channel_id": ch.ID})
	listed = nil
	if err := json.Unmarshal(listRaw, &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 0 {
		t.Fatalf("archives after delete = %+v", listed)
	}
	updated, err := svc.Store().GetChannel(ch.ID)
	if err != nil || updated.ArchiveCount != 0 {
		t.Fatalf("ArchiveCount after delete = %d err=%v", updated.ArchiveCount, err)
	}
}
