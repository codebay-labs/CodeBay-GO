package channelsapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestDeliverablePreviewOnReplicaUsesExactCapturedVersion(t *testing.T) {
	open := func(slot int) (*channels.Store, *channels.MeshStore) {
		t.Helper()
		s, e := channels.Open(":memory:")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { s.Close() })
		m, e := s.EnableMesh("result-preview", slot)
		if e != nil {
			t.Fatal(e)
		}
		return s, m
	}
	a, ma := open(1)
	b, mb := open(2)
	g, e := a.CreateChannel(channels.Channel{Name: "owner", ProjectKey: "fixture"})
	if e != nil {
		t.Fatal(e)
	}
	tid := g.Topics[0].ID
	m, e := a.AppendMessage(channels.Message{ChannelID: g.ID, TopicID: tid, SenderType: channels.SenderMember, Text: "see src/file.txt"})
	if e != nil {
		t.Fatal(e)
	}
	raw := []byte("captured old version\nsecond line\n")
	h := sha256.Sum256(raw)
	digest := hex.EncodeToString(h[:])
	d := channels.Deliverable{ChannelID: g.ID, TopicID: tid, MessageID: m.ID, Kind: "turn", Version: 1, Status: "done", Title: "test", Workdir: "/remote/workspace", Coverage: "complete", Changes: []channels.DeliverableChange{{Path: "src/file.txt", Operation: "modified", AfterBlob: digest}, {Path: "gone.txt", Operation: "deleted"}}}
	if e = a.PutDeliverable(d, map[string][]byte{digest: raw}); e != nil {
		t.Fatal(e)
	}
	for {
		pos, e := mb.Cursor(1)
		if e != nil {
			t.Fatal(e)
		}
		p, e := ma.Page(pos)
		if e != nil {
			t.Fatal(e)
		}
		if len(p.Events) == 0 {
			break
		}
		if _, e = mb.Apply(1, pos, p); e != nil {
			t.Fatal(e)
		}
	}
	svc := &Service{store: b, hub: channels.NewHub(b, nil, nil)}
	preview := func(ch, topic, filename string) (any, error) {
		p, _ := json.Marshal(map[string]any{"channel_id": ch, "topic_id": topic, "message_id": m.ID, "path": filename, "line": 2})
		return svc.filePreview(context.Background(), p)
	}
	for _, name := range []string{"src/file.txt", "./src/file.txt", "/remote/workspace/src/file.txt"} {
		r, e := preview(g.ID, tid, name)
		if e != nil {
			t.Fatal(e)
		}
		p := r.(files.Preview)
		if p.Source != "deliverable" || p.Digest != digest || p.Text != "captured old version\nsecond line" || p.TargetLine != 2 {
			t.Fatalf("wrong immutable revision: %+v", p)
		}
	}
	if _, e = preview(g.ID, tid, "gone.txt"); e == nil {
		t.Fatal("deleted file fell through to live source")
	}
	for _, p := range []string{"file.txt", "/other/workspace/src/file.txt", "../src/file.txt", "src/other.txt"} {
		_, e = preview(g.ID, tid, p)
		pe, ok := e.(*protocol.Error)
		if !ok || pe.Code != protocol.CodeConflict {
			t.Fatalf("unmatched path bypassed owner check: %q %v", p, e)
		}
	}
	other, e := b.CreateChannel(channels.Channel{Name: "other", ProjectKey: "other"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = preview(other.ID, other.Topics[0].ID, "src/file.txt"); e == nil {
		t.Fatal("cross-channel file access")
	}
}
