package channels

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/policy"
)

// migrateColumns adds the columns a newer build needs, one at a time. Every
// addition carries a default so an existing row reads as the old behaviour.
func migrateColumns(db *sql.DB, table string, cols map[string]string) error {
	for name, decl := range cols {
		has, err := tableHasColumn(db, table, name)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + name + ` ` + decl); err != nil {
			return fmt.Errorf("channels: migrate add %s.%s: %w", table, name, err)
		}
	}
	return nil
}

// encodeVerify stores the last verdict as one JSON blob: it is a read-mostly
// snapshot, and a column per field would buy nothing.
func encodeVerify(v Verify) string {
	if v.State == VerifyNone {
		return ""
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

func decodeVerify(t *Topic, raw string) {
	if strings.TrimSpace(raw) == "" {
		return
	}
	_ = json.Unmarshal([]byte(raw), &t.Verify)
}

// ListPolicies returns a channel's prohibitions in the order they were written,
// which is the order Check reports them in.
func (s *Store) ListPolicies(channelID string) ([]policy.Rule, error) {
	rows, err := s.db.Query(
		`SELECT id, channel_id, remote, deny, match_text, why, reroute, created_at
		 FROM channel_policies WHERE channel_id=? ORDER BY created_at ASC, rowid ASC`, channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list policies: %w", err)
	}
	defer rows.Close()
	var out []policy.Rule
	for rows.Next() {
		var r policy.Rule
		var deny string
		var created int64
		if err := rows.Scan(&r.ID, &r.ChannelID, &r.Remote, &deny, &r.Match, &r.Why, &r.Reroute, &created); err != nil {
			return nil, err
		}
		r.Deny = policy.Capability(deny)
		r.CreatedAt = created
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddPolicy writes one prohibition. Why and Reroute are not optional in spirit:
// a denial with no reason and no destination is what makes an agent install its
// way around a ban, so an empty one is refused rather than stored.
func (s *Store) AddPolicy(r policy.Rule) (policy.Rule, error) {
	r.ChannelID = strings.TrimSpace(r.ChannelID)
	r.Remote = strings.TrimSpace(r.Remote)
	r.Match = strings.TrimSpace(r.Match)
	r.Why = strings.TrimSpace(r.Why)
	r.Reroute = strings.TrimPrefix(strings.TrimSpace(r.Reroute), "@")
	if r.ChannelID == "" {
		return policy.Rule{}, fmt.Errorf("channels: policy channel_id is required")
	}
	if !r.Deny.Valid() {
		return policy.Rule{}, fmt.Errorf("channels: unknown capability %q", r.Deny)
	}
	if r.Why == "" {
		return policy.Rule{}, fmt.Errorf("channels: a prohibition needs a reason")
	}
	if r.ID == "" {
		r.ID = newID("pol")
	}
	now := time.Now().UnixMilli()
	r.CreatedAt = now
	if _, err := s.db.Exec(
		`INSERT INTO channel_policies(id, channel_id, remote, deny, match_text, why, reroute, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.ChannelID, r.Remote, string(r.Deny), r.Match, r.Why, r.Reroute, now,
	); err != nil {
		return policy.Rule{}, fmt.Errorf("channels: insert policy: %w", err)
	}
	// A rule changes what every member may do, so their prompts must be rebuilt.
	_, _ = s.db.Exec(`UPDATE channels SET roster_version=roster_version+1, updated_at=? WHERE id=?`, now, r.ChannelID)
	return r, nil
}

// UpdatePolicy edits an existing prohibition in place and bumps roster_version.
func (s *Store) UpdatePolicy(r policy.Rule) (policy.Rule, error) {
	r.ID = strings.TrimSpace(r.ID)
	r.ChannelID = strings.TrimSpace(r.ChannelID)
	r.Remote = strings.TrimSpace(r.Remote)
	r.Match = strings.TrimSpace(r.Match)
	r.Why = strings.TrimSpace(r.Why)
	r.Reroute = strings.TrimPrefix(strings.TrimSpace(r.Reroute), "@")
	if r.ID == "" || r.ChannelID == "" {
		return policy.Rule{}, fmt.Errorf("channels: policy id and channel_id are required")
	}
	if !r.Deny.Valid() {
		return policy.Rule{}, fmt.Errorf("channels: unknown capability %q", r.Deny)
	}
	if r.Why == "" {
		return policy.Rule{}, fmt.Errorf("channels: a prohibition needs a reason")
	}
	res, err := s.db.Exec(
		`UPDATE channel_policies SET remote=?, deny=?, match_text=?, why=?, reroute=? WHERE id=? AND channel_id=?`,
		r.Remote, string(r.Deny), r.Match, r.Why, r.Reroute, r.ID, r.ChannelID,
	)
	if err != nil {
		return policy.Rule{}, fmt.Errorf("channels: update policy: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return policy.Rule{}, ErrNotFound
	}
	_, _ = s.db.Exec(`UPDATE channels SET roster_version=roster_version+1, updated_at=? WHERE id=?`,
		time.Now().UnixMilli(), r.ChannelID)
	return r, nil
}

// RemovePolicy drops one prohibition. Removing an id that is not there is a
// no-op, as elsewhere in this store.
func (s *Store) RemovePolicy(channelID, id string) error {
	if _, err := s.db.Exec(`DELETE FROM channel_policies WHERE id=? AND channel_id=?`, id, channelID); err != nil {
		return fmt.Errorf("channels: delete policy: %w", err)
	}
	_, _ = s.db.Exec(`UPDATE channels SET roster_version=roster_version+1, updated_at=? WHERE id=?`,
		time.Now().UnixMilli(), channelID)
	return nil
}

// SetTopicVerify records the machine's verdict on a topic. A passing check marks
// the topic resolved; a failing one keeps it open, because "done" is the check's
// decision rather than the member's claim.
func (s *Store) SetTopicVerify(topicID string, v Verify) (Topic, error) {
	v.State = normalizeVerifyState(v.State)
	if v.At.IsZero() {
		v.At = time.Now()
	}
	now := time.Now().UnixMilli()
	status := string(TopicOpen)
	if v.State == VerifyPass {
		status = string(TopicResolved)
	}
	res, err := s.db.Exec(
		`UPDATE channel_topics SET verify_json=?, status=?, updated_at=? WHERE id=?`,
		encodeVerify(v), status, now, topicID,
	)
	if err != nil {
		return Topic{}, fmt.Errorf("channels: set topic verify: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Topic{}, ErrNotFound
	}
	return s.GetTopic(topicID)
}

func normalizeVerifyState(v VerifyState) VerifyState {
	switch v {
	case VerifyRunning, VerifyPass, VerifyFail, VerifyError:
		return v
	}
	return VerifyNone
}
