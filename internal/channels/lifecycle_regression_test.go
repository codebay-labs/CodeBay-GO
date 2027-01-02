package channels

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/cron"
)

type lifecycleSnapshotter struct {
	fakeSnapshotter
	onCapture func()
}

func (s *lifecycleSnapshotter) Capture(ctx context.Context, remote, dir string) string {
	if s.onCapture != nil {
		s.onCapture()
	}
	return s.fakeSnapshotter.Capture(ctx, remote, dir)
}
func (s *lifecycleSnapshotter) Revert(context.Context, string, string, string) (string, error) {
	return "", errors.New("fixture revert failure")
}

func TestSnapshotCancelDuringCapture(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	c = workerChannel(t, h, c)
	h.SetSnapshotter(&lifecycleSnapshotter{onCapture: func() { h.CancelMember(c.ID, top.ID, a.ID) }})
	if _, err := h.SendUserMessageWithMentions(context.Background(), c.ID, top.ID, "start", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("cancelled turn reached driver")
	}
	if snaps, err := h.ListTopicSnapshots(top.ID); err != nil || len(snaps) != 0 {
		t.Fatal("stale snapshot", snaps, err)
	}
}

func TestSnapshotCapturedBeforeWorkspaceMarkerRelease(t *testing.T) {
	h, d, c, top, a, b := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	b.WorkDir = a.WorkDir
	if _, _, err := h.store.UpdateMember(b); err != nil {
		t.Fatal(err)
	}
	h.SetWorkspaceIsolator(&fakeIsolator{})
	snap := &lifecycleSnapshotter{}
	h.SetSnapshotter(snap)
	if _, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "start", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	var next TurnRequest
	var popped bool
	snap.onCapture = func() {
		snap.onCapture = nil
		if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "@qa next"); err != nil {
			t.Fatal(err)
		}
		next, popped = d.pop()
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	s, err := h.store.GetTurnSnapshot(first.MessageID)
	if err != nil || s.AfterTree == "" || s.AfterTree == s.BeforeTree {
		t.Fatal(s, err)
	}
	if !popped || next.Member.ID != b.ID || next.WorktreeBranch == "" || next.EffectiveWorkDir == a.WorkDir {
		t.Fatalf("turn started during snapshot capture = %+v (ok=%v), want isolated worktree", next, popped)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "done")
	if len(h.activeDirs) != 0 {
		t.Fatalf("active directories not released: %+v", h.activeDirs)
	}
}

func TestRestoreRejectsActiveWriterInOtherTopic(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	a.WorkDir = t.TempDir()
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	h.SetSnapshotter(&fakeSnapshotter{})
	msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "first", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")

	other, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SendUserMessageWithMentions(ctx, c.ID, other.ID, "active elsewhere", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); !ok {
		t.Fatal("other topic turn not dispatched")
	}
	req := EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "@" + a.Handle + " retry", RevertWorkspace: true}
	if _, err := h.EditAndRerun(ctx, req); err == nil || !strings.Contains(err.Error(), "正在使用") {
		t.Fatalf("restore during active writer in other topic = %v, want workspace in use error", err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("rejected edit dispatched a rerun")
	}
	h.OnTurnDone(ctx, c.ID, other.ID, a.ID, "done")
	if _, err := h.EditAndRerun(ctx, req); err != nil {
		t.Fatalf("restore after writer finished: %v", err)
	}
	if r, ok := d.pop(); !ok || r.Member.ID != a.ID {
		t.Fatalf("rerun after restore = %+v (ok=%v)", r, ok)
	}
	if len(h.activeDirs) == 0 {
		// The dispatched rerun must register its directory until it finishes.
		t.Fatal("rerun did not track active directory")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	if len(h.activeDirs) != 0 {
		t.Fatalf("active directories not released: %+v", h.activeDirs)
	}
}

func TestSnapshotFailureAbortsEdit(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	h.SetSnapshotter(&lifecycleSnapshotter{})
	msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "original", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	_, err = h.EditAndRerun(ctx, EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "@" + a.Handle + " new", ConfirmedThrough: first.MessageID, RevertWorkspace: true})
	if err == nil || !strings.Contains(err.Error(), "fixture revert failure") {
		t.Fatal("revert error lost", err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("unexpected rerun")
	}
	if got, err := h.store.GetMessage(msg.ID); err != nil || got.Text != msg.Text {
		t.Fatal(got, err)
	}
	if _, err := h.store.GetTurnSnapshot(first.MessageID); err != nil {
		t.Fatal(err)
	}
}

func TestCronRejectsStaleTicket(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	store, err := cron.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.SetCronManager(cron.NewScheduler(store, stubCronDeliverer{}, nil))
	ctx := context.Background()
	if _, err = h.SendUserMessage(ctx, c.ID, top.ID, "start"); err != nil {
		t.Fatal(err)
	}
	req, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "ok")
	if _, err = h.SendUserMessage(ctx, c.ID, top.ID, "next"); err != nil {
		t.Fatal(err)
	}
	call := channelmcp.Call{Name: "cron_manage", Args: channelmcp.Args{Action: "create", Name: "test", Schedule: "0 9 * * *", Text: "test"}}
	for _, id := range []int64{0, req.MessageID} {
		res := h.ChannelTool("", channelmcp.Ticket{ID: req.SessionKey, Turn: id, Attempt: req.Attempt}, call)
		if res.Error == "" || len(store.ListJobs()) != 0 {
			t.Fatal("accepted expired ticket", id)
		}
	}
	next, _ := d.pop()
	h.CancelMember(c.ID, top.ID, a.ID)
	if err := h.ResendMessage(ctx, c.ID, top.ID, next.MessageID); err != nil {
		t.Fatal(err)
	}
	retried, ok := d.pop()
	if !ok || retried.MessageID != next.MessageID || retried.Attempt == next.Attempt {
		t.Fatal("missing retry")
	}
	if r := h.ChannelTool("", channelmcp.Ticket{ID: next.SessionKey, Turn: next.MessageID, Attempt: next.Attempt}, call); r.Error == "" {
		t.Fatal("old attempt reused a retried card")
	}
	if r := h.ChannelTool("", channelmcp.Ticket{ID: retried.SessionKey, Turn: retried.MessageID, Attempt: retried.Attempt}, call); r.Error != "" {
		t.Fatal(r.Error)
	}
}

type lifecycleDelivery struct{ h *Hub }

func (d lifecycleDelivery) DeliverCronJob(ctx context.Context, j cron.Job, _ time.Time) (cron.DeliveryResult, error) {
	msg, err := d.h.SendExternalMessage(ctx, InboundMessage{ChannelID: j.ChannelID, TopicID: j.TopicID, Source: "cron", SenderID: "cron:" + j.ID, Text: j.Prompt})
	return cron.DeliveryResult{MessageID: msg.ID, TopicID: msg.TopicID}, err
}
func (d lifecycleDelivery) ActiveCronRuns() map[string]int { return d.h.ActiveCronRuns() }

func TestCronOverlapThroughQueueAndRelay(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	st, err := cron.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := cron.NewScheduler(st, lifecycleDelivery{h}, nil)
	job, err := s.SaveJob(cron.Job{Name: "check", ChannelID: c.ID, TopicID: top.ID, Schedule: "0 9 * * *", Prompt: "@dev check"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(want string) {
		t.Helper()
		r, err := s.RunNow(ctx, job.ID)
		if err != nil || r.Status != want {
			t.Fatalf("got %s want %s: %v", r.Status, want, err)
		}
	}
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "other"); err != nil {
		t.Fatal(err)
	}
	d.pop()
	run("ok")
	if s.RunningCount() != 1 {
		t.Fatal("delivery returned while job is queued")
	}
	run("skipped")
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "other done")
	if _, ok := d.pop(); !ok {
		t.Fatal("lost queued job")
	}
	h.OnMemberNeedsInput(c.ID, top.ID, a.ID, true)
	run("skipped")
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa verify]]")
	if r, ok := d.pop(); !ok || r.Member.ID != b.ID {
		t.Fatal("missing relay")
	}
	run("skipped")
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "done")
	run("ok")
	h.CancelTopic(c.ID, top.ID)
	if s.RunningCount() != 0 {
		t.Fatal("cancelled job still active")
	}
	run("ok")
	job.OverlapPolicy = cron.OverlapAllow
	if _, err := s.SaveJob(job); err != nil {
		t.Fatal(err)
	}
	run("ok")
}

type partialRestore struct {
	fakeSnapshotter
	calls []string
}

func (s *partialRestore) Revert(_ context.Context, _, dir, tree string) (string, error) {
	s.calls = append(s.calls, dir+":"+tree)
	if len(s.calls) == 2 {
		return "", errors.New("second workspace offline")
	}
	return "undo-first", nil
}

func TestSnapshotPartialFailureCompensates(t *testing.T) {
	h, d, c, top, a, b := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	snap := &partialRestore{}
	h.SetSnapshotter(snap)
	msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "original", []string{a.ID, b.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	second, ok := d.pop()
	if !ok {
		t.Fatal("expected two workspaces")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "done")
	_, err = h.EditAndRerun(ctx, EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "@" + a.Handle + " new", ConfirmedThrough: second.MessageID, RevertWorkspace: true})
	if err == nil || len(snap.calls) != 3 || snap.calls[2] != a.WorkDir+":undo-first" {
		t.Fatal(snap.calls, err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("partial restore triggered work")
	}
	if _, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "fresh", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); !ok {
		t.Fatal("failed restore leaked lease")
	}
}

func TestRestoreRejectsLegacyLeaseAndSharedWriterInOtherTopic(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode IsolationMode
	}{
		{name: "legacy-lease", mode: IsolationMode("lease")},
		{name: "shared", mode: IsolationShared},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, d, c, top, a, _ := team(t)
			c = workerChannel(t, h, c)
			ctx := context.Background()
			a.WorkDir = t.TempDir()
			if _, _, err := h.store.UpdateMember(a); err != nil {
				t.Fatal(err)
			}
			c.IsolationMode = tc.mode
			updated, err := h.store.UpdateChannel(c)
			if err != nil {
				t.Fatal(err)
			}
			if updated.IsolationMode != IsolationShared {
				t.Fatalf("stored mode = %q, want normalized shared", updated.IsolationMode)
			}
			h.SetSnapshotter(&fakeSnapshotter{})
			msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "first", []string{a.ID}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := d.pop(); !ok {
				t.Fatal("first turn not dispatched")
			}
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")

			other, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "other"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SendUserMessageWithMentions(ctx, c.ID, other.ID, "active elsewhere", []string{a.ID}, nil); err != nil {
				t.Fatal(err)
			}
			if _, ok := d.pop(); !ok {
				t.Fatal("other topic turn not dispatched")
			}
			req := EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "@" + a.Handle + " retry", RevertWorkspace: true}
			if _, err := h.EditAndRerun(ctx, req); err == nil || !strings.Contains(err.Error(), "正在使用") {
				t.Fatalf("restore with %s writer = %v, want workspace in use error", tc.name, err)
			}
			if _, ok := d.pop(); ok {
				t.Fatal("rejected edit dispatched a rerun")
			}
			h.OnTurnDone(ctx, c.ID, other.ID, a.ID, "done")
			if _, err := h.EditAndRerun(ctx, req); err != nil {
				t.Fatalf("restore after writer finished: %v", err)
			}
			if r, ok := d.pop(); !ok || r.Member.ID != a.ID {
				t.Fatalf("rerun after restore = %+v (ok=%v)", r, ok)
			}
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
			if len(h.activeDirs) != 0 {
				t.Fatalf("active directories not released: %+v", h.activeDirs)
			}
		})
	}
}

type blockingRevertSnapshotter struct {
	fakeSnapshotter
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *blockingRevertSnapshotter) Revert(ctx context.Context, remote, dir, treeHash string) (string, error) {
	s.once.Do(func() {
		close(s.started)
		<-s.release
	})
	return s.fakeSnapshotter.Revert(ctx, remote, dir, treeHash)
}

func TestRestoreInProgressRejectsNewSharedWrite(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	c = workerChannel(t, h, c)
	ctx := context.Background()
	a.WorkDir = t.TempDir()
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	c.IsolationMode = IsolationShared
	if _, err := h.store.UpdateChannel(c); err != nil {
		t.Fatal(err)
	}
	snap := &blockingRevertSnapshotter{started: make(chan struct{}), release: make(chan struct{})}
	h.SetSnapshotter(snap)
	msg, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, "original", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); !ok {
		t.Fatal("original turn not dispatched")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	other, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "other"})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := h.EditAndRerun(ctx, EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "@" + a.Handle + " retry", RevertWorkspace: true})
		done <- err
	}()
	select {
	case <-snap.started:
	case <-time.After(5 * time.Second):
		t.Fatal("restore did not start")
	}

	if _, err := h.SendUserMessageWithMentions(ctx, c.ID, other.ID, "during rollback", []string{a.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("write dispatched while workspace was restoring")
	}
	if rt := h.MemberStatus(c.ID, other.ID, a.ID); rt.State != MemberError || !strings.Contains(rt.LastError, "正在回滚") {
		t.Fatalf("runtime during rollback = %+v, want rollback rejection", rt)
	}
	close(snap.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("restore after releasing snapshot: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("restore did not finish")
	}
	if r, ok := d.pop(); !ok || r.Member.ID != a.ID {
		t.Fatalf("rerun after restore = %+v (ok=%v)", r, ok)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	if len(h.activeDirs) != 0 {
		t.Fatalf("active directories not released: %+v", h.activeDirs)
	}
}

func TestStaleWorkspaceOwnerDoesNotClearNewClaim(t *testing.T) {
	h, _, ch, top, a, _ := team(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	a.WorkDir = t.TempDir()
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	ch.IsolationMode = IsolationShared
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	key := SessionKey(ch.ID, top.ID, a.ID)
	oldClaim := h.acquireWorkspace(ctx, ch, top, a, key, false)
	newClaim := h.acquireWorkspace(ctx, ch, top, a, key, false)
	if oldClaim.err != nil || newClaim.err != nil || oldClaim.owner == "" || newClaim.owner == "" || oldClaim.owner == newClaim.owner {
		t.Fatalf("claims = %+v / %+v, want distinct owners", oldClaim, newClaim)
	}
	h.mu.Lock()
	h.releaseWorkspaceOwnerLocked(oldClaim.owner)
	h.mu.Unlock()
	dirKey := hostDirKey(a.Remote, a.WorkDir)
	h.mu.Lock()
	owners := h.activeDirs[dirKey].owners
	_, hasOld := owners[oldClaim.owner]
	_, hasNew := owners[newClaim.owner]
	h.mu.Unlock()
	if hasOld || !hasNew {
		t.Fatalf("owners after stale release = %+v, want only new claim", owners)
	}
	h.mu.Lock()
	h.releaseWorkspaceOwnerLocked(newClaim.owner)
	h.mu.Unlock()
	if len(h.activeDirs) != 0 {
		t.Fatalf("active directories not released: %+v", h.activeDirs)
	}
}
