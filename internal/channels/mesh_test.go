package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
)

func TestMeshOfflineRelay(t *testing.T) {
	open := func() *Store {
		s, e := Open(":memory:")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	seed := open()
	ch, e := seed.CreateChannel(Channel{Name: "chat", ProjectKey: "backend/api"})
	if e != nil {
		t.Fatal(e)
	}
	add := func(s *Store, text string) Message {
		msg, e := s.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: text})
		if e != nil {
			t.Fatal(e)
		}
		return msg
	}
	old := add(seed, "history")
	enable := func(s *Store, n int) *MeshStore {
		m, e := s.EnableMesh("workspace", n)
		if e != nil {
			t.Fatal(e)
		}
		return m
	}
	a, b, c := enable(seed, 1), enable(open(), 2), enable(open(), 3)
	sync := func(src, dst *MeshStore) {
		t.Helper()
		for {
			pos, e := dst.Cursor(src.Node)
			if e != nil {
				t.Fatal(e)
			}
			page, e := src.Page(pos)
			if e != nil {
				t.Fatal(e)
			}
			if len(page.Events) == 0 {
				return
			}
			data, _ := json.Marshal(page)
			page = MeshPage{}
			if e = json.Unmarshal(data, &page); e != nil {
				t.Fatal(e)
			}
			if _, e = dst.Apply(src.Node, pos, page); e != nil {
				t.Fatal(e)
			}
		}
	}
	sync(a, b)
	sync(b, c)
	left, right := add(b.store, "left"), add(c.store, "right")
	if left.ID == right.ID || left.ID%256 != 2 || right.ID%256 != 3 {
		t.Fatal(left.ID, right.ID)
	}
	sync(b, c)
	sync(c, b)
	sync(c, a)
	sync(a, b)
	for _, m := range []*MeshStore{a, b, c} {
		for _, msg := range []Message{old, left, right} {
			got, e := m.store.GetMessage(msg.ID)
			if e != nil || got.Text != msg.Text {
				t.Fatalf("%v %v", got, e)
			}
		}
		if owner, e := m.store.MeshOwner(ch.ID); e != nil || owner != 1 {
			t.Fatal(owner, e)
		}
	}
	if e = b.store.DeleteMessage(left.ID); e != nil {
		t.Fatal(e)
	}
	left.Text = "late"
	if e = c.store.UpdateMessage(left); e != nil {
		t.Fatal(e)
	}
	sync(b, c)
	sync(c, a)
	sync(a, b)
	for _, m := range []*MeshStore{a, b, c} {
		if _, e = m.store.GetMessage(left.ID); e == nil {
			t.Fatal("resurrected")
		}
	}
	msg, e := seed.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderMember, Status: MessageStreaming})
	if e != nil {
		t.Fatal(e)
	}
	sync(a, b)
	if e = b.store.RecoverInterrupted(time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	if got, e := b.store.GetMessage(msg.ID); e != nil || got.Status != MessageStreaming {
		t.Fatal(got, e)
	}
}

func TestMeshAtomicPageAndArtifact(t *testing.T) {
	a, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	src, err := a.EnableMesh("space", 1)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := b.EnableMesh("space", 2)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.CreateChannel(Channel{Name: "chat", ProjectKey: "frontend/web"})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := a.DefaultTopicID(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 255, 1, 12, 5}
	file := &Artifact{Name: "sample", Digest: channelmcp.Hash(data), Kind: "file"}
	if _, err = a.postShared(topic, Member{ChannelID: ch.ID}, WorkTurn{}, "", file, data); err != nil {
		t.Fatal(err)
	}
	if err = src.PublishProjects([]string{"frontend/web"}); err != nil {
		t.Fatal(err)
	}
	p, err := src.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	p.Events[len(p.Events)-1].Seq++
	if _, err = dst.Apply(1, 0, p); err == nil {
		t.Fatal("gap accepted")
	}
	if pos, err := dst.Cursor(1); err != nil || pos != 0 {
		t.Fatal(pos, err)
	}
	if _, err = b.GetChannel(ch.ID); err == nil {
		t.Fatal("partial page exposed")
	}
	p.Events[len(p.Events)-1].Seq--
	if _, err = dst.Apply(1, 0, p); err != nil {
		t.Fatal(err)
	}
	if _, got, err := b.Artifact(topic, file.ID, 1); err != nil || !bytes.Equal(got, data) {
		t.Fatal(got, err)
	}
	if names, err := dst.ProjectNames(); err != nil || len(names) != 1 || names[0] != "frontend/web" {
		t.Fatal(names, err)
	}
	if err = b.requireExecutionOwner(ch.ID); err == nil {
		t.Fatal("replica may execute owner tasks")
	}
	if _, err = b.EnableMesh("other", 2); err == nil {
		t.Fatal("workspace identity changed")
	}
}

// Sync through the same JSON and journal paging boundaries as the network.
func meshSync(t *testing.T, src, dst *MeshStore) {
	t.Helper()
	for {
		pos, err := dst.Cursor(src.Node)
		if err != nil {
			t.Fatal(err)
		}
		p, err := src.Page(pos)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Events) == 0 {
			return
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var q MeshPage
		if err = json.Unmarshal(raw, &q); err != nil {
			t.Fatal(err)
		}
		if _, err = dst.Apply(src.Node, pos, q); err != nil {
			t.Fatal(err)
		}
	}
}

func openMeshTest(t *testing.T, path string, node int) (*Store, *MeshStore) {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	m, err := s.EnableMesh("test-mesh", node)
	if err != nil {
		t.Fatal(err)
	}
	return s, m
}

func TestMeshPartitionTopicDeleteAndArchive(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	c, cc := openMeshTest(t, ":memory:", 3)
	ch, err := a.CreateChannel(Channel{Name: "team", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := a.CreateTopic(Topic{ChannelID: ch.ID, Title: "sub"})
	if err != nil {
		t.Fatal(err)
	}
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	archiveMsg, err := b.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "archive me"})
	if err != nil {
		t.Fatal(err)
	}
	arc, err := b.ArchiveAndClearTopic(ch.ID, top.ID, "archive")
	if err != nil {
		t.Fatal(err)
	}
	if len(arc.Messages) != 1 || arc.Messages[0].ID != archiveMsg.ID {
		t.Fatal(arc)
	}
	late, err := c.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "offline"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.DeleteTopic(top.ID); err != nil {
		t.Fatal(err)
	}
	// Receive children before deletion at C, after deletion at A, and via C at B.
	meshSync(t, bb, cc)
	meshSync(t, aa, cc)
	meshSync(t, cc, aa)
	meshSync(t, cc, bb)
	meshSync(t, aa, bb)
	for _, s := range []*Store{a, b, c} {
		if _, err = s.GetTopic(top.ID); err == nil {
			t.Fatal("topic resurrected")
		}
		if _, err = s.GetMessage(late.ID); err == nil {
			t.Fatal("orphan offline message retained")
		}
		got, err := s.GetTopicArchive(arc.ID)
		if err != nil || len(got.Messages) != 1 || got.Messages[0].ID != archiveMsg.ID {
			t.Fatalf("archive diverged: %+v %v", got, err)
		}
	}
}

func TestMeshPartitionArtifactBranches(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	c, cc := openMeshTest(t, ":memory:", 3)
	ch, err := a.CreateChannel(Channel{Name: "team", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := a.DefaultTopicID(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(s *Store, body string) Artifact {
		t.Helper()
		data := []byte(body)
		file := Artifact{Name: "same.txt", Digest: channelmcp.Hash(data), Kind: "file"}
		if _, err := s.postShared(topic, Member{ChannelID: ch.ID}, WorkTurn{}, "", &file, data); err != nil {
			t.Fatal(err)
		}
		return file
	}
	base := publish(a, "original")
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	left := publish(b, "left")
	right := publish(c, "right")
	left2 := publish(b, "left changed")
	if base.ID == left.ID || base.ID == right.ID || left.ID == right.ID || left2.ID != left.ID || left2.Version != 2 {
		t.Fatalf("no independent branches: %v %v %v %v", base, left, right, left2)
	}
	meshSync(t, bb, cc)
	meshSync(t, cc, aa)
	meshSync(t, aa, bb)
	for _, s := range []*Store{a, b, c} {
		for _, v := range []struct {
			f    Artifact
			body string
		}{{base, "original"}, {left, "left"}, {right, "right"}, {left2, "left changed"}} {
			_, data, err := s.Artifact(topic, v.f.ID, v.f.Version)
			if err != nil || string(data) != v.body {
				t.Fatalf("lost attachment %v %q %v", v.f, data, err)
			}
		}
		list, err := s.Artifacts(topic, false)
		if err != nil || len(list) != 4 {
			t.Fatalf("artifact list inconsistent: %v %v", list, err)
		}
	}
}

func TestMeshRestartPartialPageAndDivergentReplay(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	path := filepath.Join(t.TempDir(), "replica.sqlite")
	b, bb := openMeshTest(t, path, 2)
	ch, err := a.CreateChannel(Channel{Name: "team", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := aa.Page(0)
	if err != nil || len(p.Events) < 2 {
		t.Fatal(p, err)
	}
	partial := MeshPage{Cursor: 1, Events: p.Events[:1]}
	if partial.Events[0].Table != "channels" {
		t.Fatal(partial)
	}
	if _, err = bb.Apply(1, 0, partial); err != nil {
		t.Fatal(err)
	}
	if err = b.Close(); err != nil {
		t.Fatal(err)
	}
	b, bb = openMeshTest(t, path, 2)
	if got, err := b.GetChannel(ch.ID); err != nil || len(got.Topics) != 0 {
		t.Fatalf("legacy restart invented a topic: %v %v", got, err)
	}
	meshSync(t, aa, bb)
	if got, err := b.GetChannel(ch.ID); err != nil || len(got.Topics) != 1 {
		t.Fatalf("topic missing or duplicated: %v %v", got, err)
	}
	// A real third node forwards exactly the same origin entries and may retry.
	_, cc := openMeshTest(t, ":memory:", 3)
	meshSync(t, aa, cc)
	third, err := cc.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	third.Events[0].Clock++
	if _, err = bb.Apply(3, 0, third); err == nil {
		t.Fatal("conflicting replay accepted")
	}
	if got, _ := bb.Cursor(3); got != 0 {
		t.Fatal(got)
	}
	third.Events[0].Clock--
	if changed, err := bb.Apply(3, 0, third); err != nil || changed {
		t.Fatalf("valid duplicate changed replica: %v %v", changed, err)
	}
	// Retry with an outdated cursor including an empty page must not succeed.
	if _, err = bb.Apply(3, 0, MeshPage{}); err == nil {
		t.Fatal("stale empty page accepted")
	}
}

func TestMeshConcurrentOfflineWritesAndExecutionOwner(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	c, cc := openMeshTest(t, ":memory:", 3)
	ch, err := a.CreateChannel(Channel{Name: "team", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := a.DefaultTopicID(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	const count = 48
	results := make(chan Message, count*3)
	errs := make(chan error, count*3)
	var wg sync.WaitGroup
	for _, s := range []*Store{a, b, c} {
		for i := 0; i < count; i++ {
			wg.Add(1)
			go func(s *Store, i int) {
				defer wg.Done()
				msg, err := s.AppendMessage(Message{ChannelID: ch.ID, TopicID: top, SenderType: SenderUser, Text: fmt.Sprintf("%d/%d <yes>", s.meshNode.Load(), i)})
				if err != nil {
					errs <- err
					return
				}
				results <- msg
			}(s, i)
		}
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	all := map[int64]string{}
	for msg := range results {
		if _, ok := all[msg.ID]; ok {
			t.Fatalf("duplicate ID %d", msg.ID)
		}
		all[msg.ID] = msg.Text
	}
	if len(all) != count*3 {
		t.Fatal(len(all))
	}
	meshSync(t, bb, cc)
	meshSync(t, cc, aa)
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	for _, s := range []*Store{a, b, c} {
		got, err := s.ListTopicMessages(top, 0)
		if err != nil || len(got) != len(all) {
			t.Fatalf("replica count %v %v", len(got), err)
		}
		for _, msg := range got {
			if all[msg.ID] != msg.Text {
				t.Fatalf("diverged: %v", msg)
			}
		}
	}
	driver := &fakeDriver{}
	h := NewHub(b, driver, nil)
	if _, err := h.SendUserMessage(context.Background(), ch.ID, top, "should not send"); err == nil {
		t.Fatal("nonowner send accepted")
	}
	if _, err := h.EditAndRerun(context.Background(), EditRequest{ChannelID: ch.ID, TopicID: top, MessageID: 1, Text: "bad"}); err == nil {
		t.Fatal("nonowner edit accepted")
	}
	if _, ok := driver.pop(); ok {
		t.Fatal("replica dispatched local agent")
	}
	if got, err := b.ListTopicMessages(top, 0); err != nil || len(got) != len(all) {
		t.Fatalf("nonowner mutated messages: %v %v", len(got), err)
	}
}

func TestMeshProfileDeletionCannotRestoreLink(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	c, cc := openMeshTest(t, ":memory:", 3)
	prof, err := a.CreateMemberProfile(MemberProfile{Name: "test", AgentKind: "codex", WorkDir: "/workspace"})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.FindOrCreateDMByProfile(prof)
	if err != nil {
		t.Fatal(err)
	}
	member, ok := ch.DMMember()
	if !ok {
		t.Fatal(ch)
	}
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	if err = a.DeleteMemberProfile(prof.ID); err != nil {
		t.Fatal(err)
	}
	// Emit many local changes after partition so the concurrent stale member
	// and DM row win LWW without being allowed to restore the deleted link.
	for i := 0; i < 10; i++ {
		if err = b.SetChannelAvatar(ch.ID, fmt.Sprintf("avatar-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	member.DisplayName = "Offline edited"
	if _, _, err = b.UpdateMember(member); err != nil {
		t.Fatal(err)
	}
	meshSync(t, bb, cc)
	meshSync(t, aa, cc)
	meshSync(t, cc, aa)
	meshSync(t, cc, bb)
	for _, s := range []*Store{a, b, c} {
		if _, err = s.GetMemberProfile(prof.ID); err == nil {
			t.Fatal("profile revived")
		}
		got, err := s.GetChannel(ch.ID)
		if err != nil || got.DMProfileID != "" {
			t.Fatalf("stale DM profile link: %v %v", got, err)
		}
		m, ok := got.DMMember()
		if !ok || m.ProfileID != "" {
			t.Fatalf("stale member profile link: %v", m)
		}
	}
	if _, err = a.CreateMemberProfile(prof); err == nil {
		t.Fatal("reused tombstoned profile id")
	}
}

func TestMeshReplicaDisablesOwnerRuntime(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	ch, err := a.CreateChannel(Channel{Name: "team", ProjectKey: "p", Members: []Member{{DisplayName: "bot", AgentKind: "codex", WorkDir: "/workspace", Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := a.DefaultTopicID(ch.ID)
	if err != nil || len(ch.Members) != 1 {
		t.Fatal(ch, err)
	}
	member := ch.Members[0]
	meshSync(t, aa, bb)
	driver := &fakeDriver{}
	h := NewHub(a, driver, nil)
	msg, err := a.AppendMessage(Message{ChannelID: ch.ID, TopicID: topic, SenderType: SenderMember, SenderID: member.ID, Status: MessageStreaming})
	if err != nil {
		t.Fatal(err)
	}
	key := SessionKey(ch.ID, topic, member.ID)
	h.live[key] = &memberLive{activeMsgID: msg.ID, attempt: "old", sessionAgent: member.AgentKind, sessionEndpoint: hostDirKey(member.Remote, member.WorkDir), hasActiveSession: true, scope: ch.Collaboration.scope()}
	if err = b.SetMemberEnabled(ch.ID, member.ID, false); err != nil {
		t.Fatal(err)
	}
	meshSync(t, bb, aa)
	h.ReconcileMeshRuntime()
	if h.IsActiveAttempt(key, "old") {
		t.Fatal("deleted/disabled turn active")
	}
	if len(driver.closed) != 1 || driver.closed[0] != key {
		t.Fatalf("not closed: %v", driver.closed)
	}
	if got, err := a.GetMessage(msg.ID); err != nil || got.Status != MessageCancelled {
		t.Fatalf("placeholder left active %v %v", got, err)
	}
	meshSync(t, aa, bb)
	if got, err := b.GetMessage(msg.ID); err != nil || got.Status != MessageCancelled {
		t.Fatalf("cancel did not replicate: %v %v", got, err)
	}
	h.ReconcileMeshRuntime()
	if len(driver.closed) != 1 {
		t.Fatal("duplicate close")
	}
	// A new locally owned runtime after re-enabling must also be invalidated
	// by another replica deleting the entire topic while that runtime exists.
	if err = a.SetMemberEnabled(ch.ID, member.ID, true); err != nil {
		t.Fatal(err)
	}
	other, err := a.CreateTopic(Topic{ChannelID: ch.ID, Title: "delete during runtime"})
	if err != nil {
		t.Fatal(err)
	}
	otherMsg, err := a.AppendMessage(Message{ChannelID: ch.ID, TopicID: other.ID, SenderType: SenderMember, SenderID: member.ID, Status: MessageStreaming})
	if err != nil {
		t.Fatal(err)
	}
	otherKey := SessionKey(ch.ID, other.ID, member.ID)
	h.live[otherKey] = &memberLive{activeMsgID: otherMsg.ID, attempt: "delete", sessionAgent: member.AgentKind, sessionEndpoint: hostDirKey(member.Remote, member.WorkDir), hasActiveSession: true, scope: ch.Collaboration.scope()}
	meshSync(t, aa, bb)
	if _, err = b.DeleteTopic(other.ID); err != nil {
		t.Fatal(err)
	}
	meshSync(t, bb, aa)
	h.ReconcileMeshRuntime()
	if h.IsActiveAttempt(otherKey, "delete") || len(driver.closed) != 2 || driver.closed[1] != otherKey {
		t.Fatal("remote deletion did not terminate local runtime", driver.closed)
	}
	if _, err = a.GetMessage(otherMsg.ID); err == nil {
		t.Fatal("deleted active message revived")
	}
}

func TestMeshRejectsCallerChosenOwnerIdentity(t *testing.T) {
	a, aa := openMeshTest(t, ":memory:", 1)
	b, bb := openMeshTest(t, ":memory:", 2)
	for _, s := range []*Store{a, b} {
		if _, err := s.CreateChannel(Channel{ID: "ch-shared", Name: "same request", ProjectKey: "p"}); err == nil {
			t.Fatal("caller chose mesh execution identity")
		}
		if got, err := s.ListChannels(); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
	left, err := a.CreateChannel(Channel{Name: "same request", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	right, err := b.CreateChannel(Channel{Name: "same request", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if left.ID == right.ID || !strings.HasPrefix(left.ID, "ch-01-") || !strings.HasPrefix(right.ID, "ch-02-") {
		t.Fatal(left.ID, right.ID)
	}
	meshSync(t, aa, bb)
	meshSync(t, bb, aa)
	for _, s := range []*Store{a, b} {
		for i, id := range []string{left.ID, right.ID} {
			if owner, err := s.MeshOwner(id); err != nil || owner != i+1 {
				t.Fatal(id, owner, err)
			}
		}
	}
	standalone, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer standalone.Close()
	if ch, err := standalone.CreateChannel(Channel{ID: "ch-shared", Name: "legacy", ProjectKey: "p"}); err != nil || ch.ID != "ch-shared" {
		t.Fatal(ch, err)
	}
	m, err := standalone.EnableMesh("seed", 1)
	if err != nil {
		t.Fatal(err)
	}
	if owner, err := m.store.MeshOwner("ch-shared"); err != nil || owner != 1 {
		t.Fatal(owner, err)
	}
}

func TestMeshInitialHistoryWindowAndOldDependencyReactivation(t *testing.T) {
	a, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ch, err := a.CreateChannel(Channel{Name: "legacy", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := a.DefaultTopicID(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.AddDate(0, 0, -30)
	put := func(text string, at time.Time, trigger int64) Message {
		t.Helper()
		v, err := a.AppendMessage(Message{ChannelID: ch.ID, TopicID: topic, SenderType: SenderUser, Status: MessageDone, Text: text, CreatedAt: at, TriggerID: trigger})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	absent := put("old ordinary", old, 0)
	oldDelete := put("old delete", old, 0)
	futureRef := put("future thread root", old, 0)
	futureWorkRef := put("future work reference", old, 0)
	oldTrigger := put("old trigger", old, 0)
	oldParent := put("old parent", old, 0)
	oldKnow := put("old knowledge source", old, 0)
	recent := put("within seven days", now.AddDate(0, 0, -3), oldTrigger.ID)
	outside := put("outside seven days but inside custom 10", now.AddDate(0, 0, -8), 0)
	thread, err := a.FindOrCreateMessageThread(ch.ID, oldParent)
	if err != nil {
		t.Fatal(err)
	}
	know, err := a.AddKnowledge(KnowledgeItem{ChannelID: ch.ID, TopicID: topic, SourceMsgID: oldKnow.ID, Title: "retained", Content: "knowledge"})
	if err != nil {
		t.Fatal(err)
	}
	// Old archive payloads and old attachments stay local; active metadata is retained.
	arcTopic, err := a.CreateTopic(Topic{ChannelID: ch.ID, Title: "archive"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.AppendMessage(Message{ChannelID: ch.ID, TopicID: arcTopic.ID, SenderType: SenderUser, Text: "old archive"}); err != nil {
		t.Fatal(err)
	}
	arc, err := a.ArchiveAndClearTopic(ch.ID, arcTopic.ID, "archive")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec("UPDATE channel_topic_archives SET created_at=? WHERE id=?", old.UnixMilli(), arc.ID); err != nil {
		t.Fatal(err)
	}
	data := []byte("old body")
	f := Artifact{Name: "legacy.txt", Digest: channelmcp.Hash(data), Kind: "file"}
	if _, err = a.postShared(topic, Member{ChannelID: ch.ID}, WorkTurn{}, "", &f, data); err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec("UPDATE channel_messages SET created_at=? WHERE id=?", old.UnixMilli(), f.Message); err != nil {
		t.Fatal(err)
	}
	aa, err := a.EnableMesh("history", 1)
	if err != nil {
		t.Fatal(err)
	}
	openReplica := func(slot int) *MeshStore {
		t.Helper()
		s, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		m, err := s.EnableMesh("history", slot)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	bb, cc := openReplica(2), openReplica(3)
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	for _, s := range []*Store{bb.store, cc.store} {
		for _, v := range []Message{absent, oldDelete, futureRef, futureWorkRef, outside, {ID: f.Message}} {
			if _, err = s.GetMessage(v.ID); err == nil {
				t.Fatalf("old timeline row %d imported", v.ID)
			}
		}
		for _, v := range []Message{recent, oldTrigger, oldParent, oldKnow} {
			if _, err = s.GetMessage(v.ID); err != nil {
				t.Fatalf("required message %d absent: %v", v.ID, err)
			}
		}
		if _, err = s.GetTopic(thread.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.GetKnowledge(know.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = s.GetTopicArchive(arc.ID); err == nil {
			t.Fatal("old archive imported")
		}
	}
	for _, v := range []Message{absent, oldDelete, futureRef, futureWorkRef, outside, {ID: f.Message}} {
		if _, err = a.GetMessage(v.ID); err != nil {
			t.Fatalf("source history deleted: %v", err)
		}
	}
	if _, err = a.GetTopicArchive(arc.ID); err != nil {
		t.Fatal(err)
	}
	// Old rows modified/deleted after enrollment are actual live mutations, not history.
	absent.Text = "edited after joining"
	if err = a.UpdateMessage(absent); err != nil {
		t.Fatal(err)
	}
	if err = a.DeleteMessage(oldDelete.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = a.postShared(topic, Member{ChannelID: ch.ID}, WorkTurn{Reference: futureWorkRef.ID}, "new decision", nil, nil); err != nil {
		t.Fatal(err)
	}
	futureThread, err := a.FindOrCreateMessageThread(ch.ID, futureRef)
	if err != nil {
		t.Fatal(err)
	}
	newData := []byte("new body")
	next := Artifact{Name: f.Name, Digest: channelmcp.Hash(newData), Kind: f.Kind}
	if _, err = a.postShared(topic, Member{ChannelID: ch.ID}, WorkTurn{}, "", &next, newData); err != nil {
		t.Fatal(err)
	}
	if next.ID != f.ID || next.Version != 2 {
		t.Fatalf("old artifact branch changed: %v %v", f, next)
	}
	meshSync(t, aa, bb)
	meshSync(t, bb, cc)
	meshSync(t, cc, aa)
	for _, s := range []*Store{a, bb.store, cc.store} {
		got, err := s.GetMessage(absent.ID)
		if err != nil || got.Text != absent.Text {
			t.Fatal(got, err)
		}
		if _, err = s.GetMessage(oldDelete.ID); err == nil {
			t.Fatal("deleted old row")
		}
		if _, err = s.GetMessage(futureRef.ID); err != nil {
			t.Fatal("old referenced root missing", err)
		}
		if _, err = s.GetMessage(futureWorkRef.ID); err != nil {
			t.Fatal("old WorkTurn reference missing", err)
		}
		if _, err = s.GetTopic(futureThread.ID); err != nil {
			t.Fatal(err)
		}
		for _, version := range []int{1, 2} {
			_, body, err := s.Artifact(topic, f.ID, version)
			want := data
			if version == 2 {
				want = newData
			}
			if err != nil || !bytes.Equal(body, want) {
				t.Fatal(version, body, err)
			}
		}
	}
	if peerSeq, err := cc.Progress(); err != nil {
		t.Fatal(err)
	} else if ownerSeq, err := aa.Progress(); err != nil || !reflect.DeepEqual(peerSeq, ownerSeq) {
		t.Fatal(peerSeq, ownerSeq, err)
	}
	// Reopening with a different history window cannot alter established IDs or logs.
	before, err := aa.Progress()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.EnableMeshWithHistory("history", 1, 365); err != nil {
		t.Fatal(err)
	}
	if after, err := aa.Progress(); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal(before, after, err)
	}
}

func TestMeshHistoryWindowNeverRewritesEnrolledFullLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing-full.sqlite")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := a.CreateChannel(Channel{Name: "legacy full", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().AddDate(0, 0, -30)
	old, err := a.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "historical full log", CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	aa, err := a.EnableMeshWithHistory("existing", 1, 365)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the already released complete journal, which had no seed policy
	// marker. Upgrading must preserve every sequence and its full payload.
	if _, err = a.db.Exec("DELETE FROM mesh_seed_policy"); err != nil {
		t.Fatal(err)
	}
	before, err := aa.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	a, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	aa, err = a.EnableMesh("existing", 1)
	if err != nil {
		t.Fatal(err)
	}
	after, err := aa.Page(0)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("established journal changed", err)
	}
	b, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	bb, err := b.EnableMesh("existing", 2)
	if err != nil {
		t.Fatal(err)
	}
	// Until an explicit frontier-aware bootstrap protocol is introduced, a new
	// member of an already-full mesh receives the existing complete journal.
	// Never silently omit entries in a per-origin sequence.
	meshSync(t, aa, bb)
	if got, err := b.GetMessage(old.ID); err != nil || got.Text != old.Text {
		t.Fatal(got, err)
	}
	if aProgress, err := aa.Progress(); err != nil {
		t.Fatal(err)
	} else if bProgress, err := bb.Progress(); err != nil || !reflect.DeepEqual(aProgress, bProgress) {
		t.Fatal(aProgress, bProgress, err)
	}
}

func TestMeshCustomHistoryWindow(t *testing.T) {
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ch, err := s.CreateChannel(Channel{Name: "custom window", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.AppendMessage(Message{ChannelID: ch.ID, SenderType: SenderUser, Text: "eight days", CreatedAt: time.Now().AddDate(0, 0, -8)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.EnableMeshWithHistory("custom", 1, 0); err == nil {
		t.Fatal("invalid history days accepted")
	}
	m, err := s.EnableMeshWithHistory("custom", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Page(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range p.Events {
		if e.Table == "channel_messages" && e.Key == fmt.Sprint(old.ID) {
			return
		}
	}
	t.Fatal("custom history window ignored")
}
