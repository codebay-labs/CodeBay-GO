package channels

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
	"strings"
	"sync"
	"time"
)

// TurnSnapshot records the git tree hash captured immediately before and after
// one channel member turn inside a topic.
type TurnSnapshot struct {
	MessageID  int64     `json:"message_id"`
	ChannelID  string    `json:"channel_id"`
	TopicID    string    `json:"topic_id"`
	MemberID   string    `json:"member_id"`
	Remote     string    `json:"remote,omitempty"`
	WorkDir    string    `json:"work_dir"`
	BeforeTree string    `json:"before_tree"`
	AfterTree  string    `json:"after_tree,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Snapshotter abstracts local and remote git-tree snapshot operations so
// internal/channels stays independent of transport details.
type Snapshotter interface {
	Capture(ctx context.Context, remote, dir string) string
	Revert(ctx context.Context, remote, dir, treeHash string) (undoTree string, err error)
	Diff(ctx context.Context, remote, dir, fromTree, toTree string) (string, error)
}

// SetSnapshotter installs the workspace snapshot backend for turn checkpoints.
func (h *Hub) SetSnapshotter(s Snapshotter) {
	h.mu.Lock()
	h.snapshotter = s
	h.mu.Unlock()
}

func (h *Hub) getSnapshotter() Snapshotter {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.snapshotter
}

// SaveTurnSnapshot records or replaces a turn's workspace snapshot row.
func (s *Store) SaveTurnSnapshot(snap TurnSnapshot) error {
	if s == nil || s.db == nil || snap.MessageID <= 0 || strings.TrimSpace(snap.BeforeTree) == "" {
		return nil
	}
	created := snap.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	_, err := s.db.Exec(`INSERT INTO channel_turn_snapshots(
		message_id, channel_id, topic_id, member_id, remote, work_dir, before_tree, after_tree, created_at
	) VALUES(?,?,?,?,?,?,?,?,?)
	ON CONFLICT(message_id) DO UPDATE SET
		before_tree=excluded.before_tree,
		after_tree=CASE WHEN excluded.after_tree!='' THEN excluded.after_tree ELSE channel_turn_snapshots.after_tree END,
		work_dir=excluded.work_dir,
		remote=excluded.remote`,
		snap.MessageID, snap.ChannelID, snap.TopicID, snap.MemberID, snap.Remote,
		snap.WorkDir, snap.BeforeTree, snap.AfterTree, created.UnixMilli(),
	)
	return err
}

// UpdateTurnSnapshotAfter fills after_tree for an existing turn snapshot.
func (s *Store) UpdateTurnSnapshotAfter(messageID int64, afterTree string) error {
	if s == nil || s.db == nil || messageID <= 0 || strings.TrimSpace(afterTree) == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE channel_turn_snapshots SET after_tree=? WHERE message_id=?`, afterTree, messageID)
	return err
}

// GetTurnSnapshot loads one turn snapshot by message ID.
func (s *Store) GetTurnSnapshot(messageID int64) (TurnSnapshot, error) {
	var snap TurnSnapshot
	var createdMs int64
	err := s.db.QueryRow(`SELECT message_id,channel_id,topic_id,member_id,remote,work_dir,before_tree,after_tree,created_at
		FROM channel_turn_snapshots WHERE message_id=?`, messageID).Scan(
		&snap.MessageID, &snap.ChannelID, &snap.TopicID, &snap.MemberID,
		&snap.Remote, &snap.WorkDir, &snap.BeforeTree, &snap.AfterTree, &createdMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TurnSnapshot{}, ErrNotFound
	}
	if err != nil {
		return TurnSnapshot{}, err
	}
	snap.CreatedAt = time.UnixMilli(createdMs)
	return snap, nil
}

// ListTopicSnapshots returns all turn snapshots recorded for topicID ordered by message_id ASC.
func (s *Store) ListTopicSnapshots(topicID string) ([]TurnSnapshot, error) {
	rows, err := s.db.Query(`SELECT message_id,channel_id,topic_id,member_id,remote,work_dir,before_tree,after_tree,created_at
		FROM channel_turn_snapshots WHERE topic_id=? ORDER BY message_id ASC`, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TurnSnapshot
	for rows.Next() {
		var snap TurnSnapshot
		var createdMs int64
		if err := rows.Scan(
			&snap.MessageID, &snap.ChannelID, &snap.TopicID, &snap.MemberID,
			&snap.Remote, &snap.WorkDir, &snap.BeforeTree, &snap.AfterTree, &createdMs,
		); err != nil {
			return nil, err
		}
		snap.CreatedAt = time.UnixMilli(createdMs)
		out = append(out, snap)
	}
	return out, rows.Err()
}

// earliestSnapshotsAfter returns the earliest TurnSnapshot (with non-empty
// BeforeTree) per (remote, work_dir) for messages with id > pivotMsgID.
func (s *Store) earliestSnapshotsAfter(topicID string, pivotMsgID int64) ([]TurnSnapshot, error) {
	rows, err := s.db.Query(`SELECT message_id,channel_id,topic_id,member_id,remote,work_dir,before_tree,after_tree,created_at
		FROM channel_turn_snapshots
		WHERE topic_id=? AND message_id>? AND before_tree!=''
		ORDER BY message_id ASC`, topicID, pivotMsgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var out []TurnSnapshot
	for rows.Next() {
		var snap TurnSnapshot
		var createdMs int64
		if err := rows.Scan(
			&snap.MessageID, &snap.ChannelID, &snap.TopicID, &snap.MemberID,
			&snap.Remote, &snap.WorkDir, &snap.BeforeTree, &snap.AfterTree, &createdMs,
		); err != nil {
			return nil, err
		}
		key := hostDirKey(snap.Remote, snap.WorkDir)
		if seen[key] {
			continue
		}
		seen[key] = true
		snap.CreatedAt = time.UnixMilli(createdMs)
		out = append(out, snap)
	}
	return out, rows.Err()
}

// ListTopicSnapshots returns recorded turn snapshots for topicID.
func (h *Hub) ListTopicSnapshots(topicID string) ([]TurnSnapshot, error) {
	return h.store.ListTopicSnapshots(topicID)
}

// SnapshotDiff computes the unified diff for a turn snapshot. When toCurrent is
// true (or AfterTree is empty), it diffs BeforeTree against the current worktree.
func (h *Hub) SnapshotDiff(ctx context.Context, messageID int64, toCurrent bool) (string, error) {
	snapper := h.getSnapshotter()
	if snapper == nil {
		return "", errors.New("workspace snapshotter is unavailable")
	}
	snap, err := h.store.GetTurnSnapshot(messageID)
	if err != nil {
		return "", err
	}
	toTree := snap.AfterTree
	if toCurrent {
		toTree = ""
	}
	return snapper.Diff(ctx, snap.Remote, snap.WorkDir, snap.BeforeTree, toTree)
}

// RevertSnapshot restores the workspace to a turn snapshot's BeforeTree (or
// AfterTree when toAfter is true), returning the pre-revert UndoTree hash.
func (h *Hub) RevertSnapshot(ctx context.Context, messageID int64, toAfter bool) (string, error) {
	snapper := h.getSnapshotter()
	if snapper == nil {
		return "", errors.New("workspace snapshotter is unavailable")
	}
	snap, err := h.store.GetTurnSnapshot(messageID)
	if err != nil {
		return "", err
	}
	if h.TopicRunningCount(snap.ChannelID, snap.TopicID) > 0 {
		return "", errors.New("请先停止该话题中正在执行的成员后再回滚工作区")
	}
	target := snap.BeforeTree
	if toAfter {
		target = snap.AfterTree
	}
	if strings.TrimSpace(target) == "" {
		return "", fmt.Errorf("snapshot for message %d has no target tree", messageID)
	}
	return snapper.Revert(ctx, snap.Remote, snap.WorkDir, target)
}

// WorkspaceAuditBackend adds scoped, immutable file evidence alongside legacy
// Git-only rewind snapshots. Baselines stay on the execution node.
type WorkspaceAuditBackend interface {
	BeginWorkspaceAudit(context.Context, string, string, string) (string, error)
	FinishWorkspaceAudit(context.Context, string, string, string) (snapshot.AuditResult, error)
	DiscardWorkspaceAudit(context.Context, string, string)
}
type turnAudit struct {
	backend                WorkspaceAuditBackend
	token, attempt, remote string
	deliverable            Deliverable
	once, saveOnce         sync.Once
	result                 snapshot.AuditResult
}

func (h *Hub) beginTurnAudit(ctx context.Context, key, attempt string, msgID int64, channelID, topicID string, member Member, dir, tree string, stage stageRef) {
	backend, ok := h.getSnapshotter().(WorkspaceAuditBackend)
	if !ok {
		backend = nil
	}
	t := &turnAudit{backend: backend, attempt: attempt, remote: member.Remote, deliverable: Deliverable{ID: deliverableDigest([]byte(fmt.Sprintf("%s\x00%s\x00%d\x00%s", channelID, topicID, msgID, attempt))), Kind: "turn", ChannelID: channelID, TopicID: topicID, MessageID: msgID, MemberID: member.ID, Author: member.Label(), Node: fmt.Sprint(h.store.meshNode.Load()), Host: member.Remote, AgentKind: member.AgentKind, Workdir: dir, CreatedAt: time.Now().UnixMilli(), Title: "Workspace changes", Status: "streaming", Coverage: "baseline_pending", Version: 1}}
	if stage.request > 0 {
		t.deliverable.RequestMessageID = stage.request
		t.deliverable.StageID = stage.id()
		t.deliverable.RequestCreatedAt = stage.created
		t.deliverable.RequestTitle = stage.title
	}
	if dir != "" && backend != nil {
		captureCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		t.token, _ = backend.BeginWorkspaceAudit(captureCtx, member.Remote, dir, tree)
		cancel()
	}
	h.mu.Lock()
	live := h.live[key]
	if live == nil || live.attempt != attempt || live.activeMsgID != msgID {
		h.mu.Unlock()
		t.discard()
		return
	}
	h.turnAuditMu.Lock()
	if h.turnAudits == nil {
		h.turnAudits = map[int64]*turnAudit{}
	}
	old := h.turnAudits[msgID]
	h.turnAudits[msgID] = t
	h.turnAuditMu.Unlock()
	// Persist pending metadata before dispatch so crash recovery never fabricates a historical patch.
	if err := h.store.PutDeliverable(t.deliverable, nil); err != nil {
		t.deliverable.Version = 0
	}
	h.mu.Unlock()
	if old != nil {
		old.discard()
	}
}
func (t *turnAudit) discard() {
	if t.token != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		t.backend.DiscardWorkspaceAudit(ctx, t.remote, t.token)
	}
}
func (h *Hub) captureTurnAudit(msgID int64, tree string) *turnAudit {
	h.turnAuditMu.Lock()
	t := h.turnAudits[msgID]
	h.turnAuditMu.Unlock()
	if t == nil {
		return nil
	}
	t.capture(tree)
	return t
}
func (t *turnAudit) capture(tree string) {
	t.once.Do(func() {
		t.result = snapshot.AuditResult{Coverage: "baseline_unavailable", Ambiguous: true}
		if t.token == "" {
			if t.deliverable.Workdir == "" {
				t.result.Coverage = "not_applicable"
			}
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		res, err := t.backend.FinishWorkspaceAudit(ctx, t.remote, t.token, tree)
		if err == nil {
			t.result = res
		}
	})
}
func (h *Hub) takeTurnAudit(msgID int64) *turnAudit {
	h.turnAuditMu.Lock()
	defer h.turnAuditMu.Unlock()
	t := h.turnAudits[msgID]
	delete(h.turnAudits, msgID)
	return t
}
func (h *Hub) persistTurnAudit(msgID int64, t *turnAudit, status MessageStatus, tools []ToolSummary, partial bool, summary, group string) {
	if t == nil {
		return
	}
	h.turnAuditMu.Lock()
	if h.turnAudits[msgID] == t {
		delete(h.turnAudits, msgID)
	}
	h.turnAuditMu.Unlock()
	t.saveOnce.Do(func() {
		d := t.deliverable
		d.Status = string(status)
		d.Version++
		d.Coverage = t.result.Coverage
		if partial && strings.HasPrefix(d.Coverage, "complete") {
			d.Coverage = "partial"
		}
		d.Summary = fmt.Sprintf("%d changed files observed", len(t.result.Changes))
		if strings.TrimSpace(summary) != "" && snapshot.SafeAuditSummary(summary) {
			d.Summary = brief(summary, 500)
		}
		if t.result.NestedObserved > 0 || t.result.NestedOmitted > 0 {
			d.Summary += fmt.Sprintf(" · Nested repositories observed: %d; omitted: %d+", t.result.NestedObserved, t.result.NestedOmitted)
		}
		if group == "" {
			group = t.attempt
		}
		d.Artifacts = h.store.turnDeliverableArtifacts(d.TopicID, d.MemberID, group)
		attribution := "observed"
		if partial || t.result.Ambiguous {
			attribution = "unattributed"
		}
		for _, c := range t.result.Changes {
			d.Changes = append(d.Changes, DeliverableChange{Path: c.Path, Operation: c.Operation, BeforeBlob: c.BeforeBlob, AfterBlob: c.AfterBlob, PatchBlob: c.PatchBlob, Added: c.Added, Removed: c.Removed, Attribution: attribution, BeforeSize: int(c.BeforeSize), AfterSize: int(c.AfterSize), BeforeDigest: c.BeforeDigest, AfterDigest: c.AfterDigest, OmissionReason: c.OmissionReason})
		}
		for _, tool := range tools {
			if len(d.Tests) >= 16 {
				break
			}
			cmd := strings.TrimSpace(tool.Command)
			name := ""
			for _, prefix := range []string{"go test", "pytest", "npm test", "pnpm test", "yarn test", "cargo test", "gradle test", "./gradlew test", "mvn test", "make test"} {
				if cmd == prefix || strings.HasPrefix(cmd, prefix+" ") {
					name = prefix
					break
				}
			}
			if name != "" {
				status := "reported"
				switch tool.Status {
				case "completed", "failed", "cancelled", "running", "pending", "in_progress":
					status = tool.Status
				}
				d.Tests = append(d.Tests, DeliverableTest{Name: name, Status: status})
			}
		}
		if err := h.store.PutDeliverable(d, t.result.Blobs); err == nil {
			h.notify(d.ChannelID, d.TopicID)
		} else {
			// A rejected or oversized evidence bundle must not erase the turn outcome.
			d.Changes = nil
			d.Artifacts = nil
			d.Tests = nil
			d.Summary = "Workspace evidence could not be retained"
			d.Coverage = "partial_evidence_rejected"
			if err = h.store.PutDeliverable(d, nil); err == nil {
				h.notify(d.ChannelID, d.TopicID)
			}
		}
	})
}

// Link only explicitly published artifacts from the exact turn group, never
// another member's or previous turn's artifact that shares the topic.
func (s *Store) turnDeliverableArtifacts(topic, member, group string) []DeliverableArtifact {
	if group == "" {
		return nil
	}
	rows, err := s.db.Query(`SELECT a.message,a.artifact,a.version,a.name,a.mime,length(a.body),a.digest FROM channel_artifacts a JOIN channel_messages m ON m.id=a.message WHERE a.topic=? AND a.member=? AND json_valid(m.work_json) AND json_extract(m.work_json,'$.Group')=? ORDER BY a.message LIMIT 32`, topic, member, group)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []DeliverableArtifact
	for rows.Next() {
		var a DeliverableArtifact
		if rows.Scan(&a.MessageID, &a.ID, &a.Version, &a.Name, &a.Mime, &a.Size, &a.Digest) == nil {
			out = append(out, a)
		}
	}
	return out
}

// Explicitly discarded timelines revoke capture without holding the Hub lock
// over remote I/O. Their pending manifests are removed by store cleanup.
func (h *Hub) abandonTurnAuditLocked(live *memberLive) {
	if live == nil || live.activeMsgID == 0 {
		return
	}
	if t := h.takeTurnAudit(live.activeMsgID); t != nil {
		go t.discard()
	}
}
