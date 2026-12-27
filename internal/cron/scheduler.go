package cron

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// maxCatchupLag skips overdue runs after long sleeps/downtime instead of
// firing a burst of stale jobs on the first tick after wake.
const maxCatchupLag = 5 * time.Minute

// DeliveryResult describes the message created when a cron job fires.
type DeliveryResult struct {
	TopicID   string
	MessageID int64
}

// Deliverer dispatches a fired cron job into a target channel (and Feishu via
// the channel hub's normal outbound sync).
type Deliverer interface {
	DeliverCronJob(ctx context.Context, job Job, now time.Time) (DeliveryResult, error)
}

// Scheduler evaluates enabled cron jobs on a background ticker and dispatches
// due runs through Deliverer.
type Scheduler struct {
	store     *Store
	deliverer Deliverer
	onRun     func(RunRecord)
	onChange  func()
	nowFn     func() time.Time

	mu      sync.Mutex
	running map[string]int // jobID -> active run count
	stopCh  chan struct{}
	stopped bool
	wg      sync.WaitGroup
}

// SetOnChange installs an optional callback invoked after jobs are created,
// updated, toggled, or deleted so UI clients stay synchronized.
func (s *Scheduler) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *Scheduler) notifyChange() {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// NewScheduler creates a scheduler backed by store and deliverer.
func NewScheduler(store *Store, deliverer Deliverer, onRun func(RunRecord)) *Scheduler {
	return &Scheduler{
		store:     store,
		deliverer: deliverer,
		onRun:     onRun,
		nowFn:     time.Now,
		running:   map[string]int{},
	}
}

// Start launches the background 15-second tick loop.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.stopCh != nil {
		s.mu.Unlock()
		return
	}
	s.stopCh = make(chan struct{})
	stopCh := s.stopCh
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-stopCh:
				return
			case <-t.C:
				s.Tick(ctx)
			}
		}
	}()
}

// Stop halts the background tick loop and waits for active dispatches to finish.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.stopped && s.stopCh != nil {
		s.stopped = true
		close(s.stopCh)
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// The channel hub outlives the synchronous delivery call.
func (s *Scheduler) activeRuns() map[string]int {
	if d, ok := s.deliverer.(interface{ ActiveCronRuns() map[string]int }); ok {
		return d.ActiveCronRuns()
	}
	return nil
}

// RunningCount includes deliveries that are queued or still executing.
func (s *Scheduler) RunningCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	active := s.activeRuns()
	for id, n := range s.running {
		total += max(n, active[id])
	}
	for id, n := range active {
		if s.running[id] == 0 {
			total += n
		}
	}
	return total
}

// ListJobs returns all configured jobs.
func (s *Scheduler) ListJobs() []Job { return s.store.ListJobs() }

// ListRuns returns recent run records, optionally filtered by jobID.
func (s *Scheduler) ListRuns(jobID string, limit int) []RunRecord {
	return s.store.ListRuns(jobID, limit)
}

// SaveJob validates and persists a job, recomputing NextRunAt.
func (s *Scheduler) SaveJob(j Job) (Job, error) {
	j.Name = strings.TrimSpace(j.Name)
	j.Schedule = strings.TrimSpace(j.Schedule)
	j.ChannelID = strings.TrimSpace(j.ChannelID)
	j.Prompt = strings.TrimSpace(j.Prompt)
	if j.Name == "" {
		return Job{}, errors.New("cron: job name is required")
	}
	if j.ChannelID == "" {
		return Job{}, errors.New("cron: channel_id is required")
	}
	if j.Prompt == "" {
		return Job{}, errors.New("cron: prompt is required")
	}
	if j.Mode == "" {
		j.Mode = ModeMain
	}
	if j.Mode != ModeMain && j.Mode != ModeIsolated {
		return Job{}, fmt.Errorf("cron: invalid mode %q", j.Mode)
	}
	if j.OverlapPolicy == "" {
		j.OverlapPolicy = OverlapSkip
	}
	if j.OverlapPolicy != OverlapSkip && j.OverlapPolicy != OverlapAllow {
		return Job{}, fmt.Errorf("cron: invalid overlap_policy %q", j.OverlapPolicy)
	}
	sched, err := Parse(j.Schedule)
	if err != nil {
		return Job{}, err
	}
	loc, err := loadLocation(j.Timezone)
	if err != nil {
		return Job{}, err
	}
	if j.Enabled {
		j.NextRunAt = sched.Next(s.nowFn().In(loc))
	} else {
		j.NextRunAt = time.Time{}
	}
	saved, err := s.store.SaveJob(j)
	if err == nil {
		s.notifyChange()
	}
	return saved, err
}

// DeleteJob removes a job by ID.
func (s *Scheduler) DeleteJob(id string) error {
	err := s.store.DeleteJob(id)
	if err == nil {
		s.notifyChange()
	}
	return err
}

// ToggleJob enables or disables a job and updates its NextRunAt.
func (s *Scheduler) ToggleJob(id string, enabled bool) (Job, error) {
	j, ok := s.store.GetJob(id)
	if !ok {
		return Job{}, fmt.Errorf("cron: job %q not found", id)
	}
	j.Enabled = enabled
	return s.SaveJob(j)
}

// RunNow triggers a job immediately regardless of schedule or enabled state.
func (s *Scheduler) RunNow(ctx context.Context, id string) (RunRecord, error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return RunRecord{}, errors.New("cron: scheduler stopped")
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	j, ok := s.store.GetJob(id)
	if !ok {
		return RunRecord{}, fmt.Errorf("cron: job %q not found", id)
	}
	return s.execute(ctx, j, "manual", s.nowFn()), nil
}

// Tick checks every enabled job and executes those whose NextRunAt <= now.
func (s *Scheduler) Tick(ctx context.Context) {
	now := s.nowFn()
	jobs := s.store.ListJobs()
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		sched, err := Parse(j.Schedule)
		if err != nil {
			continue
		}
		loc, err := loadLocation(j.Timezone)
		if err != nil {
			loc = time.Local
		}
		if j.NextRunAt.IsZero() {
			s.store.AdvanceNextRun(j.ID, sched.Next(now.In(loc)))
			continue
		}
		if now.Before(j.NextRunAt) {
			continue
		}
		nextRun := sched.Next(now.In(loc))
		if now.Sub(j.NextRunAt) > maxCatchupLag {
			// Skip missed runs after host sleep or daemon downtime.
			s.store.AdvanceNextRun(j.ID, nextRun)
			continue
		}
		// Advance NextRunAt atomically before launching so concurrent edits,
		// disables, or deletes are never overwritten by a slow tick.
		if !s.store.AdvanceNextRun(j.ID, nextRun) {
			continue
		}

		jobCopy := j
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return
		}
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer s.wg.Done()
			_ = s.execute(ctx, jobCopy, "schedule", now)
		}()
	}
}

func (s *Scheduler) execute(ctx context.Context, j Job, trigger string, now time.Time) RunRecord {
	rec := RunRecord{
		ID:        newCronID("run"),
		JobID:     j.ID,
		JobName:   j.Name,
		Trigger:   trigger,
		ChannelID: j.ChannelID,
		TopicID:   j.TopicID,
		Status:    "running",
		StartedAt: now,
	}

	s.mu.Lock()
	if j.OverlapPolicy != OverlapAllow && (s.running[j.ID] > 0 || s.activeRuns()[j.ID] > 0) {
		s.mu.Unlock()
		rec.Status = "skipped"
		rec.Error = "previous run is still active"
		rec.FinishedAt = s.nowFn()
		_ = s.store.AppendRun(rec)
		s.updateJobStatus(j.ID, now, rec.Status, rec.Error)
		if s.onRun != nil {
			s.onRun(rec)
		}
		return rec
	}
	s.running[j.ID]++
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.running[j.ID]--
		if s.running[j.ID] <= 0 {
			delete(s.running, j.ID)
		}
		s.mu.Unlock()
	}()

	if s.deliverer == nil {
		rec.Status = "error"
		rec.Error = "cron deliverer is unavailable"
	} else {
		res, err := s.deliverer.DeliverCronJob(ctx, j, now)
		if err != nil {
			rec.Status = "error"
			rec.Error = err.Error()
		} else {
			rec.Status = "ok"
			rec.TopicID = res.TopicID
			rec.MessageID = res.MessageID
		}
	}
	rec.FinishedAt = s.nowFn()
	_ = s.store.AppendRun(rec)
	s.updateJobStatus(j.ID, now, rec.Status, rec.Error)
	if s.onRun != nil {
		s.onRun(rec)
	}
	return rec
}

func (s *Scheduler) updateJobStatus(id string, ranAt time.Time, status, errMsg string) {
	s.store.UpdateRunStatus(id, ranAt, status, errMsg)
}

func loadLocation(tz string) (*time.Location, error) {
	tz = strings.TrimSpace(tz)
	if tz == "" || strings.EqualFold(tz, "local") {
		return time.Local, nil
	}
	return time.LoadLocation(tz)
}
