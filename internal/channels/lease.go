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

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// WorkspaceIsolator provisions and removes isolated git worktrees on the local
// or remote host executing a member turn.
type WorkspaceIsolator interface {
	EnsureWorktree(ctx context.Context, remote, repoDir, topicID, memberHandle string) (repoRoot, worktreePath, branch string, err error)
	RemoveWorktree(ctx context.Context, remote, repoRoot, worktreePath string, force bool) error
}

// WorkspaceProbe checks the execution host before resolving a workspace.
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

// dirActivity tracks which writable turns currently target a directory so auto
// mode can detect conflicts and rollback can guard in-flight restores. It never
// queues or blocks concurrent writers.
type dirActivity struct {
	restoring bool
	owners    map[string]string // attempt token -> session key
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
	err    error
	dir    string
	branch string
	owner  string // unique attempt token registered in activeDirs
}

func (h *Hub) workspaceRestoring(remote, dir string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeDirs[hostDirKey(remote, dir)].restoring
}

// claimWorkspaceDirLocked checks rollback state and registers one unique
// attempt token against the actual directory. With conflict set, it declines
// without registering when another session already writes to the directory.
func (h *Hub) claimWorkspaceDirLocked(remote, dir, sessionKey, token string, conflict bool) (string, bool, error) {
	key := hostDirKey(remote, dir)
	if h.activeDirs == nil {
		h.activeDirs = map[string]dirActivity{}
	}
	act := h.activeDirs[key]
	if act.restoring {
		return "", false, fmt.Errorf("工作区 %s 正在回滚，请稍后重试", dir)
	}
	if conflict {
		for _, ownerSession := range act.owners {
			if ownerSession != sessionKey {
				return "", true, nil
			}
		}
	}
	if act.owners == nil {
		act.owners = map[string]string{}
	}
	act.owners[token] = sessionKey
	h.activeDirs[key] = act
	return token, false, nil
}

// claimWorkspaceDir registers one attempt token on an actual execution
// directory under h.mu and atomically rejects writes during rollback. With
// conflict set it reports another session instead of registering.
func (h *Hub) claimWorkspaceDir(remote, dir, sessionKey string, conflict bool) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	token := newID("ws")
	claimed, otherBusy, err := h.claimWorkspaceDirLocked(remote, dir, sessionKey, token, conflict)
	return claimed, otherBusy, err
}

func (h *Hub) acquireWorkspace(ctx context.Context, ch Channel, topic Topic, member Member, sessionKey string, readOnly bool) workspaceClaim {
	baseDir := topic.EffectiveWorkDir(member)
	mode := effectiveIsolationMode(ch, topic)
	if baseDir == "" {
		return workspaceClaim{dir: baseDir}
	}
	if h.workspaceRestoring(member.Remote, baseDir) {
		return workspaceClaim{err: fmt.Errorf("工作区 %s 正在回滚，请稍后重试", baseDir)}
	}
	// Read-only turns and non-executing members never write the workspace.
	if !member.Executes() || readOnly || ch.IsCoordinator(member) {
		return workspaceClaim{dir: baseDir}
	}
	// A paired device without git:write must not create isolated worktrees
	// indirectly through chat turns.
	caller := callerFromContext(ctx)
	worktreeAllowed := caller == nil || caller.HasScope(protocol.ScopeGitWrite)
	denyWorktree := func(action string) error {
		if caller != nil {
			h.recordAuthzDenial(AuthzAuditEvent{
				Kind:         "worktree_forbidden_scope",
				Tool:         "worktree",
				DeviceID:     caller.DeviceID,
				ScopeRev:     caller.ScopeRev,
				Action:       action,
				MissingScope: protocol.ScopeGitWrite,
				TopicID:      topic.ID,
			})
		}
		return protocol.Errorf(protocol.CodeForbiddenScope, "missing scope %s for worktree isolation", protocol.ScopeGitWrite)
	}
	// Explicitly shared channels (and legacy lease settings normalized to
	// shared) still register the writer so rollback refuses to overwrite it.
	if mode == IsolationShared {
		owner, _, err := h.claimWorkspaceDir(member.Remote, baseDir, sessionKey, false)
		if err != nil {
			return workspaceClaim{err: err}
		}
		return workspaceClaim{dir: baseDir, owner: owner}
	}

	// A member may move to another host or checkout while retaining its ID.
	// Preserve old files; only reuse an assignment for the same endpoint.
	var existingWorktree *TopicWorktree
	if wt, ok, err := h.store.GetTopicWorktree(topic.ID, member.ID); err == nil && ok && wt.WorktreePath != "" {
		original := wt.BaseDir
		if original == "" {
			original = wt.RepoRoot // Legacy assignments did not record subdirectories.
		}
		if wt.Remote == member.Remote && sameDir(original, baseDir) {
			existingWorktree = &wt
		} else if err := h.store.DeleteTopicWorktree(topic.ID, member.ID); err != nil {
			return workspaceClaim{err: err}
		}
	} else if err != nil {
		return workspaceClaim{err: err}
	}
	if existingWorktree != nil {
		owner, _, err := h.claimWorkspaceDir(member.Remote, existingWorktree.WorktreePath, sessionKey, false)
		if err != nil {
			return workspaceClaim{err: err}
		}
		return workspaceClaim{dir: existingWorktree.WorktreePath, branch: existingWorktree.Branch, owner: owner}
	}

	h.mu.Lock()
	iso := h.isolator
	h.mu.Unlock()
	if probe, ok := iso.(WorkspaceProbe); ok && mode != IsolationWorktree && probe.NonGitDirectory(ctx, member.Remote, baseDir) {
		owner, _, err := h.claimWorkspaceDir(member.Remote, baseDir, sessionKey, false)
		if err != nil {
			return workspaceClaim{err: err}
		}
		return workspaceClaim{dir: baseDir, owner: owner}
	}
	if mode != IsolationWorktree {
		owner, otherBusy, err := h.claimWorkspaceDir(member.Remote, baseDir, sessionKey, true)
		if err != nil {
			return workspaceClaim{err: err}
		}
		if !otherBusy {
			return workspaceClaim{dir: baseDir, owner: owner}
		}
	}

	// Try git worktree isolation when conflict occurs or IsolationWorktree is forced.
	if mode == IsolationWorktree {
		if !worktreeAllowed {
			return workspaceClaim{err: denyWorktree("worktree.isolate")}
		}
		if iso == nil {
			return workspaceClaim{err: fmt.Errorf("%w: no worktree isolator configured", ErrWorktreeIsolationUnavailable)}
		}
		repoRoot, wtPath, branch, err := iso.EnsureWorktree(ctx, member.Remote, baseDir, topic.ID, member.Handle)
		if errors.Is(err, ErrNotGitRepo) {
			owner, _, claimErr := h.claimWorkspaceDir(member.Remote, baseDir, sessionKey, false)
			if claimErr != nil {
				return workspaceClaim{err: claimErr}
			}
			return workspaceClaim{dir: baseDir, owner: owner}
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
		owner, _, claimErr := h.claimWorkspaceDir(member.Remote, wtPath, sessionKey, false)
		if claimErr != nil {
			return workspaceClaim{err: claimErr}
		}
		return workspaceClaim{dir: wtPath, branch: branch, owner: owner}
	}
	if iso != nil {
		if !worktreeAllowed {
			// Auto isolation falls back to the shared checkout when the caller
			// is not allowed to create a worktree.
			_ = denyWorktree("worktree.auto")
		} else {
			repoRoot, wtPath, branch, err := iso.EnsureWorktree(ctx, member.Remote, baseDir, topic.ID, member.Handle)
			if errors.Is(err, ErrNotGitRepo) {
				owner, _, claimErr := h.claimWorkspaceDir(member.Remote, baseDir, sessionKey, false)
				if claimErr != nil {
					return workspaceClaim{err: claimErr}
				}
				return workspaceClaim{dir: baseDir, owner: owner}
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
				owner, _, claimErr := h.claimWorkspaceDir(member.Remote, wtPath, sessionKey, false)
				if claimErr != nil {
					return workspaceClaim{err: claimErr}
				}
				return workspaceClaim{dir: wtPath, branch: branch, owner: owner}
			}
		}
	}
	// Auto mode falls back to the shared checkout when worktree provisioning
	// fails; turns run concurrently without queueing behind a directory lock.
	owner, _, err := h.claimWorkspaceDir(member.Remote, baseDir, sessionKey, false)
	if err != nil {
		return workspaceClaim{err: err}
	}
	return workspaceClaim{dir: baseDir, owner: owner}
}

// releaseWorkspaceOwnerLocked removes only this attempt token so a stale or
// cancelled turn cannot clear occupancy registered by a newer attempt.
func (h *Hub) releaseWorkspaceOwnerLocked(token string) {
	if token == "" || len(h.activeDirs) == 0 {
		return
	}
	for key, act := range h.activeDirs {
		if _, ok := act.owners[token]; !ok {
			continue
		}
		delete(act.owners, token)
		if len(act.owners) == 0 {
			delete(h.activeDirs, key)
		} else {
			h.activeDirs[key] = act
		}
	}
}

// releaseMemberWorkspaceLocked is called with h.mu held.
func (h *Hub) releaseMemberWorkspaceLocked(m *memberLive) {
	if m == nil || m.workspaceOwner == "" {
		return
	}
	h.releaseWorkspaceOwnerLocked(m.workspaceOwner)
	m.workspaceOwner = ""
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
