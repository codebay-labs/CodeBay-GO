package channelsapi

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"testing"
)

func TestMeshExecutionRPCsRejectReplica(t *testing.T) {
	open := func(slot int) (*channels.Store, *channels.MeshStore) {
		t.Helper()
		s, err := channels.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		m, err := s.EnableMesh("owner-test", slot)
		if err != nil {
			t.Fatal(err)
		}
		return s, m
	}
	a, aa := open(1)
	b, bb := open(2)
	foreign, err := a.CreateChannel(channels.Channel{Name: "owner", ProjectKey: "p", Members: []channels.Member{{DisplayName: "bot", AgentKind: "codex", WorkDir: "/workspace", Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	top, err := a.DefaultTopicID(foreign.ID)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := a.AppendMessage(channels.Message{ChannelID: foreign.ID, TopicID: top, SenderType: channels.SenderUser, Text: "existing"})
	if err != nil {
		t.Fatal(err)
	}
	page, err := aa.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bb.Apply(1, 0, page); err != nil {
		t.Fatal(err)
	}
	local, err := b.CreateChannel(channels.Channel{Name: "local", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{store: b, hub: channels.NewHub(b, nil, nil)}
	ctx := context.Background()
	if err = svc.requireMeshTarget(local.ID, "", ""); err != nil {
		t.Fatal("local owner rejected", err)
	}
	ownerConflict := func(name string, fn func(context.Context, json.RawMessage) (any, error), p any) {
		t.Helper()
		raw, _ := json.Marshal(p)
		_, err := fn(ctx, raw)
		pe, ok := err.(*protocol.Error)
		if !ok || pe.Code != protocol.CodeConflict {
			t.Fatalf("%s bypassed owner guard: %v", name, err)
		}
	}
	p := map[string]any{"channel_id": foreign.ID, "topic_id": top, "member_id": foreign.Members[0].ID, "message_id": msg.ID}
	for name, fn := range map[string]func(context.Context, json.RawMessage) (any, error){"send": svc.send, "resend": svc.resend, "clear": svc.topicClear, "cancelTopic": svc.cancelTopic, "cancelMember": svc.cancelMember, "pause": svc.pause, "reset": svc.resetMember, "promote": svc.queuePromote, "remove": svc.queueRemove, "queueClear": svc.queueClear, "worktree": svc.removeWorktree, "snapshotRevert": svc.snapshotRevert, "snapshotDiff": svc.snapshotDiff, "milestone": svc.deliverableMilestone} {
		ownerConflict(name, fn, p)
	}
	ownerConflict("sideStart", svc.sideStart, map[string]any{"ChannelID": foreign.ID, "TopicID": top, "MemberID": foreign.Members[0].ID})
	ownerConflict("file preview", svc.filePreview, map[string]any{"channel_id": foreign.ID, "topic_id": top, "message_id": msg.ID, "path": "file.txt"})
	ownerConflict("mixed owner and topic", svc.pause, map[string]any{"channel_id": local.ID, "topic_id": top})
	key := channels.SessionKey(foreign.ID, top, foreign.Members[0].ID)
	raw, _ := json.Marshal(map[string]any{"id": key})
	paired := protocol.WithCaller(ctx, restrictedCaller(protocol.ScopeRuntimeControl))
	if err := svc.RequirePairedChannelOwner(paired, raw); err == nil {
		t.Fatal("paired device may control foreign provider session")
	}
	if err := svc.RequirePairedChannelOwner(ctx, raw); err != nil {
		t.Fatal("trusted SSH/IPC forwarding blocked", err)
	}
	// Metadata is safe to edit from another replica, and remains readable.
	if _, err := svc.channelSetHiddenInAll(ctx, json.RawMessage(`{"id":"`+foreign.ID+`","hidden":true}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := b.GetChannel(foreign.ID); err != nil || !got.HiddenInAll {
		t.Fatal(got, err)
	}
}
