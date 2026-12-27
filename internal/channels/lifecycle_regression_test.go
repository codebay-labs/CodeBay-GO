package channels

import (
	"context"
	"errors"
	"strings"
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
	h.SetSnapshotter(&lifecycleSnapshotter{onCapture: func() { h.CancelMember(c.ID, top.ID, a.ID) }})
	if _, err := h.SendUserMessage(context.Background(), c.ID, top.ID, "start"); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("cancelled turn reached driver")
	}
	if snaps, err := h.ListTopicSnapshots(top.ID); err != nil || len(snaps) != 0 {
		t.Fatal("stale snapshot", snaps, err)
	}
}

func TestSnapshotCapturedBeforeLeaseRelease(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	b.WorkDir = a.WorkDir
	if _, _, err := h.store.UpdateMember(b); err != nil {
		t.Fatal(err)
	}
	snap := &lifecycleSnapshotter{}
	h.SetSnapshotter(snap)
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "start"); err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	snap.onCapture = func() {
		snap.onCapture = nil
		if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "@qa next"); err != nil {
			t.Fatal(err)
		}
		if rt := h.MemberStatus(c.ID, top.ID, b.ID); rt.State != MemberWaitingLock {
			t.Errorf("writer during capture: %v", rt.State)
		}
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	s, err := h.store.GetTurnSnapshot(first.MessageID)
	if err != nil || s.AfterTree != "tree-2" {
		t.Fatal(s, err)
	}
	if r, ok := d.pop(); !ok || r.Member.ID != b.ID {
		t.Fatal("waiting writer not woken")
	}
}

func TestSnapshotFailureAbortsEdit(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	h.SetSnapshotter(&lifecycleSnapshotter{})
	msg, err := h.SendUserMessage(ctx, c.ID, top.ID, "original")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	_, err = h.EditAndRerun(ctx, EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "new", ConfirmedThrough: first.MessageID, RevertWorkspace: true})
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
	_, err = h.EditAndRerun(ctx, EditRequest{ChannelID: c.ID, TopicID: top.ID, MessageID: msg.ID, Original: msg.Text, Text: "new", ConfirmedThrough: second.MessageID, RevertWorkspace: true})
	if err == nil || len(snap.calls) != 3 || snap.calls[2] != a.WorkDir+":undo-first" {
		t.Fatal(snap.calls, err)
	}
	if _, ok := d.pop(); ok {
		t.Fatal("partial restore triggered work")
	}
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "fresh"); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); !ok {
		t.Fatal("failed restore leaked lease")
	}
}
