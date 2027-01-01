package channels

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestDeliverablesChunkScopeAndMesh(t *testing.T) {
	a, am := openMeshTest(t, ":memory:", 1)
	b, bm := openMeshTest(t, ":memory:", 2)
	c, cm := openMeshTest(t, ":memory:", 3)
	ch, err := a.CreateChannel(Channel{Name: "results", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderMember, Text: "finished", CreatedAt: time.Now().AddDate(0, 0, -30)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "unrelated old", CreatedAt: time.Now().AddDate(0, 0, -31)}); err != nil {
		t.Fatal(err)
	}
	msg2, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderMember, Text: "second"})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("safe code changes\n"), 28000)
	hash := deliverableDigest(data)
	d := Deliverable{ChannelID: ch.ID, TopicID: msg.TopicID, MessageID: msg.ID, Kind: "turn", Title: "old audited result", CreatedAt: msg.CreatedAt.UnixMilli(), Changes: []DeliverableChange{{Path: "main.go", Operation: "modify", AfterBlob: hash}}}
	if err = a.PutDeliverable(d, map[string][]byte{hash: data}); err != nil {
		t.Fatal(err)
	}
	d2 := d
	d2.MessageID = msg2.ID
	d2.CreatedAt = msg2.CreatedAt.UnixMilli()
	if err = a.PutDeliverable(d2, nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = a.db.QueryRow("SELECT count(*) FROM channel_deliverable_chunks").Scan(&count); err != nil || count != (len(data)+DeliverableChunkSize-1)/DeliverableChunkSize {
		t.Fatal(count, err)
	}
	results, err := a.Deliverables(ch.ID, "", 0, "", 1)
	if err != nil || len(results.Items) != 1 || results.NextID == "" {
		t.Fatal(results, err)
	}
	page2, err := a.Deliverables(ch.ID, "", results.NextBefore, results.NextID, 1)
	if err != nil || len(page2.Items) != 1 || page2.Items[0].Title != d.Title {
		t.Fatal(page2, err)
	}
	id := page2.Items[0].ID
	if _, err = a.ReadDeliverableBlob("other", d.TopicID, id, hash, 0, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("wrong group", err)
	}
	if _, err = a.ReadDeliverableBlob(ch.ID, d.TopicID, id, deliverableDigest([]byte("other")), 0, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("wrong hash", err)
	}
	if _, err = a.CreateDeliverableMilestone("wrong", d.TopicID, "phase", "", []string{id}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("wrong milestone scope", err)
	}
	phase, err := a.CreateDeliverableMilestone(ch.ID, d.TopicID, "phase", "frozen", []string{id})
	if err != nil || len(phase.ResultIDs) != 1 || phase.Version != 1 {
		t.Fatal(phase, err)
	}
	// Replicate to B, build recent-only C snapshot with the origin no longer needed.
	meshSync(t, am, bm)
	confirmed, err := bm.Progress()
	if err != nil {
		t.Fatal(err)
	}
	am.ObserveDeliverableReplica(2, map[int]int64{1: 1}, true, true)
	stale, err := a.Deliverables(ch.ID, d.TopicID, 0, "", 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range stale.Items {
		if item.SyncState == "replicated" {
			t.Fatal("premature replica acknowledgement")
		}
	}
	am.ObserveDeliverableReplica(2, confirmed, true, true)
	confirmedList, err := a.Deliverables(ch.ID, d.TopicID, 0, "", 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range confirmedList.Items {
		if item.Kind == "turn" && (item.SyncState != "replicated" || item.ReplicaCount != 2) {
			t.Fatal("missing confirmed replica", item)
		}
	}
	snap, err := bm.BuildSnapshot(3, time.Now().AddDate(0, 0, -7).UnixMilli(), confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cm.ApplySnapshot(2, snap); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{b, c} {
		list, err := s.Deliverables(ch.ID, d.TopicID, 0, "", 30)
		if err != nil || len(list.Items) != 3 {
			t.Fatal(list, err)
		}
		var got []byte
		for off := 0; ; {
			block, err := s.ReadDeliverableBlob(ch.ID, d.TopicID, id, hash, off, DeliverableChunkSize)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, block.Data...)
			if block.Done {
				break
			}
			off = block.NextOffset
		}
		if !bytes.Equal(got, data) {
			t.Fatal("incorrect cross-node body")
		}
	}
	// A damaged or incomplete local replica never returns unverifiable content.
	if _, err = c.db.Exec("UPDATE channel_deliverable_chunks SET data='eA==' WHERE hash=? AND part=0", hash); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ReadDeliverableBlob(ch.ID, d.TopicID, id, hash, 0, 1); !errors.Is(err, ErrDeliverablePartial) {
		t.Fatal(err)
	}
	list, err := c.Deliverables(ch.ID, d.TopicID, 0, "", 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list.Items {
		if r.Kind == "turn" && r.SyncState != "partial" {
			t.Fatal("false readiness", r)
		}
	}
}
func TestDeliverablesRejectSecretDigestAndScope(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ch, err := s.CreateChannel(Channel{Name: "private", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderMember, Text: "done"})
	if err != nil {
		t.Fatal(err)
	}
	body := []byte("password=secret-value")
	hash := deliverableDigest(body)
	d := Deliverable{ChannelID: ch.ID, TopicID: m.TopicID, MessageID: m.ID, Kind: "turn", Changes: []DeliverableChange{{Path: "main.go", AfterBlob: hash}}}
	if err = s.PutDeliverable(d, map[string][]byte{hash: body}); err == nil {
		t.Fatal("credential body accepted")
	}
	if err = s.PutDeliverable(d, map[string][]byte{hash: []byte("wrong")}); err == nil {
		t.Fatal("bad hash accepted")
	}
	body = []byte("legitimate")
	hash = deliverableDigest(body)
	d.Changes[0].AfterBlob = hash
	d.Changes[0].Path = ".env"
	if err = s.PutDeliverable(d, map[string][]byte{hash: body}); err == nil {
		t.Fatal("credential path accepted")
	}
	d.Changes[0].Path = "main.go"
	d.TopicID = "not-topic"
	if err = s.PutDeliverable(d, map[string][]byte{hash: body}); err == nil {
		t.Fatal("wrong topic accepted")
	}
	var cnt int
	if err = s.db.QueryRow("SELECT count(*) FROM channel_deliverable_chunks").Scan(&cnt); err != nil || cnt != 0 {
		t.Fatal("rejected data persisted", cnt, err)
	}
}

func TestDeliverablesRecoveryAndDelete(t *testing.T) {
	a, am := openMeshTest(t, ":memory:", 1)
	b, bm := openMeshTest(t, ":memory:", 2)
	ch, err := a.CreateChannel(Channel{Name: "recovery", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderMember, Text: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("code")
	h := deliverableDigest(data)
	d := Deliverable{ChannelID: ch.ID, TopicID: m.TopicID, MessageID: m.ID, Kind: "turn", CreatedAt: m.CreatedAt.UnixMilli(), Status: "streaming", Changes: []DeliverableChange{{Path: "main.go", AfterBlob: h}}}
	if err = a.PutDeliverable(d, map[string][]byte{h: data}); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	if err = b.RecoverDeliverables(); err != nil {
		t.Fatal(err)
	}
	list, err := b.Deliverables(ch.ID, m.TopicID, 0, "", 30)
	if err != nil || len(list.Items) != 1 || list.Items[0].Status != "streaming" {
		t.Fatal(list, err)
	}
	if _, err = a.CreateDeliverableMilestone(ch.ID, m.TopicID, "pending", "", []string{list.Items[0].ID}); err == nil {
		t.Fatal("archived pending result")
	}
	if err = a.RecoverDeliverables(); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	list, err = b.Deliverables(ch.ID, m.TopicID, 0, "", 30)
	if err != nil || len(list.Items) != 1 || list.Items[0].Status != "cancelled" || list.Items[0].Version != 2 {
		t.Fatal(list, err)
	}
	d.Version = 3
	d.Status = "done"
	if err = a.PutDeliverable(d, nil); err == nil {
		t.Fatal("terminal version overwritten")
	}
	if _, err = a.DeleteTopic(m.TopicID); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	for _, s := range []*Store{a, b} {
		var n int
		if err = s.db.QueryRow("SELECT count(*) FROM channel_deliverable_chunks").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
}

func TestDeliverablesSourceOnlyBudgetAndArtifactLegacy(t *testing.T) {
	a, am := openMeshTest(t, ":memory:", 1)
	b, bm := openMeshTest(t, ":memory:", 2)
	ch, err := a.CreateChannel(Channel{Name: "large", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderMember, Text: "done"})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("source-only-body\n"), 220000)
	hash := deliverableDigest(data)
	art := Artifact{Name: "large.bin", Kind: "file", Digest: hash, Size: len(data), Mime: "application/octet-stream"}
	if _, err = a.postShared(m.TopicID, Member{ChannelID: ch.ID}, WorkTurn{}, "", &art, data); err != nil {
		t.Fatal(err)
	}
	if !art.SourceOnly || art.SourceNode != 1 {
		t.Fatal("wrong source metadata", art)
	}
	same := Artifact{Name: art.Name, Kind: art.Kind, Digest: art.Digest, Size: art.Size, Mime: art.Mime}
	if _, err = a.postShared(m.TopicID, Member{ChannelID: ch.ID}, WorkTurn{}, "", &same, data); err != nil {
		t.Fatal(err)
	}
	if same.ID != art.ID || same.Version != art.Version || !same.SourceOnly || same.SourceNode != 1 {
		t.Fatal("duplicate source metadata diverged", same)
	}

	// Three distinct 1.5MiB blobs exceed a single result's 4 MiB replication budget.
	changes := []DeliverableChange{}
	blobs := map[string][]byte{}
	for i := 0; i < 3; i++ {
		d := bytes.Repeat([]byte{byte(65 + i)}, 1536<<10)
		h := deliverableDigest(d)
		blobs[h] = d
		changes = append(changes, DeliverableChange{Path: string(rune('a'+i)) + ".go", AfterBlob: h})
	}
	changes = append(changes, DeliverableChange{Path: "large.bin", AfterBlob: hash})
	blobs[hash] = data
	d := Deliverable{ChannelID: ch.ID, TopicID: m.TopicID, MessageID: m.ID, Kind: "turn", Title: "result", Changes: changes, Artifacts: []DeliverableArtifact{{ID: art.ID, Version: art.Version}}}
	if err = a.PutDeliverable(d, blobs); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	list, err := b.Deliverables(ch.ID, m.TopicID, 0, "", 30)
	if err != nil || len(list.Items) != 1 {
		t.Fatal(list, err)
	}
	res := list.Items[0]
	if res.SyncState != "source_only" || res.SourceNode != 1 || !res.Artifacts[0].SourceOnly || res.Artifacts[0].Size != len(data) {
		t.Fatal(res)
	}
	var replicated int
	if err = b.db.QueryRow("SELECT coalesce(sum(length(body)),0) FROM channel_artifacts").Scan(&replicated); err != nil || replicated != 0 {
		t.Fatal("large artifact leaked", replicated, err)
	}
	if err = b.db.QueryRow("SELECT coalesce(sum(size),0) FROM (SELECT DISTINCT hash,size FROM channel_deliverable_chunks)").Scan(&replicated); err != nil || replicated > MaxReplicatedDeliverableTotal {
		t.Fatal("budget exceeded", replicated, err)
	}
	var remoteLocal int
	if err = b.db.QueryRow("SELECT count(*) FROM channel_deliverable_local").Scan(&remoteLocal); err != nil || remoteLocal != 0 {
		t.Fatal("remote local body leak", remoteLocal, err)
	}
	for _, c := range res.Changes {
		if c.AfterSourceOnly {
			if _, err = b.ReadDeliverableBlob(ch.ID, m.TopicID, res.ID, c.AfterBlob, 0, 128); !errors.Is(err, ErrDeliverableSourceOnly) {
				t.Fatal("remote exposed source-only", err)
			}
			got, err := a.ReadDeliverableBlob(ch.ID, m.TopicID, res.ID, c.AfterBlob, 0, 128)
			if err != nil || !bytes.Equal(got.Data, blobs[c.AfterBlob][:128]) {
				t.Fatal(got, err)
			}
		}
	}
	if _, err = b.ReadArtifactChunk(ch.ID, m.TopicID, art.ID, art.Version, hash, 0, 128); !errors.Is(err, ErrDeliverableSourceOnly) {
		t.Fatal("remote artifact exposed", err)
	}
	if _, err = a.ReadArtifactChunk("wrong", m.TopicID, art.ID, art.Version, hash, 0, 128); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("wrong scope", err)
	}
	var got []byte
	for offset := 0; ; {
		chunk, err := a.ReadArtifactChunk(ch.ID, m.TopicID, art.ID, art.Version, hash, offset, DeliverableChunkSize)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, chunk.Data...)
		if chunk.Done {
			break
		}
		offset = chunk.NextOffset
	}
	if !bytes.Equal(got, data) {
		t.Fatal("source body reconstruction mismatch")
	}
	// New rows must not retroactively destroy existing complete copies, and old
	// artifact event shapes still replay with source metadata defaults.
	small := []byte("legacy")
	old := Artifact{Name: "legacy.txt", Kind: "file", Digest: deliverableDigest(small), Size: len(small), Mime: "text/plain"}
	if _, err = a.postShared(m.TopicID, Member{ChannelID: ch.ID}, WorkTurn{}, "", &old, small); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	_, got, err = b.Artifact(m.TopicID, old.ID, old.Version)
	if err != nil || !bytes.Equal(got, small) {
		t.Fatal(got, err)
	}
	if _, err = a.DeleteTopic(m.TopicID); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	for _, s := range []*Store{a, b} {
		var n int
		if err = s.db.QueryRow("SELECT count(*) FROM channel_artifact_local").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
}

func TestDeliverablesLegacyArtifactJournalReplayAndSnapshot(t *testing.T) {
	a, am := openMeshTest(t, ":memory:", 1)
	b, bm := openMeshTest(t, ":memory:", 2)
	c, cm := openMeshTest(t, ":memory:", 3)
	ch, err := a.CreateChannel(Channel{Name: "legacy fixture", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := a.DefaultTopicID(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "omit me", CreatedAt: time.Now().AddDate(0, 0, -30)}); err != nil {
		t.Fatal(err)
	}
	// A genuine legacy positional artifact row, emulating v2.6.63 on disk.
	data := []byte("old artifact payload")
	f := Artifact{Name: "old.txt", Digest: deliverableDigest(data), Kind: "file", Mime: "text/plain", Size: len(data)}
	if _, err = a.postShared(topic, Member{ChannelID: ch.ID}, WorkTurn{}, "", &f, data); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err = a.db.QueryRow("SELECT body FROM mesh_log WHERE entity='channel_artifacts' AND ref=?", fmt.Sprint(f.Message)).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var fields []json.RawMessage
	if err = json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatal(err)
	}
	var old []json.RawMessage
	for i, col := range am.tables["channel_artifacts"].columns {
		if col != "body_size" && col != "source_node" && col != "source_only" {
			old = append(old, fields[i])
		}
	}
	oldRaw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec("UPDATE mesh_log SET body=? WHERE entity='channel_artifacts' AND ref=?", string(oldRaw), fmt.Sprint(f.Message)); err != nil {
		t.Fatal(err)
	}
	meshSync(t, am, bm)
	// Replay identical old origin body remains byte-for-byte the same event.
	meshSync(t, bm, am)
	confirmed, err := bm.Progress()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := bm.BuildSnapshot(3, time.Now().AddDate(0, 0, -7).UnixMilli(), confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cm.ApplySnapshot(2, snap); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{a, b, c} {
		meta, got, err := s.Artifact(topic, f.ID, f.Version)
		if err != nil || meta.SourceOnly || !bytes.Equal(got, data) {
			t.Fatal(meta, got, err)
		}
		var actual string
		if err = s.db.QueryRow("SELECT body FROM mesh_log WHERE entity='channel_artifacts' AND ref=?", fmt.Sprint(f.Message)).Scan(&actual); err != nil || actual != string(oldRaw) {
			t.Fatal("legacy event rewritten", err, actual)
		}
	}
}
func TestDeliverableStandaloneSourceEnrollment(t *testing.T) {
	a, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ch, err := a.CreateChannel(Channel{Name: "standalone", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "source"})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("A"), 3<<20)
	h := deliverableDigest(data)
	f := Artifact{Name: "big.bin", Digest: h, Size: len(data), Kind: "file", Mime: "application/octet-stream"}
	if _, err = a.postShared(m.TopicID, Member{ChannelID: ch.ID}, WorkTurn{}, "", &f, data); err != nil {
		t.Fatal(err)
	}
	d := Deliverable{ChannelID: ch.ID, TopicID: m.TopicID, MessageID: m.ID, Kind: "turn", Changes: []DeliverableChange{{Path: "big.bin", AfterBlob: h}}, Artifacts: []DeliverableArtifact{{ID: f.ID, Version: f.Version}}}
	if err = a.PutDeliverable(d, map[string][]byte{h: data}); err != nil {
		t.Fatal(err)
	}
	// Emulate a v2.6.63 standalone artifact that has not been assigned a
	// Mesh event yet. Migration must retain actual bytes locally, not seed them.
	if _, err = a.db.Exec("UPDATE channel_artifacts SET body=?,source_only=0,source_node=0,body_size=0 WHERE message=?", data, f.Message); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec("DELETE FROM channel_artifact_local WHERE message=?", f.Message); err != nil {
		t.Fatal(err)
	}
	am, err := a.EnableMesh("test-mesh", 1)
	if err != nil {
		t.Fatal(err)
	}
	b, bm := openMeshTest(t, ":memory:", 2)
	meshSync(t, am, bm)
	list, err := b.Deliverables(ch.ID, m.TopicID, 0, "", 30)
	if err != nil || len(list.Items) != 1 || list.Items[0].SourceNode != 1 || list.Items[0].Artifacts[0].SourceNode != 1 {
		t.Fatal(list, err)
	}
	if _, err = b.ReadArtifactChunk(ch.ID, m.TopicID, f.ID, f.Version, h, 0, 128); !errors.Is(err, ErrDeliverableSourceOnly) {
		t.Fatal("legacy oversized body unexpectedly replicated", err)
	}
	if _, err = a.ReadArtifactChunk(ch.ID, m.TopicID, f.ID, f.Version, h, 0, 128); err != nil {
		t.Fatal("legacy source bytes lost", err)
	}
	if _, err = a.ReadDeliverableBlob(ch.ID, m.TopicID, list.Items[0].ID, h, 0, 128); err != nil {
		t.Fatal("source body lost on enrollment", err)
	}
}
