package channelsapi

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

func TestChannelHideAndTopicStatusRPC(t *testing.T) {
	svc, err := New(Options{DBPath: filepath.Join(t.TempDir(), "channels.sqlite")})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	reg := rpc.NewRegistry()
	svc.Register(reg)

	ch, err := svc.Store().CreateChannel(channels.Channel{ProjectKey: "demo", Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	mainID := ch.Topics[0].ID
	top, err := svc.Store().CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "sortable", Kind: channels.TopicBug, Status: channels.TopicOpen})
	if err != nil {
		t.Fatal(err)
	}
	before, err := svc.Store().GetTopic(top.ID)
	if err != nil {
		t.Fatal(err)
	}

	out := callArchivesTestRPC(t, reg, protocol.MethodChannelsSetHiddenInAll, map[string]any{"id": ch.ID, "hidden": true})
	var okResp map[string]bool
	if err := json.Unmarshal(out, &okResp); err != nil || !okResp["ok"] {
		t.Fatalf("hide result = %s err=%v", out, err)
	}
	got, err := svc.Store().GetChannel(ch.ID)
	if err != nil || !got.HiddenInAll {
		t.Fatalf("channel hidden_in_all = %+v err=%v", got, err)
	}

	out = callArchivesTestRPC(t, reg, protocol.MethodChannelsTopicSetStatus, map[string]any{"topic_id": top.ID, "status": "resolved"})
	var updated channels.Topic
	if err := json.Unmarshal(out, &updated); err != nil {
		t.Fatalf("topic status result = %s err=%v", out, err)
	}
	if updated.ID != top.ID || updated.Status != channels.TopicResolved {
		t.Fatalf("updated topic = %+v", updated)
	}
	if !updated.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("SetTopicStatus RPC changed updated_at: %v -> %v", before.UpdatedAt, updated.UpdatedAt)
	}

	out = callArchivesTestRPC(t, reg, protocol.MethodChannelsTopicSetStatus, map[string]any{"topic_id": top.ID, "status": "bogus"})
	if err := json.Unmarshal(out, &updated); err != nil {
		t.Fatalf("reopen result = %s err=%v", out, err)
	}
	if updated.Status != channels.TopicOpen {
		t.Fatalf("non-resolved status = %q, want open", updated.Status)
	}

	raw, err := json.Marshal(map[string]any{"id": "2", "method": protocol.MethodChannelsTopicSetStatus, "params": map[string]any{"topic_id": mainID, "status": "resolved"}})
	if err != nil {
		t.Fatal(err)
	}
	respRaw := reg.Handle(context.Background(), raw)
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(respRaw, &resp); err != nil {
		t.Fatalf("decode main status response: %v (%s)", err, respRaw)
	}
	if resp.Error == nil || resp.Error.Code != protocol.CodeInvalidParams {
		t.Fatalf("main topic status error = %+v raw=%s", resp.Error, respRaw)
	}
}
