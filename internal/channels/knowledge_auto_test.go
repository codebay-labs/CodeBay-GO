package channels

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
)

func TestAutomaticKnowledgeStageArtifactVersionsAndNoChatNoise(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	stage, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "实现可复用的订单 Demo", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, ok := d.pop()
	if !ok {
		t.Fatal("no turn")
	}
	publish := func(body, description string) Artifact {
		r := h.ChannelTool("", channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: req.MessageID, Attempt: req.Attempt}, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: "demo.html", Text: description}, Data: []byte(body)})
		if r.Error != "" {
			t.Fatal(r.Error)
		}
		var out Artifact
		if err := json.Unmarshal([]byte(r.Text), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first := publish("<html>private body marker v1</html>", "用于订单原型演示")
	second := publish("<html>private body marker v2</html>", "新版订单操作 Demo")
	if second.ID != first.ID || second.Version != first.Version+1 {
		t.Fatal("fixture versions not linked")
	}
	items, err := h.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 0 {
		t.Fatalf("in-progress stage leaked knowledge %+v %v", items, err)
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, req.Attempt, "已实现可复用的订单操作 Demo，下一阶段可在原型上继续演进。", 0, nil)
	items, err = h.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 3 {
		t.Fatalf("expected two versions and one stage %+v %v", items, err)
	}
	var v1, v2, snap KnowledgeItem
	for _, k := range items {
		if !k.Automatic || !k.SourceAvailable || k.TopicID != top.ID || k.RequestMessageID != stage.ID || k.StageID == "" || strings.Contains(k.Content, "private body marker") {
			t.Fatalf("wrong auto metadata %+v", k)
		}
		if k.Artifact == nil {
			snap = k
			continue
		}
		if k.Artifact.Version == first.Version {
			v1 = k
		} else {
			v2 = k
		}
	}
	if snap.CreatedBy != autoStageAuthor || snap.SourceMsgID != stage.ID || !strings.Contains(snap.Content, "订单") {
		t.Fatalf("bad stage snapshot %+v", snap)
	}
	if v1.Status != KnowledgeSuperseded || v1.SupersededBy != v2.ID || v2.Status != KnowledgeActive || v2.SourceMsgID != second.Message || v2.Artifact.ID != second.ID || v2.Artifact.Digest != second.Digest || !v2.Artifact.LocalAvailable {
		t.Fatalf("version metadata %+v %+v", v1, v2)
	}
	_, body, err := h.store.Artifact(v2.Artifact.TopicID, v2.Artifact.ID, v2.Artifact.Version)
	if err != nil || string(body) != "<html>private body marker v2</html>" {
		t.Fatal("immutable source mismatch", err)
	}
	other, err := h.store.CreateChannel(Channel{Name: "other", ProjectKey: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.GetChannelKnowledge(other.ID, v2.ID); err == nil {
		t.Fatal("cross-group reference accepted")
	}
	if _, err = h.store.AddKnowledge(KnowledgeItem{ChannelID: ch.ID, CreatedBy: autoArtifactAuthor, Content: "forged"}); err == nil {
		t.Fatal("manual auto forgery accepted")
	}
	v1.Status = KnowledgeActive
	if stale, e := h.store.UpdateKnowledge(v1); e != nil || stale.Status != KnowledgeSuperseded {
		t.Fatal("stale version reactivated", e)
	}
	v2.Status = KnowledgeSuperseded
	if archived, e := h.store.UpdateKnowledge(v2); e != nil || archived.Status != KnowledgeSuperseded {
		t.Fatal("explicit archive failed", e)
	}
	if e := h.store.EnsureAutomaticKnowledge(ch.ID); e != nil {
		t.Fatal(e)
	}
	if archived, e := h.store.GetKnowledge(v2.ID); e != nil || archived.Status != KnowledgeSuperseded {
		t.Fatal("archive resurrected", e)
	}
	v2.Status = KnowledgeActive
	if restored, e := h.store.UpdateKnowledge(v2); e != nil || restored.Status != KnowledgeActive {
		t.Fatal("explicit restore failed", e)
	}

	// Ordinary greetings and failed artifact publications must not become
	// reusable stage snapshots or new artifact knowledge.
	_, err = h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "你好", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, ok = d.pop()
	if !ok {
		t.Fatal("no greeting turn")
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, req.Attempt, "你好！", 0, nil)
	_, err = h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "尝试错误 Demo", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, ok = d.pop()
	if !ok {
		t.Fatal("no failed turn")
	}
	r := h.ChannelTool("", channelmcp.Ticket{ID: SessionKey(ch.ID, top.ID, a.ID), Turn: req.MessageID, Attempt: req.Attempt}, channelmcp.Call{Name: "artifact_publish", Args: channelmcp.Args{Path: "failed.txt"}, Data: []byte("not completed")})
	if r.Error != "" {
		t.Fatal(r.Error)
	}
	h.FailAttempt(ch.ID, top.ID, a.ID, req.Attempt, "fixture failure")
	items, err = h.store.ListChannelKnowledge(ch.ID, false)
	if err != nil || len(items) != 3 {
		t.Fatalf("greeting/failed stage created extra knowledge %+v %v", items, err)
	}
	if err = h.store.DeleteKnowledge(v2.ID); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err = h.store.EnsureAutomaticKnowledge(ch.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = h.store.GetKnowledge(v2.ID); err == nil {
		t.Fatal("explicitly deleted auto item resurrected")
	}
}

func autoKnowledgeFixture(t *testing.T, s *Store, body ...[]byte) (Channel, Topic, Message, Artifact) {
	t.Helper()
	ch, e := s.CreateChannel(Channel{Name: "reusable", ProjectKey: "p"})
	if e != nil {
		t.Fatal(e)
	}
	top := ch.Topics[0]
	member, e := s.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "Developer", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	root, e := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "实现跨话题可复用 Demo", Status: MessageDone})
	if e != nil {
		t.Fatal(e)
	}
	turn, e := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, SenderID: member.ID, Text: "已完成", TriggerID: root.ID, Status: MessageStreaming})
	if e != nil {
		t.Fatal(e)
	}
	work := WorkTurn{ID: turn.ID, Root: root.ID, Trigger: root.ID, Member: member.ID, Status: MessageStreaming}
	if e = s.startWork(work); e != nil {
		t.Fatal(e)
	}
	data := []byte("immutable source for test")
	if len(body) > 0 {
		data = body[0]
	}
	a := Artifact{Name: "demo.html", Kind: "file", Mime: "text/html", Digest: deliverableDigest(data), Description: "交互示例"}
	pub, e := s.postShared(top.ID, member, WorkTurn{Root: root.ID, Trigger: root.ID, PublicationTurn: turn.ID, Action: "artifact_publish"}, "", &a, data)
	if e != nil {
		t.Fatal(e)
	}
	turn.Status = MessageDone
	if e = s.finishWork(turn, work, 0, 0); e != nil {
		t.Fatal(e)
	}
	ref := s.stageForMessage(ch.ID, top.ID, root.ID)
	if e = s.writeStageMarker(ref, "done"); e != nil {
		t.Fatal(e)
	}
	if pub.ID != a.Message {
		t.Fatal("source mismatch")
	}
	return ch, top, root, a
}

func TestAutomaticKnowledgeRestartPendingAndMeshOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "channels.sqlite")
	s, e := Open(path)
	if e != nil {
		t.Fatal(e)
	}
	ch, _, _, artifact := autoKnowledgeFixture(t, s)
	// Simulate shutdown after the stage marker commits and before Hub callback.
	var pending int
	if e = s.db.QueryRow("SELECT count(*) FROM channel_knowledge_pending").Scan(&pending); e != nil || pending != 1 {
		t.Fatal("no durable pending stage", pending, e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	items, e := s.ListChannelKnowledge(ch.ID, true)
	if e != nil || len(items) != 2 {
		t.Fatalf("restart did not index pending %+v %v", items, e)
	}
	var id string
	for _, k := range items {
		if k.Artifact != nil {
			id = k.ID
			if k.Artifact.MessageID != artifact.Message {
				t.Fatal("incorrect historical source")
			}
		}
	}
	if id == "" {
		t.Fatal("missing artifact item")
	}
	if e = s.DeleteKnowledge(id); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	for range 3 {
		if e = s.EnsureAutomaticKnowledge(ch.ID); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = s.GetKnowledge(id); e == nil {
		t.Fatal("deleted item resurrected across restart")
	}
	a, am := openMeshTest(t, ":memory:", 1)
	b, bm := openMeshTest(t, ":memory:", 2)
	meshCh, _, _, meshArtifact := autoKnowledgeFixture(t, a)
	// Replica receives stage marker first, but must not materialize its own rows.
	meshSync(t, am, bm)
	before, e := b.ListChannelKnowledge(meshCh.ID, true)
	if e != nil || len(before) != 0 {
		t.Fatalf("replica indexed owner stage %+v %v", before, e)
	}
	ownerItems, e := a.ListChannelKnowledge(meshCh.ID, true)
	if e != nil || len(ownerItems) != 2 {
		t.Fatalf("owner did not index %+v %v", ownerItems, e)
	}
	meshSync(t, am, bm)
	replica, e := b.ListChannelKnowledge(meshCh.ID, true)
	if e != nil || len(replica) != 2 {
		t.Fatalf("mesh knowledge not replicated %+v %v", replica, e)
	}
	for _, k := range replica {
		if k.Artifact != nil && k.Artifact.MessageID != meshArtifact.Message {
			t.Fatal("replicated source mismatch")
		}
	}
}

func TestAutomaticKnowledgeLegacyNoFakeAuditAndBoundedText(t *testing.T) {
	s := openTestStore(t)
	ch, e := s.CreateChannel(Channel{Name: "legacy", ProjectKey: "p"})
	if e != nil {
		t.Fatal(e)
	}
	top := ch.Topics[0]
	m, e := s.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "Developer", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	data := []byte("legacy demo content")
	file := Artifact{Name: "old-demo.html", Kind: "file", Mime: "text/html", Digest: deliverableDigest(data), Description: "历史演示，参考 /Users/example/private/path"}
	msg, e := s.postShared(top.ID, m, WorkTurn{Action: "artifact_publish"}, "", &file, data)
	if e != nil {
		t.Fatal(e)
	}
	items, e := s.ListChannelKnowledge(ch.ID, true)
	if e != nil || len(items) != 1 {
		t.Fatalf("legacy artifact %+v %v", items, e)
	}
	k := items[0]
	if k.SourceMsgID != msg.ID || !strings.Contains(k.Content, "未留存完成阶段审计") || strings.Contains(k.Content, "/Users/") || k.StageID != "" || k.Artifact == nil {
		t.Fatalf("fake historical stage or leaked path %+v", k)
	}
	if safeKnowledgeText("api_key=sk-example-example-example-123456", 200) != "" {
		t.Fatal("credential entered automatic knowledge")
	}
	// DM historical rows are never indexed.
	dm, e := s.CreateChannel(Channel{Name: "private", Kind: ChannelDM, ProjectKey: "p", Members: []Member{{Handle: "bot", DisplayName: "Bot", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true}}})
	if e != nil {
		t.Fatal(e)
	}
	dmTop, _ := dm.MainTopic()
	private := Artifact{Name: "private.txt", Kind: "file", Mime: "text/plain", Digest: deliverableDigest(data)}
	if _, e = s.postShared(dmTop.ID, dm.Members[0], WorkTurn{Action: "artifact_publish"}, "", &private, data); e != nil {
		t.Fatal(e)
	}
	privateItems, e := s.ListChannelKnowledge(dm.ID, true)
	if e != nil || len(privateItems) != 0 {
		t.Fatalf("DM auto-indexed %v %v", privateItems, e)
	}
}

func TestAutomaticKnowledgeSourceOnlyMetadataAndActualAudit(t *testing.T) {
	a, am := openMeshTest(t, ":memory:", 1)
	b, bm := openMeshTest(t, ":memory:", 2)
	data := []byte(strings.Repeat("large source-only demo body; must not be copied into knowledge\n", 60000))
	ch, top, root, f := autoKnowledgeFixture(t, a, data)
	var turn int64
	if err := a.db.QueryRow("SELECT json_extract(work_json,'$.PublicationTurn') FROM channel_messages WHERE id=?", f.Message).Scan(&turn); err != nil {
		t.Fatal(err)
	}
	if err := a.PutDeliverable(Deliverable{ChannelID: ch.ID, TopicID: top.ID, MessageID: turn, RequestMessageID: root.ID, Kind: "turn", Status: "done", Title: "实现 Demo", Summary: "已实现订单 Demo 并完成本地验证", Changes: []DeliverableChange{{Path: "web/demo.ts", Operation: "modify"}}, Tests: []DeliverableTest{{Name: "go test", Status: "completed"}}}, nil); err != nil {
		t.Fatal(err)
	}
	items, err := a.ListChannelKnowledge(ch.ID, true)
	if err != nil || len(items) != 2 {
		t.Fatalf("source knowledge missing %+v %v", items, err)
	}
	for _, k := range items {
		if k.Artifact == nil {
			if !strings.Contains(k.Content, "web/demo.ts") || !strings.Contains(k.Content, "go test") || !strings.Contains(k.Content, "已观察到的变更") {
				t.Fatalf("stage audit summary absent %+v", k)
			}
			continue
		}
		if !k.Artifact.SourceOnly || k.Artifact.SourceNode != 1 || !k.Artifact.LocalAvailable || k.Artifact.Size != len(data) || k.Artifact.Digest != f.Digest {
			t.Fatalf("source-only metadata incorrect %+v", k.Artifact)
		}
	}
	var artifactBody, knowledgeJournal int
	if err = a.db.QueryRow("SELECT length(body) FROM channel_artifacts WHERE message=?", f.Message).Scan(&artifactBody); err != nil || artifactBody != 0 {
		t.Fatal("large body replicated", artifactBody, err)
	}
	if err = a.db.QueryRow("SELECT coalesce(sum(length(body)),0) FROM mesh_log WHERE entity='channel_knowledge'").Scan(&knowledgeJournal); err != nil || knowledgeJournal > 16<<10 {
		t.Fatal("knowledge journal duplicated large body", knowledgeJournal, err)
	}
	meshSync(t, am, bm)
	replica, err := b.ListChannelKnowledge(ch.ID, true)
	if err != nil || len(replica) != 2 {
		t.Fatalf("replica knowledge %+v %v", replica, err)
	}
	for _, k := range replica {
		if k.Artifact == nil {
			continue
		}
		if !k.Artifact.SourceOnly || k.Artifact.SourceNode != 1 || k.Artifact.LocalAvailable || k.Artifact.Size != len(data) {
			t.Fatalf("remote source-only metadata incorrect %+v", k.Artifact)
		}
		if _, _, e := b.Artifact(k.Artifact.TopicID, k.Artifact.ID, k.Artifact.Version); e != ErrArtifactSourceOnly {
			t.Fatal("replica pretended source body exists", e)
		}
	}
}

func TestAutomaticKnowledgeLegacyRootOneSnapshot(t *testing.T) {
	s := openTestStore(t)
	ch, e := s.CreateChannel(Channel{Name: "historical", ProjectKey: "p"})
	if e != nil {
		t.Fatal(e)
	}
	top := ch.Topics[0]
	m, e := s.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "Developer", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	root, e := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "旧 Demo 设计方案", Status: MessageDone})
	if e != nil {
		t.Fatal(e)
	}
	turn, e := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, SenderID: m.ID, Text: "已实现旧 Demo 的交互和预览功能", TriggerID: root.ID, Status: MessageStreaming})
	if e != nil {
		t.Fatal(e)
	}
	work := WorkTurn{ID: turn.ID, Root: root.ID, Trigger: root.ID, Member: m.ID}
	if e = s.startWork(work); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"one.html", "two.html"} {
		data := []byte(name)
		a := Artifact{Name: name, Kind: "file", Mime: "text/html", Digest: deliverableDigest(data)}
		if _, e = s.postShared(top.ID, m, WorkTurn{Root: root.ID, PublicationTurn: turn.ID, Trigger: root.ID, Action: "artifact_publish"}, "", &a, data); e != nil {
			t.Fatal(e)
		}
	}
	turn.Status = MessageDone
	if e = s.finishWork(turn, work, 0, 0); e != nil {
		t.Fatal(e)
	}
	items, e := s.ListChannelKnowledge(ch.ID, false)
	if e != nil || len(items) != 3 {
		t.Fatalf("expected two artifact refs and one historical stage %+v %v", items, e)
	}
	var stage KnowledgeItem
	for _, k := range items {
		if k.Artifact == nil {
			stage = k
		}
	}
	if stage.SourceMsgID != root.ID || stage.RequestMessageID != root.ID || !strings.Contains(stage.Content, "非完整完成阶段审计") || !strings.Contains(stage.Content, "E") {
		t.Fatalf("historical root incorrectly projected %+v", stage)
	}
	if e = s.DeleteKnowledge(stage.ID); e != nil {
		t.Fatal(e)
	}
	// Explicitly reset the legacy scan, simulating a retry/migration. The
	// deterministic identity and suppression survive without recreating it.
	if _, e = s.db.Exec("DELETE FROM channel_knowledge_legacy_seen;UPDATE channel_knowledge_backfill SET legacy_done=0 WHERE channel_id=?", ch.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.EnsureAutomaticKnowledge(ch.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = s.GetKnowledge(stage.ID); e == nil {
		t.Fatal("deleted historical stage resurrected")
	}
}
