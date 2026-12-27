package cron

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestParseAndNext(t *testing.T) {
	base := time.Date(2026, 12, 25, 8, 30, 0, 0, time.UTC)

	sched, err := Parse("0 9 * * 1-5")
	if err != nil {
		t.Fatalf("Parse weekday 9am: %v", err)
	}
	next := sched.Next(base)
	// 2026-12-25 is Friday.
	want := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("Next = %v, want %v", next, want)
	}

	// Next after Friday 09:00 should jump to Monday 2026-12-28 09:00.
	next2 := sched.Next(want)
	want2 := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	if !next2.Equal(want2) {
		t.Fatalf("Next2 = %v, want %v", next2, want2)
	}

	// Macros.
	for _, expr := range []string{"@hourly", "@daily", "@weekly", "@monthly", "@every 15m", "*/5 * * * *"} {
		s, err := Parse(expr)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", expr, err)
		}
		if got := s.Next(base); !got.After(base) {
			t.Fatalf("Next(%q) = %v not after %v", expr, got, base)
		}
	}

	// Invalid expressions.
	for _, bad := range []string{"", "* * *", "60 * * * *", "@unknown", "@every 5s"} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("expected error for invalid expr %q", bad)
		}
	}
}

type fakeDeliverer struct {
	mu      sync.Mutex
	calls   []Job
	blockCh chan struct{}
}

func (f *fakeDeliverer) DeliverCronJob(_ context.Context, job Job, _ time.Time) (DeliveryResult, error) {
	if f.blockCh != nil {
		<-f.blockCh
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, job)
	topicID := job.TopicID
	if job.Mode == ModeIsolated {
		topicID = "topic-isolated"
	}
	return DeliveryResult{TopicID: topicID, MessageID: int64(len(f.calls))}, nil
}

func TestSchedulerLifecycleAndOverlapSkip(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	deliv := &fakeDeliverer{}
	var runs []RunRecord
	var mu sync.Mutex
	sched := NewScheduler(store, deliv, func(rec RunRecord) {
		mu.Lock()
		runs = append(runs, rec)
		mu.Unlock()
	})
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	sched.nowFn = func() time.Time { return now }

	job, err := sched.SaveJob(Job{
		Name:      "晨报巡检",
		Enabled:   true,
		Schedule:  "0 9 * * *",
		Timezone:  "UTC",
		ChannelID: "ch1",
		TopicID:   "top1",
		Mode:      ModeMain,
		Prompt:    "总结昨日变更",
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.ID == "" || job.NextRunAt.IsZero() {
		t.Fatalf("unexpected saved job: %+v", job)
	}

	// Re-open store from disk to verify JSON persistence.
	store2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := store2.ListJobs(); len(got) != 1 || got[0].ID != job.ID {
		t.Fatalf("persistence mismatch: %+v", got)
	}

	// RunNow triggers immediately.
	rec, err := sched.RunNow(context.Background(), job.ID)
	if err != nil || rec.Status != "ok" || rec.MessageID != 1 {
		t.Fatalf("RunNow failed: %+v err=%v", rec, err)
	}

	// Toggle off clears NextRunAt.
	toggled, err := sched.ToggleJob(job.ID, false)
	if err != nil || toggled.Enabled || !toggled.NextRunAt.IsZero() {
		t.Fatalf("ToggleJob(false) unexpected: %+v err=%v", toggled, err)
	}

	// Overlap skip test.
	block := make(chan struct{})
	deliv.blockCh = block
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = sched.RunNow(context.Background(), job.ID)
	}()
	// Wait until RunningCount reflects active run.
	deadline := time.Now().Add(2 * time.Second)
	for sched.RunningCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if sched.RunningCount() != 1 {
		t.Fatalf("expected RunningCount=1, got %d", sched.RunningCount())
	}
	skipped, err := sched.RunNow(context.Background(), job.ID)
	if err != nil || skipped.Status != "skipped" {
		t.Fatalf("expected second concurrent run to be skipped, got %+v err=%v", skipped, err)
	}
	close(block)
	wg.Wait()
	if sched.RunningCount() != 0 {
		t.Fatalf("expected RunningCount=0 after completion, got %d", sched.RunningCount())
	}
}

func TestSchedulerNoLostUpdateOrResurrect(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	deliv := &fakeDeliverer{blockCh: block}
	sched := NewScheduler(store, deliv, nil)
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	sched.nowFn = func() time.Time { return now }

	// (a) Editing prompt and disabling during a run must not be overwritten.
	job, err := sched.SaveJob(Job{
		Name:      "Daily",
		Enabled:   true,
		Schedule:  "0 9 * * *",
		Timezone:  "UTC",
		ChannelID: "ch1",
		TopicID:   "top1",
		Mode:      ModeMain,
		Prompt:    "old prompt",
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = sched.RunNow(context.Background(), job.ID)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for sched.RunningCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	updated := job
	updated.Prompt = "new prompt"
	updated.Enabled = false
	if _, err := sched.SaveJob(updated); err != nil {
		t.Fatal(err)
	}
	close(block)
	<-done

	got, ok := store.GetJob(job.ID)
	if !ok {
		t.Fatal("job disappeared")
	}
	if got.Prompt != "new prompt" || got.Enabled {
		t.Fatalf("user edit overwritten: %+v", got)
	}
	if got.LastStatus != "ok" {
		t.Fatalf("expected LastStatus=ok, got %+v", got)
	}

	// (b) Deleting a job during execution must not resurrect it.
	block2 := make(chan struct{})
	deliv.blockCh = block2
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		_, _ = sched.RunNow(context.Background(), job.ID)
	}()
	deadline = time.Now().Add(2 * time.Second)
	for sched.RunningCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := sched.DeleteJob(job.ID); err != nil {
		t.Fatal(err)
	}
	close(block2)
	<-done2

	if _, ok := store.GetJob(job.ID); ok {
		t.Fatal("deleted job was resurrected by run status writeback")
	}
}

func TestSchedulerSkipsStaleCatchup(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deliv := &fakeDeliverer{}
	sched := NewScheduler(store, deliv, nil)
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	sched.nowFn = func() time.Time { return now }

	job, err := sched.SaveJob(Job{
		Name:      "Hourly",
		Enabled:   true,
		Schedule:  "@hourly",
		Timezone:  "UTC",
		ChannelID: "ch1",
		TopicID:   "top1",
		Mode:      ModeMain,
		Prompt:    "check",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate 2 hours of downtime -> skip stale catchup and advance forward.
	job.NextRunAt = now.Add(-2 * time.Hour)
	if _, err := store.SaveJob(job); err != nil {
		t.Fatal(err)
	}
	sched.Tick(context.Background())
	sched.Stop()

	deliv.mu.Lock()
	calls := len(deliv.calls)
	deliv.mu.Unlock()
	if calls != 0 {
		t.Fatalf("expected stale overdue run to be skipped, got %d calls", calls)
	}
	got, _ := store.GetJob(job.ID)
	if !got.NextRunAt.After(now) {
		t.Fatalf("expected NextRunAt advanced past %v, got %v", now, got.NextRunAt)
	}

	// Simulate a 1-minute overdue run (within maxCatchupLag) -> must fire.
	sched2 := NewScheduler(store, deliv, nil)
	sched2.nowFn = func() time.Time { return now }
	got.NextRunAt = now.Add(-time.Minute)
	if _, err := store.SaveJob(got); err != nil {
		t.Fatal(err)
	}
	sched2.Tick(context.Background())
	sched2.Stop()

	deliv.mu.Lock()
	calls = len(deliv.calls)
	deliv.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected recent overdue run to fire once, got %d calls", calls)
	}
}
