package channels

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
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
