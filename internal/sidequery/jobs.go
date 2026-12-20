package sidequery

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Jobs keeps long model requests off the serialized desktop RPC connection.
type Jobs struct {
	mu     sync.Mutex
	wg     sync.WaitGroup
	closed bool
	engine *Engine
	jobs   map[string]*job
}
type job struct {
	cancel context.CancelFunc
	until  time.Time
	status JobStatus
}
type JobStatus struct {
	Done   bool
	Result Result
	Error  string
}

func NewJobs(e *Engine) *Jobs { return &Jobs{engine: e, jobs: map[string]*job{}} }
func (j *Jobs) Start(p Principal, r Request) error {
	if r.RequestID == "" || len(r.RequestID) > 128 || !auth(p) {
		return errors.New("invalid_args")
	}
	key := p.Key + "\x00" + r.RequestID
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return errors.New("closed")
	}
	now := time.Now()
	count := 0
	for k, v := range j.jobs {
		if now.After(v.until) {
			v.cancel()
			delete(j.jobs, k)
		} else if !v.status.Done {
			count++
		}
	}
	if _, ok := j.jobs[key]; ok {
		return nil
	}
	if count >= 16 || len(j.jobs) >= 512 {
		return errors.New("busy")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	v := &job{cancel: cancel, until: now.Add(10 * time.Minute)}
	j.jobs[key] = v
	j.wg.Add(1)
	go func() {
		defer j.wg.Done()
		res, err := j.engine.Query(ctx, p, r)
		cancel()
		status := JobStatus{Done: true, Result: res}
		if err != nil {
			status.Error = err.Error()
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.jobs[key] == v && !v.status.Done {
			v.status = status
		}
	}()
	return nil
}
func (j *Jobs) Poll(p Principal, id string) (JobStatus, error) {
	if !auth(p) {
		return JobStatus{}, errors.New("denied")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	v := j.jobs[p.Key+"\x00"+id]
	if v == nil || time.Now().After(v.until) {
		return JobStatus{}, errors.New("expired")
	}
	out := v.status
	// Keep only a short-lived deduplication marker after delivery.
	if out.Done && out.Error == "" {
		v.status.Result = Result{}
		v.status.Error = "expired"
	}
	return out, nil
}
func (j *Jobs) Cancel(p Principal, id string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if v := j.jobs[p.Key+"\x00"+id]; v != nil {
		v.cancel()
		v.status = JobStatus{Done: true, Error: "cancelled"}
	}
}
func (j *Jobs) Close() {
	j.mu.Lock()
	j.closed = true
	for _, v := range j.jobs {
		v.cancel()
	}
	clear(j.jobs)
	j.mu.Unlock()
	j.wg.Wait()
}
