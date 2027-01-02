package channels

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func stageItems(t *testing.T, s *Store, ch, topic string) map[int64]Deliverable {
	t.Helper()
	r, e := s.ListDeliverables(ch, topic, 0, "", 100, "", "", 0)
	if e != nil {
		t.Fatal(e)
	}
	out := map[int64]Deliverable{}
	for _, d := range r.Items {
		if d.Kind == "stage" {
			out[d.RequestMessageID] = d
		}
	}
	return out
}
func TestDeliveryStageParallelQueueAndNewQuotedRequest(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	root, e := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "implement", []string{a.ID, b.ID}, nil)
	if e != nil {
		t.Fatal(e)
	}
	first, _ := d.pop()
	second, _ := d.pop()
	if first.MessageID == 0 || second.MessageID == 0 {
		t.Fatal("missing parallel turns")
	}
	if stage := stageItems(t, h.store, ch.ID, top.ID)[root.ID]; stage.Status != "streaming" || stage.TurnCount != 2 {
		t.Fatalf("parallel stage %+v", stage)
	}
	next, e := h.SendUserReply(ctx, ch.ID, top.ID, "new requirement", []string{a.ID}, nil, false, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	stages := stageItems(t, h.store, ch.ID, top.ID)
	if stages[next.ID].Status != "streaming" || stages[next.ID].TurnCount != 0 || stages[root.ID].TurnCount != 2 {
		t.Fatalf("queued new requirement %+v", stages)
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, first.Attempt, "first complete", 0, nil)
	queued, ok := d.pop()
	if !ok || queued.Member.ID != a.ID {
		t.Fatal("queued req not dispatched")
	}
	stages = stageItems(t, h.store, ch.ID, top.ID)
	if stages[root.ID].Status != "streaming" || stages[next.ID].Status != "streaming" || stages[next.ID].TurnCount != 1 {
		t.Fatalf("cross-stage queue %+v", stages)
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, b.ID, second.Attempt, "verified", 0, nil)
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, queued.Attempt, "new request completed", 0, nil)
	stages = stageItems(t, h.store, ch.ID, top.ID)
	if stages[root.ID].Status != "done" || stages[root.ID].TurnCount != 2 || stages[next.ID].Status != "done" || stages[next.ID].TurnCount != 1 {
		t.Fatalf("settled stages %+v", stages)
	}
	page, e := h.store.ListDeliverables(ch.ID, top.ID, 0, "", 1, "", "", 0)
	if e != nil || len(page.Items) != 1 || page.NextID == "" || page.Items[0].RequestMessageID != next.ID {
		t.Fatalf("stage page %+v %v", page, e)
	}
	page2, e := h.store.ListDeliverables(ch.ID, top.ID, page.NextBefore, page.NextID, 1, "", "", 0)
	if e != nil || len(page2.Items) != 1 || page2.Items[0].RequestMessageID != root.ID || page2.Items[0].TurnCount != 2 {
		t.Fatalf("stage page2 %+v %v", page2, e)
	}
	children, e := h.store.ListDeliverables(ch.ID, top.ID, 0, "", 1, "", stages[root.ID].StageID, 0)
	if e != nil || len(children.Items) != 1 || children.Items[0].Kind != "turn" || children.NextID == "" {
		t.Fatalf("children %+v %v", children, e)
	}
	children2, e := h.store.ListDeliverables(ch.ID, top.ID, children.NextBefore, children.NextID, 1, "", stages[root.ID].StageID, 0)
	if e != nil || len(children2.Items) != 1 || children2.Items[0].RequestMessageID != root.ID || children.Items[0].ID == children2.Items[0].ID {
		t.Fatalf("children2 %+v %v", children2, e)
	}
	exact, e := h.store.ListDeliverables(ch.ID, top.ID, 0, "", 20, "", "", first.MessageID)
	if e != nil || len(exact.Items) != 1 || exact.Items[0].Kind != "turn" || exact.Items[0].MessageID != first.MessageID {
		t.Fatalf("exact child %+v %v", exact, e)
	}
}
func TestDeliveryStageRelayFailureAndCancel(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	ctx := context.Background()
	ch.Collaboration.EnableLegacyMentionRelay = true
	ch.MaxAutoHops = 3
	if _, e := h.store.UpdateChannel(ch); e != nil {
		t.Fatal(e)
	}
	root, e := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "task", []string{a.ID}, nil)
	if e != nil {
		t.Fatal(e)
	}
	req, _ := d.pop()
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, req.Attempt, "[[请求:@qa verify result]]", 0, nil)
	relay, ok := d.pop()
	if !ok || relay.Member.ID != b.ID {
		t.Fatal("no relay")
	}
	stage := stageItems(t, h.store, ch.ID, top.ID)[root.ID]
	if stage.Status != "streaming" || stage.TurnCount != 2 {
		t.Fatalf("relay stage %+v", stage)
	}
	h.FailAttempt(ch.ID, top.ID, b.ID, relay.Attempt, "fixture failed")
	stage = stageItems(t, h.store, ch.ID, top.ID)[root.ID]
	if stage.Status != "error" || stage.TurnCount != 2 {
		t.Fatalf("failed stage %+v", stage)
	}
	next, e := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "more", []string{a.ID}, nil)
	if e != nil {
		t.Fatal(e)
	}
	_, _ = d.pop()
	queued, e := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "queued", []string{a.ID}, nil)
	if e != nil {
		t.Fatal(e)
	}
	h.CancelMember(ch.ID, top.ID, a.ID)
	deadline := time.Now().Add(3 * time.Second)
	for {
		stages := stageItems(t, h.store, ch.ID, top.ID)
		if stages[next.ID].Status == "cancelled" && stages[queued.ID].Status == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cancel %+v", stages)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func TestDeliveryStageLegacyAndLargeHistoryPagination(t *testing.T) {
	s := openTestStore(t)
	ch, e := s.CreateChannel(Channel{Name: "group", ProjectKey: "my-app"})
	if e != nil {
		t.Fatal(e)
	}
	top := ch.Topics[0]
	ctxTime := time.Now().Add(-time.Hour)
	roots := []int64{}
	for i := 0; i < 150; i++ {
		u, e := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: fmt.Sprintf("request-%d", i), CreatedAt: ctxTime.Add(time.Duration(i) * time.Second), Status: MessageDone})
		if e != nil {
			t.Fatal(e)
		}
		roots = append(roots, u.ID)
		prev := u.ID
		for j := 0; j < 4; j++ {
			m, e := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, TriggerID: prev, Text: "result", Status: MessageDone})
			if e != nil {
				t.Fatal(e)
			}
			if e = s.PutDeliverable(Deliverable{ChannelID: ch.ID, TopicID: top.ID, MessageID: m.ID, Kind: "turn", Status: "done", Title: "legacy result", Changes: []DeliverableChange{{Path: "main.go", Operation: "modify"}}}, nil); e != nil {
				t.Fatal(e)
			}
			prev = m.ID
		}
	}
	start := time.Now()
	seen := map[int64]bool{}
	var cursor int64
	var nextID string
	for {
		page, e := s.ListDeliverables(ch.ID, top.ID, cursor, nextID, 17, "", "", 0)
		if e != nil {
			t.Fatal(e)
		}
		for _, d := range page.Items {
			if d.Kind != "stage" || d.TurnCount != 4 || d.FileCount != 1 || seen[d.RequestMessageID] {
				t.Fatalf("legacy stage %+v", d)
			}
			seen[d.RequestMessageID] = true
		}
		if page.NextID == "" {
			break
		}
		cursor, nextID = page.NextBefore, page.NextID
	}
	if len(seen) != len(roots) {
		t.Fatalf("stage pages %d/%d", len(seen), len(roots))
	}
	t.Logf("stage pagination %d roots, 600 legacy turns took %s", len(roots), time.Since(start))
}

func TestDeliveryStageRecoveryAndQueueRemoval(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	ctx := context.Background()
	r, _ := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "first", []string{a.ID}, nil)
	_, _ = d.pop()
	q, _ := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "queued", []string{a.ID}, nil)
	h.ClearQueued(ch.ID, top.ID, a.ID)
	stages := stageItems(t, h.store, ch.ID, top.ID)
	if stages[q.ID].Status != "cancelled" || stages[r.ID].Status != "streaming" {
		t.Fatalf("queue remove %+v", stages)
	}
	if e := h.store.RecoverInterrupted(time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	if e := h.store.RecoverDeliverables(); e != nil {
		t.Fatal(e)
	}
	stages = stageItems(t, h.store, ch.ID, top.ID)
	if stages[r.ID].Status != "cancelled" || stages[r.ID].SyncState == "partial" && stages[r.ID].TurnCount == 0 {
		t.Fatalf("recovery %+v", stages)
	}
}
func TestDeliveryStageLegacyScopeAndSecretTitle(t *testing.T) {
	s := openTestStore(t)
	ch, _ := s.CreateChannel(Channel{Name: "group", ProjectKey: "my-app"})
	top := ch.Topics[0]
	other, e := s.CreateTopic(Topic{ChannelID: ch.ID, Title: "other"})
	if e != nil {
		t.Fatal(e)
	}
	u, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Status: MessageDone, Text: "password=example-private-123456"})
	m, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, Status: MessageDone, TriggerID: u.ID})
	cross, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: other.ID, SenderType: SenderMember, Status: MessageDone, TriggerID: u.ID})
	for _, msg := range []Message{m, cross} {
		if e = s.PutDeliverable(Deliverable{ChannelID: ch.ID, TopicID: msg.TopicID, MessageID: msg.ID, Kind: "turn", Status: "done", Summary: "verified"}, nil); e != nil {
			t.Fatal(e)
		}
	}
	stages := stageItems(t, s, ch.ID, top.ID)
	if stages[u.ID].Title != "User request" || stages[u.ID].RequestTitle != "User request" || stages[u.ID].Summary != "verified" || stages[u.ID].Initiator != "" {
		t.Fatalf("sensitive title leaked %+v", stages)
	}
	r, e := s.ListDeliverables(ch.ID, other.ID, 0, "", 20, "", "", 0)
	if e != nil || len(r.Items) != 1 || r.Items[0].Kind != "turn" || r.Items[0].RequestMessageID != 0 {
		t.Fatalf("cross scope %+v %v", r, e)
	}
	r, e = s.ListDeliverables(ch.ID, other.ID, 0, "", 20, "", stages[u.ID].StageID, 0)
	if e != nil || len(r.Items) != 0 {
		t.Fatalf("cross scope query %+v %v", r, e)
	}
}

func TestDeliveryStageTwoHopQuotaFailover(t *testing.T) {
	h, d, ch, top, a, b := quotaTeam(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	c, err := h.store.AddMember(Member{ChannelID: ch.ID, Handle: "second-backup", DisplayName: "Second backup", AgentKind: "opencode", WorkDir: a.WorkDir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch, err = h.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	ch.MaxAutoHops = 4
	if _, err = h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	root, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "complete requirement across two quota takeovers", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok || first.Member.ID != a.ID {
		t.Fatal("original turn missing")
	}
	h.FailAttempt(ch.ID, top.ID, a.ID, first.Attempt, "insufficient_quota")
	second, ok := d.pop()
	if !ok || second.Member.ID == a.ID {
		t.Fatal("first takeover missing")
	}
	h.FailAttempt(ch.ID, top.ID, second.Member.ID, second.Attempt, "insufficient_quota")
	third, ok := d.pop()
	if !ok || third.Member.ID == a.ID || third.Member.ID == second.Member.ID || (third.Member.ID != b.ID && third.Member.ID != c.ID) {
		t.Fatalf("second takeover missing %+v", third)
	}
	stage := stageItems(t, h.store, ch.ID, top.ID)[root.ID]
	if stage.Status != "streaming" || stage.TurnCount != 3 {
		t.Fatalf("stage prematurely settled %+v", stage)
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, third.Member.ID, third.Attempt, "verified and completed", 0, nil)
	w, err := h.store.Workspace(top.ID)
	if err != nil || w.Turn(second.MessageID).Replaces != first.MessageID || w.Turn(third.MessageID).Replaces != second.MessageID {
		t.Fatalf("not a real takeover chain: %v %+v", err, w.Turns)
	}
	stage = stageItems(t, h.store, ch.ID, top.ID)[root.ID]
	if stage.Status != "done" || stage.TurnCount != 3 {
		t.Fatalf("two-hop recovery not reflected %+v", stage)
	}
	raw, err := h.store.ListDeliverables(ch.ID, top.ID, 0, "", 10, "", stage.StageID, 0)
	if err != nil || len(raw.Items) != 3 {
		t.Fatalf("lost raw evidence %+v %v", raw, err)
	}
	failures := 0
	for _, r := range raw.Items {
		if r.Status == "error" {
			failures++
		}
	}
	if failures != 2 {
		t.Fatalf("failed attempts lost: %+v", raw.Items)
	}
}

func TestDeliveryStageRecoveryGraphScopedAndCycleSafe(t *testing.T) {
	s := openTestStore(t)
	ch, e := s.CreateChannel(Channel{Name: "group", ProjectKey: "my-app"})
	if e != nil {
		t.Fatal(e)
	}
	top := ch.Topics[0]
	u, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "unresolved", Status: MessageDone})
	other, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "separate request", Status: MessageDone})
	a, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, TriggerID: u.ID, Status: MessageStreaming})
	b, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, TriggerID: u.ID, Status: MessageStreaming})
	c, _ := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderMember, TriggerID: other.ID, Status: MessageStreaming})
	// A malformed A↔B cycle cannot recover itself; a successful replacement
	// belonging to a different user-request stage must not recover either.
	for _, x := range []struct {
		msg            Message
		root, replaces int64
		status         MessageStatus
	}{{a, u.ID, b.ID, MessageError}, {b, u.ID, a.ID, MessageError}, {c, other.ID, b.ID, MessageDone}} {
		if e = s.startWork(WorkTurn{ID: x.msg.ID, Root: x.root, Trigger: x.root, Replaces: x.replaces}); e != nil {
			t.Fatal(e)
		}
		if e = s.UpdateMessage(Message{ID: x.msg.ID, Status: x.status}); e != nil {
			t.Fatal(e)
		}
		if e = s.PutDeliverable(Deliverable{ChannelID: ch.ID, TopicID: top.ID, MessageID: x.msg.ID, Kind: "turn", Status: string(x.status)}, nil); e != nil {
			t.Fatal(e)
		}
	}
	stages := stageItems(t, s, ch.ID, top.ID)
	if stages[u.ID].Status != "error" || stages[u.ID].TurnCount != 2 || stages[other.ID].Status != "done" || stages[other.ID].TurnCount != 1 {
		t.Fatalf("invalid recovery group %+v", stages)
	}
}

func TestDeliveryStageHistoricalTaskAndManualPublication(t *testing.T) {
	s := openTestStore(t)
	ch, err := s.CreateChannel(Channel{Name: "project", ProjectKey: "my-app"})
	if err != nil {
		t.Fatal(err)
	}
	topic := ch.Topics[0]
	m, err := s.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "Developer", AgentKind: "codex", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("manual image or document")
	manual := Artifact{Name: "manual.txt", Kind: "file", Digest: deliverableDigest(data), Mime: "text/plain"}
	upload, err := s.postShared(topic.ID, Member{ChannelID: ch.ID}, WorkTurn{Action: "artifact_publish"}, "", &manual, data)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("Implement original request and verify. ", 180)
	root, err := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: SenderUser, SenderName: "Owner", Text: long, TriggerID: upload.ID, Status: MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: topic.ID, SenderType: SenderMember, SenderID: m.ID, SenderName: m.Label(), Text: "Actual response; needs a decision", TriggerID: root.ID, Status: MessageStreaming})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.startWork(WorkTurn{ID: reply.ID, Root: root.ID, Trigger: root.ID, Member: m.ID, Author: m.Label(), Summary: "Actual response", Notes: []Note{{Kind: "待决", Text: "Select the final option", Source: reply.ID}}}); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateMessage(Message{ID: reply.ID, Status: MessageDone}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		v := []byte(name)
		a := Artifact{Name: name, Kind: "file", Digest: deliverableDigest(v), Mime: "text/plain"}
		if _, err = s.postShared(topic.ID, m, WorkTurn{Root: root.ID, Trigger: root.ID, Action: "artifact_publish"}, "", &a, v); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.ListDeliverables(ch.ID, topic.ID, 0, "", 20, "", "", 0)
	if err != nil || len(list.Items) != 2 {
		t.Fatalf("historical list %+v %v", list, err)
	}
	var stage Deliverable
	for _, d := range list.Items {
		if d.Kind == "stage" {
			stage = d
		} else if d.Kind != "artifact" || d.MessageID != upload.ID || d.StageID != "" {
			t.Fatalf("manual upload incorrectly grouped %+v", d)
		}
	}
	if stage.RequestMessageID != root.ID || stage.AuditCount != 0 || stage.ReplyCount != 1 || stage.ArtifactCount != 2 || stage.Coverage != "historical_reply_only" || stage.TaskStatus != "decision_needed" || len(stage.PendingNotes) != 1 || stage.PendingNotes[0].Source != reply.ID || stage.Initiator != "Owner" || len(stage.Assignees) != 1 || stage.Assignees[0] != m.Label() {
		t.Fatalf("legacy stage metadata %+v", stage)
	}
	if len(stage.Artifacts) != 2 || stage.Artifacts[0].Name != "second.txt" || stage.Artifacts[1].Name != "first.txt" || stage.Artifacts[0].MessageID <= reply.ID || stage.Artifacts[1].MessageID <= reply.ID {
		t.Fatalf("same request must show both historical publications in one stage: %+v", stage.Artifacts)
	}
	if stage.RequestText != "" || len(stage.RequestExcerpt) == 0 || len(stage.RequestExcerpt) > 800 {
		t.Fatalf("list original body leaked or absent: excerpt=%d text=%d", len(stage.RequestExcerpt), len(stage.RequestText))
	}
	exact, err := s.ListDeliverables(ch.ID, topic.ID, 0, "", 10, "", "", root.ID)
	if err != nil || len(exact.Items) != 1 || exact.Items[0].Kind != "stage" || !exact.Items[0].RequestTextTruncated || len(exact.Items[0].RequestText) > 4096 || !strings.HasPrefix(long, exact.Items[0].RequestText) {
		t.Fatalf("exact request detail %+v %v", exact, err)
	}
	children, err := s.ListDeliverables(ch.ID, topic.ID, 0, "", 20, "", stage.StageID, 0)
	if err != nil || len(children.Items) != 3 {
		t.Fatalf("legacy children %+v %v", children, err)
	}
	replies, files := 0, 0
	for _, v := range children.Items {
		if v.Kind == "reply" {
			replies++
			if len(v.Changes) != 0 || v.Coverage != "reply_only" || v.MessageID != reply.ID {
				t.Fatalf("invented historical diff %+v", v)
			}
		} else if v.Kind == "artifact" {
			files++
			if len(v.Artifacts) != 1 {
				t.Fatal("missing real publication")
			}
			a := v.Artifacts[0]
			blob, err := s.ReadArtifactChunk(ch.ID, topic.ID, a.ID, a.Version, a.Digest, 0, 0)
			if err != nil || string(blob.Data) != a.Name {
				t.Fatalf("missing exact historic artifact %v %v", blob, err)
			}
		}
	}
	if replies != 1 || files != 2 {
		t.Fatal(replies, files)
	}
	if err = s.CloseNote(topic.ID, Note{Kind: "待决", Text: "Select the final option", Source: reply.ID}); err != nil {
		t.Fatal(err)
	}
	stage = stageItems(t, s, ch.ID, topic.ID)[root.ID]
	if stage.TaskStatus != "answered" || len(stage.PendingNotes) != 0 {
		t.Fatalf("resolved decision stale %+v", stage)
	}
}

func TestDeliveryStageRuntimeApprovalAndQueuedRequirements(t *testing.T) {
	h, d, ch, top, a, _ := team(t)
	ctx := context.Background()
	root, _ := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "running request", []string{a.ID}, nil)
	first, _ := d.pop()
	next, _ := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "queued request", []string{a.ID}, nil)
	stages := stageItems(t, h.store, ch.ID, top.ID)
	active, queued := stages[root.ID], stages[next.ID]
	if active.TaskStatus != "running" || len(active.RuntimeMembers) != 1 || active.RuntimeMembers[0].MessageID != first.MessageID || queued.TaskStatus != "queued" || len(queued.RuntimeMembers) != 1 || queued.RuntimeMembers[0].QueueID == "" || queued.RuntimeMembers[0].MessageID != 0 {
		t.Fatalf("runtime scope wrong active=%+v queued=%+v", active, queued)
	}
	h.OnMemberNeedsInput(ch.ID, top.ID, a.ID, true)
	stages = stageItems(t, h.store, ch.ID, top.ID)
	if stages[root.ID].TaskStatus != "awaiting_approval" || stages[next.ID].TaskStatus != "queued" {
		t.Fatalf("approval leaked into unrelated queue %+v", stages)
	}
	h.OnMemberNeedsInput(ch.ID, top.ID, a.ID, false)
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, first.Attempt, "done", 0, nil)
	second, ok := d.pop()
	if !ok {
		t.Fatal("queue lost")
	}
	stages = stageItems(t, h.store, ch.ID, top.ID)
	if stages[root.ID].TaskStatus != "answered" || len(stages[root.ID].RuntimeMembers) != 0 || stages[next.ID].TaskStatus != "running" || stages[next.ID].RuntimeMembers[0].MessageID != second.MessageID {
		t.Fatalf("queue transition %+v", stages)
	}
}
