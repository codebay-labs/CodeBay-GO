package cron

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Execution mode for a scheduled job.
const (
	ModeMain     = "main"     // Reuse TopicID (or the channel's default topic).
	ModeIsolated = "isolated" // Create a fresh topic on each run.
)

// Overlap policy when a job fires while a previous run is still active.
const (
	OverlapSkip  = "skip"
	OverlapAllow = "allow"
)

// Job defines one persistent scheduled task.
type Job struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Enabled       bool      `json:"enabled"`
	Schedule      string    `json:"schedule"`                 // 5-field cron or @hourly/@daily/@weekly/@every
	Timezone      string    `json:"timezone,omitempty"`       // IANA timezone; empty = Local
	ChannelID     string    `json:"channel_id"`               // Target channel
	TopicID       string    `json:"topic_id,omitempty"`       // Target topic for ModeMain; empty = default topic
	Mode          string    `json:"mode,omitempty"`           // "main" (default) or "isolated"
	Prompt        string    `json:"prompt"`                   // Message text delivered to the channel
	Members       []string  `json:"members,omitempty"`        // Optional explicit member IDs to @mention
	OverlapPolicy string    `json:"overlap_policy,omitempty"` // "skip" (default) or "allow"
	LastRunAt     time.Time `json:"last_run_at,omitempty"`
	NextRunAt     time.Time `json:"next_run_at,omitempty"`
	LastStatus    string    `json:"last_status,omitempty"` // "ok" | "error" | "skipped"
	LastError     string    `json:"last_error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// RunRecord captures one execution attempt of a scheduled job.
type RunRecord struct {
	ID         string    `json:"id"`
	JobID      string    `json:"job_id"`
	JobName    string    `json:"job_name"`
	Trigger    string    `json:"trigger"` // "schedule" | "manual"
	ChannelID  string    `json:"channel_id"`
	TopicID    string    `json:"topic_id,omitempty"`
	MessageID  int64     `json:"message_id,omitempty"`
	Status     string    `json:"status"` // "running" | "ok" | "error" | "skipped"
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

const maxRunHistory = 200

// Store persists cron jobs and bounded run history in JSON files under dir.
type Store struct {
	dir      string
	jobsPath string
	runsPath string

	mu   sync.Mutex
	jobs map[string]Job
	runs []RunRecord
}

// OpenStore loads existing jobs and run history from dir (creating dir if needed).
func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		dir:      dir,
		jobsPath: filepath.Join(dir, "cron-jobs.json"),
		runsPath: filepath.Join(dir, "cron-runs.json"),
		jobs:     map[string]Job{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	if data, err := os.ReadFile(s.jobsPath); err == nil && len(data) > 0 {
		var list []Job
		if err := json.Unmarshal(data, &list); err != nil {
			return fmt.Errorf("cron: decode jobs: %w", err)
		}
		for _, j := range list {
			if j.ID != "" {
				s.jobs[j.ID] = j
			}
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if data, err := os.ReadFile(s.runsPath); err == nil && len(data) > 0 {
		if err := json.Unmarshal(data, &s.runs); err != nil {
			return fmt.Errorf("cron: decode runs: %w", err)
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Store) saveJobsLocked() error {
	list := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		list = append(list, j)
	}
	sort.Slice(list, func(i, k int) bool {
		if list[i].CreatedAt.Equal(list[k].CreatedAt) {
			return list[i].ID < list[k].ID
		}
		return list[i].CreatedAt.Before(list[k].CreatedAt)
	})
	return writeJSONAtomic(s.jobsPath, list)
}

func (s *Store) saveRunsLocked() error {
	if len(s.runs) > maxRunHistory {
		s.runs = append([]RunRecord(nil), s.runs[len(s.runs)-maxRunHistory:]...)
	}
	return writeJSONAtomic(s.runsPath, s.runs)
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".cron-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Store) ListJobs() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		out = append(out, j)
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].CreatedAt.Equal(out[k].CreatedAt) {
			return out[i].ID < out[k].ID
		}
		return out[i].CreatedAt.Before(out[k].CreatedAt)
	})
	return out
}

func (s *Store) GetJob(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	return j, ok
}

func (s *Store) SaveJob(j Job) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if j.ID == "" {
		j.ID = newCronID("cron")
		j.CreatedAt = now
	} else if prev, ok := s.jobs[j.ID]; ok {
		j.CreatedAt = prev.CreatedAt
		if j.LastRunAt.IsZero() {
			j.LastRunAt = prev.LastRunAt
		}
		if j.LastStatus == "" {
			j.LastStatus = prev.LastStatus
			j.LastError = prev.LastError
		}
	} else if j.CreatedAt.IsZero() {
		j.CreatedAt = now
	}
	j.UpdatedAt = now
	s.jobs[j.ID] = j
	if err := s.saveJobsLocked(); err != nil {
		return Job{}, err
	}
	return j, nil
}

func (s *Store) DeleteJob(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jobs[id]; !ok {
		return os.ErrNotExist
	}
	delete(s.jobs, id)
	return s.saveJobsLocked()
}

// AdvanceNextRun atomically updates NextRunAt only when the job still exists
// and remains enabled, preventing background ticks from overwriting user edits
// or resurrecting deleted jobs.
func (s *Store) AdvanceNextRun(id string, nextRun time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok || !j.Enabled {
		return false
	}
	j.NextRunAt = nextRun
	s.jobs[id] = j
	_ = s.saveJobsLocked()
	return true
}

// UpdateRunStatus atomically records the latest run outcome without touching
// user-editable configuration fields or resurrecting deleted jobs.
func (s *Store) UpdateRunStatus(id string, ranAt time.Time, status, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return
	}
	j.LastRunAt = ranAt
	j.LastStatus = status
	j.LastError = errMsg
	j.UpdatedAt = time.Now()
	s.jobs[id] = j
	_ = s.saveJobsLocked()
}

func (s *Store) AppendRun(rec RunRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = append(s.runs, rec)
	return s.saveRunsLocked()
}

func (s *Store) ListRuns(jobID string, limit int) []RunRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 50
	}
	var out []RunRecord
	for i := len(s.runs) - 1; i >= 0 && len(out) < limit; i-- {
		if jobID != "" && s.runs[i].JobID != jobID {
			continue
		}
		out = append(out, s.runs[i])
	}
	return out
}

func newCronID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}
