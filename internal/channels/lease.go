package channels

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// WorkspaceIsolator provisions and removes isolated git worktrees on the local
// or remote host executing a member turn.
type WorkspaceIsolator interface {
	EnsureWorktree(ctx context.Context, remote, repoDir, topicID, memberHandle string) (repoRoot, worktreePath, branch string, err error)
	RemoveWorktree(ctx context.Context, remote, repoRoot, worktreePath string, force bool) error
}

// WorkspaceProbe checks the execution host before reserving a write lease.
type WorkspaceProbe interface {
	NonGitDirectory(ctx context.Context, remote, dir string) bool
}

// WorktreeListError distinguishes a non-repository from transport or Git failures.
func WorktreeListError(err error) error {
	if err != nil {
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not a git repository") || strings.Contains(msg, "不是一个 git 仓库") || strings.Contains(msg, "不是 git 仓库") {
			return ErrNotGitRepo
		}
	}
	return err
}

// ErrNotGitRepo permits concurrent writes directly in the base directory.
var ErrNotGitRepo = errors.New("channels: directory is not a git repository")

// ErrWorktreeIsolationUnavailable reports that forced worktree isolation could
// not provide a worktree. Forced mode returns provisioning errors instead of
// silently falling back to the shared base directory; ErrNotGitRepo keeps the
// existing non-Git shared behavior.
var ErrWorktreeIsolationUnavailable = errors.New("channels: worktree isolation required but unavailable")

func encodeWorkDirOverrides(overrides map[string]string) string {
	if len(overrides) == 0 {
		return "{}"
	}
	clean := make(map[string]string, len(overrides))
	for k, v := range overrides {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			clean[k] = v
		}
	}
	if len(clean) == 0 {
		return "{}"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func decodeWorkDirOverrides(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" {
		return nil
	}
	var out map[string]string
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

// GetTopicWorktree loads the persisted worktree assignment for (topicID, memberID).
func (s *Store) GetTopicWorktree(topicID, memberID string) (TopicWorktree, bool, error) {
	var wt TopicWorktree
	var created int64
	err := s.db.QueryRow(
		`SELECT topic_id, member_id, remote, base_dir, repo_root, worktree_path, branch, status, created_at
		 FROM channel_topic_worktrees WHERE topic_id=? AND member_id=?`,
		topicID, memberID,
	).Scan(&wt.TopicID, &wt.MemberID, &wt.Remote, &wt.BaseDir, &wt.RepoRoot, &wt.WorktreePath, &wt.Branch, &wt.Status, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return TopicWorktree{}, false, nil
	}
	if err != nil {
		return TopicWorktree{}, false, err
	}
	wt.CreatedAt = time.UnixMilli(created)
	return wt, true, nil
}

// UpsertTopicWorktree records an active isolated worktree for (topic, member).
func (s *Store) UpsertTopicWorktree(wt TopicWorktree) error {
	if wt.TopicID == "" || wt.MemberID == "" || wt.WorktreePath == "" {
		return errors.New("channels: topic_id, member_id and worktree_path are required")
	}
	if wt.Status == "" {
		wt.Status = "active"
	}
	now := time.Now().UnixMilli()
	if !wt.CreatedAt.IsZero() {
		now = wt.CreatedAt.UnixMilli()
	}
	_, err := s.db.Exec(
		`INSERT INTO channel_topic_worktrees(topic_id, member_id, remote, base_dir, repo_root, worktree_path, branch, status, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(topic_id, member_id) DO UPDATE SET
		   remote=excluded.remote, base_dir=excluded.base_dir, repo_root=excluded.repo_root,
		   worktree_path=excluded.worktree_path, branch=excluded.branch, status=excluded.status`,
		wt.TopicID, wt.MemberID, strings.TrimSpace(wt.Remote), wt.BaseDir, wt.RepoRoot, wt.WorktreePath, wt.Branch, wt.Status, now,
	)
	return err
}

// ListTopicWorktrees returns all tracked worktrees for topicID.
func (s *Store) ListTopicWorktrees(topicID string) ([]TopicWorktree, error) {
	rows, err := s.db.Query(
		`SELECT topic_id, member_id, remote, base_dir, repo_root, worktree_path, branch, status, created_at
		 FROM channel_topic_worktrees WHERE topic_id=? ORDER BY created_at ASC`,
		topicID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TopicWorktree
	for rows.Next() {
		var wt TopicWorktree
		var created int64
		if err := rows.Scan(&wt.TopicID, &wt.MemberID, &wt.Remote, &wt.BaseDir, &wt.RepoRoot, &wt.WorktreePath, &wt.Branch, &wt.Status, &created); err != nil {
			return nil, err
		}
		wt.CreatedAt = time.UnixMilli(created)
		out = append(out, wt)
	}
	return out, rows.Err()
}

// DeleteTopicWorktree removes the tracked worktree record for (topicID, memberID).
func (s *Store) DeleteTopicWorktree(topicID, memberID string) error {
	_, err := s.db.Exec(`DELETE FROM channel_topic_worktrees WHERE topic_id=? AND member_id=?`, topicID, memberID)
	return err
}

type dirLease struct {
	restoring  bool
	sessionKey string
	holder     string
}

type dirWaiter struct {
	channelID string
	topicID   string
	memberID  string
	leaseKey  string
	item      *queuedTrigger
}

func hostDirKey(remote, dir string) string {
	host := strings.ToLower(strings.TrimSpace(remote))
	clean := filepath.Clean(strings.TrimSpace(dir))
	return host + "\x00" + clean
}

func effectiveIsolationMode(ch Channel, topic Topic) IsolationMode {
	if topic.IsolationMode != "" {
		return NormalizeIsolationMode(topic.IsolationMode)
	}
	return NormalizeIsolationMode(ch.IsolationMode)
}

// SetWorkspaceIsolator registers the local/remote git worktree provisioner.
func (h *Hub) SetWorkspaceIsolator(iso WorkspaceIsolator) {
	h.mu.Lock()
	h.isolator = iso
	h.mu.Unlock()
}

// RemoveTopicWorktree deletes a provisioned worktree via the isolator and clears
// its DB tracking row.
func (h *Hub) RemoveTopicWorktree(ctx context.Context, topicID, memberID string, force bool) error {
	wt, ok, err := h.store.GetTopicWorktree(topicID, memberID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	h.mu.Lock()
	iso := h.isolator
	h.mu.Unlock()
	if iso != nil {
		if err := iso.RemoveWorktree(ctx, wt.Remote, wt.RepoRoot, wt.WorktreePath, force); err != nil {
			return err
		}
	}
	if err := h.store.DeleteTopicWorktree(topicID, memberID); err != nil {
		return err
	}
	top, err := h.store.GetTopic(topicID)
	if err == nil {
		h.emitEvent(ChangeEvent{Kind: ChangeWorkspace, ChannelID: top.ChannelID, TopicID: topicID})
	}
	return nil
}

// workspaceClaim describes the directory resolved for a single turn.
type workspaceClaim struct {
	err      error
	dir      string
	branch   string
	leaseKey string
	waiting  bool
}

func (h *Hub) restoreWait(remote, dir string) (workspaceClaim, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := hostDirKey(remote, dir)
	return workspaceClaim{dir: dir, leaseKey: key, waiting: true}, h.dirOwners[key].restoring
}

func (h *Hub) acquireWorkspace(ctx context.Context, ch Channel, topic Topic, member Member, sessionKey string, readOnly bool) workspaceClaim {
	baseDir := topic.EffectiveWorkDir(member)
	mode := effectiveIsolationMode(ch, topic)
	if claim, ok := h.restoreWait(member.Remote, baseDir); ok {
		return claim
	}
	// Read-only turns, judge/design members, or explicitly shared channels never
	// take write locks or provision worktrees.
	if !member.Executes() || readOnly || mode == IsolationShared || baseDir == "" {
		return workspaceClaim{dir: baseDir}
	}

	// A member may move to another host or checkout while retaining its ID.
	// Preserve old files; only reuse an assignment for the same endpoint.
	if wt, ok, err := h.store.GetTopicWorktree(topic.ID, member.ID); err == nil && ok && wt.WorktreePath != "" {
		original := wt.BaseDir
		if original == "" {
			original = wt.RepoRoot // Legacy assignments did not record subdirectories.
		}
		if wt.Remote == member.Remote && sameDir(original, baseDir) {
			if claim, ok := h.restoreWait(member.Remote, wt.WorktreePath); ok {
				return claim
			}
			return workspaceClaim{dir: wt.WorktreePath, branch: wt.Branch}
		}
		if err := h.store.DeleteTopicWorktree(topic.ID, member.ID); err != nil {
			return workspaceClaim{err: err}
		}
	} else if err != nil {
		return workspaceClaim{err: err}
	}

	key := hostDirKey(member.Remote, baseDir)
	h.mu.Lock()
	iso := h.isolator
	h.mu.Unlock()
	if probe, ok := iso.(WorkspaceProbe); ok && mode != IsolationWorktree && probe.NonGitDirectory(ctx, member.Remote, baseDir) {
		return workspaceClaim{dir: baseDir}
	}
	h.mu.Lock()
	if h.dirOwners == nil {
		h.dirOwners = map[string]dirLease{}
	}
	owner, occupied := h.dirOwners[key]
	otherBusy := occupied && owner.sessionKey != sessionKey
	if !otherBusy && mode != IsolationWorktree {
		h.dirOwners[key] = dirLease{sessionKey: sessionKey, holder: member.Label()}
		h.mu.Unlock()
		return workspaceClaim{dir: baseDir, leaseKey: key}
	}
	h.mu.Unlock()

	// Try git worktree isolation when conflict occurs or IsolationWorktree is forced.
	if mode == IsolationWorktree {
		if iso == nil {
			return workspaceClaim{err: fmt.Errorf("%w: no worktree isolator configured", ErrWorktreeIsolationUnavailable)}
		}
		repoRoot, wtPath, branch, err := iso.EnsureWorktree(ctx, member.Remote, baseDir, topic.ID, member.Handle)
		if errors.Is(err, ErrNotGitRepo) {
			return workspaceClaim{dir: baseDir}
		}
		if err != nil {
			return workspaceClaim{err: err}
		}
		if wtPath == "" {
			return workspaceClaim{err: fmt.Errorf("%w: isolator returned no worktree", ErrWorktreeIsolationUnavailable)}
		}
		if err := h.store.UpsertTopicWorktree(TopicWorktree{
			TopicID:      topic.ID,
			MemberID:     member.ID,
			Remote:       member.Remote,
			BaseDir:      baseDir,
			RepoRoot:     repoRoot,
			WorktreePath: wtPath,
			Branch:       branch,
			Status:       "active",
		}); err != nil {
			return workspaceClaim{err: err}
		}
		return workspaceClaim{dir: wtPath, branch: branch}
	}
	if iso != nil && mode != IsolationLease {
		repoRoot, wtPath, branch, err := iso.EnsureWorktree(ctx, member.Remote, baseDir, topic.ID, member.Handle)
		if errors.Is(err, ErrNotGitRepo) {
			return workspaceClaim{dir: baseDir}
		}
		if err == nil && wtPath != "" {
			if err := h.store.UpsertTopicWorktree(TopicWorktree{
				TopicID:      topic.ID,
				MemberID:     member.ID,
				Remote:       member.Remote,
				BaseDir:      baseDir,
				RepoRoot:     repoRoot,
				WorktreePath: wtPath,
				Branch:       branch,
				Status:       "active",
			}); err != nil {
				return workspaceClaim{err: err}
			}
			return workspaceClaim{dir: wtPath, branch: branch}
		}
		// Auto mode keeps isolation safe by falling back to the fair directory
		// write lease below instead of writing the main checkout concurrently.
	}

	// Fair directory write lease fallback.
	h.mu.Lock()
	if h.dirOwners == nil {
		h.dirOwners = map[string]dirLease{}
	}
	owner, occupied = h.dirOwners[key]
	if !occupied || owner.sessionKey == sessionKey {
		h.dirOwners[key] = dirLease{sessionKey: sessionKey, holder: member.Label()}
		h.mu.Unlock()
		return workspaceClaim{dir: baseDir, leaseKey: key}
	}
	h.mu.Unlock()
	return workspaceClaim{dir: baseDir, leaseKey: key, waiting: true}
}

func (h *Hub) releaseWorkspaceLocked(sessionKey string) []dirWaiter {
	if len(h.dirOwners) == 0 {
		return nil
	}
	var wake []dirWaiter
	for key, owner := range h.dirOwners {
		if owner.sessionKey != sessionKey {
			continue
		}
		delete(h.dirOwners, key)
		wake = append(wake, h.popWaiterLocked(key)...)
	}
	return wake
}

func (h *Hub) popWaiterLocked(key string) []dirWaiter {
	q := h.dirWaiters[key]
	if len(q) == 0 {
		return nil
	}
	if len(q) == 1 {
		delete(h.dirWaiters, key)
	} else {
		h.dirWaiters[key] = q[1:]
	}
	return q[:1:1]
}

func (h *Hub) removeWaitersLocked(match func(dirWaiter) bool) {
	for key, q := range h.dirWaiters {
		kept := q[:0]
		for _, w := range q {
			if !match(w) {
				kept = append(kept, w)
			}
		}
		if len(kept) == 0 {
			delete(h.dirWaiters, key)
		} else {
			h.dirWaiters[key] = kept
		}
	}
}

func (h *Hub) enqueueDirWaiterLocked(leaseKey string, w dirWaiter) {
	if h.dirWaiters == nil {
		h.dirWaiters = map[string][]dirWaiter{}
	}
	h.dirWaiters[leaseKey] = append(h.dirWaiters[leaseKey], w)
}

func (h *Hub) wakeDirWaiters(waiters []dirWaiter) {
	for len(waiters) > 0 {
		w := waiters[0]
		waiters = waiters[1:]
		key := SessionKey(w.channelID, w.topicID, w.memberID)
		ch, chErr := h.store.GetChannel(w.channelID)
		workspace, workErr := h.store.Workspace(w.topicID)
		var next *queuedTrigger
		h.mu.Lock()
		if live := h.live[key]; live != nil && live.state == MemberWaitingLock && live.waiting == w.item {
			live.state = MemberIdle
			live.lockHolder = ""
			live.waiting = nil
			live.queue = append([]queuedTrigger{*w.item}, live.queue...)
			if chErr == nil && workErr == nil {
				next = live.nextQueued(ch, w.topicID, w.memberID, workspace, h.paused[w.topicID], WorkTurn{})
				if next != nil {
					defer h.holdRunLocked(next.msg.scheduledRun())()
				}
			} else {
				live.state = MemberError
				live.lastError = "无法读取话题，队列未发送"
			}
		}
		h.mu.Unlock()
		if next != nil {
			h.runQueued(context.Background(), w.channelID, w.topicID, w.memberID, *next)
		} else {
			h.notify(w.channelID, w.topicID)
		}
		// A cancelled or suppressed waiter never acquires the lease. Pass
		// the wakeup on, including when the member moved to another checkout.
		h.mu.Lock()
		if _, busy := h.dirOwners[w.leaseKey]; !busy {
			waiters = append(waiters, h.popWaiterLocked(w.leaseKey)...)
		}
		h.mu.Unlock()
	}
}

// SanitizeWorktreeToken keeps generated worktree paths and branch names safe.
func SanitizeWorktreeToken(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return "member"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r > 127:
			// Preserve compact hex hash? Better use safe ASCII for git branches/paths.
			fmt.Fprintf(&b, "u%x", r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "member"
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}
