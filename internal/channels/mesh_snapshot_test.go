package channels

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestMeshSnapshotReceiptsAtomicAndRelay(t *testing.T) {
	a, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ch, err := a.CreateChannel(Channel{Name: "existing full", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "old payload", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	recent, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "recent payload"})
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "deleted old", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	aa, err := a.EnableMeshWithHistory("snapshot-test", 1, 365)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.DeleteMessage(deleted.ID); err != nil {
		t.Fatal(err)
	}
	open := func(n int) *MeshStore {
		t.Helper()
		s, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		m, err := s.EnableMesh("snapshot-test", n)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	bb, cc := open(2), open(3)
	meshSync(t, aa, bb)
	confirmed, err := bb.Progress()
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().AddDate(0, 0, -7).UnixMilli()
	snapshot, err := aa.BuildSnapshot(3, cutoff, confirmed)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(snapshot)
	if bytes.Contains(raw, []byte("old payload")) || !bytes.Contains(raw, []byte("recent payload")) {
		t.Fatalf("scope not bounded: %s", raw)
	}
	// A corrupted late event cannot expose even the early channel metadata.
	changed := snapshot
	changed.Events = append([]MeshEvent{}, snapshot.Events...)
	changed.Events[len(changed.Events)-1].Seq++
	if _, err = cc.ApplySnapshot(1, changed); err == nil {
		t.Fatal("gap accepted")
	}
	if got, err := cc.store.ListChannels(); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	var decoded MeshSnapshot
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, err = cc.ApplySnapshot(1, decoded); err != nil {
		t.Fatal(err)
	}
	if _, err = cc.store.GetMessage(old.ID); err == nil {
		t.Fatal("old body exposed")
	}
	if _, err = cc.store.GetMessage(recent.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = cc.store.GetMessage(deleted.ID); err == nil {
		t.Fatal("deleted record revived")
	}
	if p, err := cc.Progress(); err != nil || !reflect.DeepEqual(p, confirmed) {
		t.Fatal(p, confirmed, err)
	}
	if got, err := a.GetMessage(old.ID); err != nil || got.Text != old.Text {
		t.Fatal(got, err)
	}
	// The old node verifies receipts against its own full events and consumes
	// subsequent events relayed from the sparse peer despite the owner being off.
	bad, err := cc.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range bad.Events {
		if bad.Events[i].Omitted {
			bad.Events[i].Digest = strings.Repeat("0", 64)
			break
		}
	}
	if _, err = bb.Apply(3, 0, bad); err == nil {
		t.Fatal("mismatched receipt accepted")
	}
	if cursor, err := bb.Cursor(3); err != nil || cursor != 0 {
		t.Fatal(cursor, err)
	}
	meshSync(t, cc, bb)
	newMsg, err := cc.store.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "new via sparse relay"})
	if err != nil {
		t.Fatal(err)
	}
	meshSync(t, cc, bb)
	if got, err := bb.store.GetMessage(newMsg.ID); err != nil || got.Text != newMsg.Text {
		t.Fatal(got, err)
	}
	// A node with no proof of the old history must NOT silently skip new receipts.
	dd := open(4)
	page, err := cc.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dd.Apply(3, 0, page); err == nil {
		t.Fatal("unconfirmed receipt advanced frontier")
	}
	if pos, err := dd.Cursor(3); err != nil || pos != 0 {
		t.Fatal(pos, err)
	}
	meshSync(t, aa, dd)
	meshSync(t, cc, dd)
	if got, err := dd.store.GetMessage(newMsg.ID); err != nil || got.Text != newMsg.Text {
		t.Fatal(got, err)
	}
	// Replayed original full bodies do not arbitrarily expand a bounded replica.
	meshSync(t, bb, cc)
	if _, err = cc.store.GetMessage(old.ID); err == nil {
		t.Fatal("duplicate replay bypassed history bound")
	}
	old.Text = "edited later"
	if err = a.UpdateMessage(old); err != nil {
		t.Fatal(err)
	}
	meshSync(t, aa, cc)
	meshSync(t, cc, bb)
	if got, err := cc.store.GetMessage(old.ID); err != nil || got.Text != old.Text {
		t.Fatal(got, err)
	}
}

func TestMeshSnapshotHydratesOldReferencesWithoutChangingVersion(t *testing.T) {
	a, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ch, err := a.CreateChannel(Channel{Name: "hydrate", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "old dependency", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	aa, err := a.EnableMeshWithHistory("hydrate", 1, 365)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	bb, err := b.EnableMesh("hydrate", 2)
	if err != nil {
		t.Fatal(err)
	}
	confirmed, _ := aa.Progress()
	cutoff := time.Now().AddDate(0, 0, -7).UnixMilli()
	snap, err := aa.BuildSnapshot(2, cutoff, confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bb.ApplySnapshot(1, snap); err != nil {
		t.Fatal(err)
	}
	// Brand-new metadata points to an omitted message. A plain page without
	// proof/body must fail atomically; the hydration preserves the exact prior version.
	thread, err := a.FindOrCreateMessageThread(ch.ID, old)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := bb.Cursor(1)
	p, err := aa.Page(after)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bb.Apply(1, after, p); err == nil {
		t.Fatal("unhydrated dependency accepted")
	}
	if got, _ := bb.Cursor(1); got != after {
		t.Fatal("cursor advanced")
	}
	known, _ := bb.Progress()
	p, err = aa.PageFor(after, cutoff, known)
	if err != nil || len(p.Hydrations) == 0 {
		t.Fatal(p, err)
	}
	if _, err = bb.Apply(1, after, p); err != nil {
		t.Fatal(err)
	}
	if got, err := bb.store.GetMessage(old.ID); err != nil || got.Text != old.Text {
		t.Fatal(got, err)
	}
	if _, err = bb.store.GetTopic(thread.ID); err != nil {
		t.Fatal(err)
	}
	before, _ := bb.Progress()
	want, _ := aa.Progress()
	if !reflect.DeepEqual(before, want) {
		t.Fatal(before, want)
	}
	// The same body can be relayed to a third node using its own receipt digest.
}
