package channels

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TopicArchive stores a read-only snapshot of a topic's messages captured
// atomically right before clearing the topic.
type TopicArchive struct {
	ID           string    `json:"id"`
	ChannelID    string    `json:"channel_id"`
	TopicID      string    `json:"topic_id"`
	TopicTitle   string    `json:"topic_title"`
	Title        string    `json:"title"`
	MessageCount int       `json:"message_count"`
	FirstAt      time.Time `json:"first_at"`
	LastAt       time.Time `json:"last_at"`
	Preview      string    `json:"preview"`
	Messages     []Message `json:"messages,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

func initArchivesSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS channel_topic_archives (
			id TEXT PRIMARY KEY,
			channel_id TEXT NOT NULL,
			topic_id TEXT NOT NULL,
			topic_title TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL,
			message_count INTEGER NOT NULL DEFAULT 0,
			first_at INTEGER NOT NULL DEFAULT 0,
			last_at INTEGER NOT NULL DEFAULT 0,
			preview TEXT NOT NULL DEFAULT '',
			messages_json TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_channel_topic_archives_channel ON channel_topic_archives(channel_id, created_at DESC)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("channels: init channel_topic_archives: %w", err)
		}
	}
	return nil
}

// ArchiveAndClearTopic snapshots all active messages of topicID into a
// read-only archive and clears the topic atomically.
func (s *Store) ArchiveAndClearTopic(channelID, topicID, title string) (TopicArchive, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return TopicArchive{}, fmt.Errorf("channels: begin archive clear: %w", err)
	}
	defer tx.Rollback()

	var topicTitle string
	if err := tx.QueryRow(`SELECT title FROM channel_topics WHERE id=? AND channel_id=?`, topicID, channelID).Scan(&topicTitle); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TopicArchive{}, ErrNotFound
		}
		return TopicArchive{}, fmt.Errorf("channels: lookup topic for archive: %w", err)
	}

	rows, err := tx.Query(
		`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
		        sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
		        status, error, hop, created_at, trigger_id, work_json
		 FROM channel_messages WHERE status!='archived' AND topic_id=? ORDER BY id ASC`, topicID,
	)
	if err != nil {
		return TopicArchive{}, fmt.Errorf("channels: list messages for archive: %w", err)
	}
	msgs, err := scanMessages(rows)
	rows.Close()
	if err != nil {
		return TopicArchive{}, err
	}

	var arc TopicArchive
	if len(msgs) > 0 {
		now := time.Now()
		arc = TopicArchive{
			ID:           newID("arc"),
			ChannelID:    channelID,
			TopicID:      topicID,
			TopicTitle:   topicTitle,
			Title:        strings.TrimSpace(title),
			MessageCount: len(msgs),
			FirstAt:      msgs[0].CreatedAt,
			LastAt:       msgs[len(msgs)-1].CreatedAt,
			Preview:      archivePreview(msgs),
			Messages:     msgs,
			CreatedAt:    now,
		}
		if arc.Title == "" {
			arc.Title = fmt.Sprintf("%s 归档（%d 条）", now.Format("2006-01-02 15:04"), len(msgs))
		}
		raw, err := json.Marshal(arc.Messages)
		if err != nil {
			return TopicArchive{}, fmt.Errorf("channels: marshal archive messages: %w", err)
		}
		if len(raw) > 4<<20 {
			for i := range arc.Messages {
				for j := range arc.Messages[i].Images {
					arc.Messages[i].Images[j].Data = ""
				}
			}
			raw, err = json.Marshal(arc.Messages)
			if err != nil {
				return TopicArchive{}, fmt.Errorf("channels: marshal trimmed archive messages: %w", err)
			}
		}
		if _, err := tx.Exec(
			`INSERT INTO channel_topic_archives(
				id, channel_id, topic_id, topic_title, title, message_count, first_at, last_at, preview, messages_json, created_at
			) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			arc.ID, arc.ChannelID, arc.TopicID, arc.TopicTitle, arc.Title, arc.MessageCount,
			arc.FirstAt.UnixMilli(), arc.LastAt.UnixMilli(), arc.Preview, string(raw), arc.CreatedAt.UnixMilli(),
		); err != nil {
			return TopicArchive{}, fmt.Errorf("channels: insert topic archive: %w", err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM channel_messages WHERE topic_id=?`, topicID); err != nil {
		return TopicArchive{}, fmt.Errorf("channels: clear topic messages: %w", err)
	}
	if _, err := tx.Exec(`UPDATE channel_topics SET next_hint='' WHERE id=?`, topicID); err != nil {
		return TopicArchive{}, fmt.Errorf("channels: clear topic hint: %w", err)
	}
	if _, err := tx.Exec("DELETE FROM channel_topic_auto_title WHERE topic_id=? AND generation<>''", topicID); err != nil {
		return TopicArchive{}, err
	}
	if _, err := tx.Exec(`DELETE FROM channel_topic_member_state WHERE topic_id=?`, topicID); err != nil {
		return TopicArchive{}, fmt.Errorf("channels: clear topic member state: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return TopicArchive{}, fmt.Errorf("channels: commit archive clear: %w", err)
	}
	return arc, nil
}

func archivePreview(msgs []Message) string {
	pick := func(requireParticipant bool) string {
		for _, msg := range msgs {
			if requireParticipant && msg.SenderType != SenderUser && msg.SenderType != SenderMember {
				continue
			}
			if text := strings.TrimSpace(msg.Text); text != "" {
				return strings.Join(strings.Fields(text), " ")
			}
		}
		return ""
	}
	preview := pick(true)
	if preview == "" {
		preview = pick(false)
	}
	if runes := []rune(preview); len(runes) > 120 {
		preview = string(runes[:120])
	}
	return preview
}

// ListTopicArchives lists archive metadata for channelID newest first without
// loading the full message snapshots.
func (s *Store) ListTopicArchives(channelID string) ([]TopicArchive, error) {
	rows, err := s.db.Query(
		`SELECT id, channel_id, topic_id, topic_title, title, message_count, first_at, last_at, preview, created_at
		 FROM channel_topic_archives WHERE channel_id=? ORDER BY created_at DESC, rowid DESC`, channelID,
	)
	if err != nil {
		return nil, fmt.Errorf("channels: list topic archives: %w", err)
	}
	defer rows.Close()
	var out []TopicArchive
	for rows.Next() {
		var arc TopicArchive
		var firstAt, lastAt, createdAt int64
		if err := rows.Scan(
			&arc.ID, &arc.ChannelID, &arc.TopicID, &arc.TopicTitle, &arc.Title,
			&arc.MessageCount, &firstAt, &lastAt, &arc.Preview, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("channels: scan topic archive: %w", err)
		}
		arc.FirstAt = time.UnixMilli(firstAt)
		arc.LastAt = time.UnixMilli(lastAt)
		arc.CreatedAt = time.UnixMilli(createdAt)
		out = append(out, arc)
	}
	return out, rows.Err()
}

// GetTopicArchive returns one archive with its decoded message snapshot.
func (s *Store) GetTopicArchive(archiveID string) (TopicArchive, error) {
	var arc TopicArchive
	var firstAt, lastAt, createdAt int64
	var messagesJSON string
	err := s.db.QueryRow(
		`SELECT id, channel_id, topic_id, topic_title, title, message_count, first_at, last_at, preview, messages_json, created_at
		 FROM channel_topic_archives WHERE id=?`, archiveID,
	).Scan(
		&arc.ID, &arc.ChannelID, &arc.TopicID, &arc.TopicTitle, &arc.Title,
		&arc.MessageCount, &firstAt, &lastAt, &arc.Preview, &messagesJSON, &createdAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TopicArchive{}, ErrNotFound
	}
	if err != nil {
		return TopicArchive{}, fmt.Errorf("channels: get topic archive: %w", err)
	}
	arc.FirstAt = time.UnixMilli(firstAt)
	arc.LastAt = time.UnixMilli(lastAt)
	arc.CreatedAt = time.UnixMilli(createdAt)
	if messagesJSON != "" {
		if err := json.Unmarshal([]byte(messagesJSON), &arc.Messages); err != nil {
			return TopicArchive{}, fmt.Errorf("channels: decode topic archive messages: %w", err)
		}
	}
	return arc, nil
}

// DeleteTopicArchive removes one archive and returns the channel ID it belonged to.
func (s *Store) DeleteTopicArchive(archiveID string) (string, error) {
	var channelID string
	err := s.db.QueryRow(`SELECT channel_id FROM channel_topic_archives WHERE id=?`, archiveID).Scan(&channelID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("channels: lookup topic archive: %w", err)
	}
	res, err := s.db.Exec(`DELETE FROM channel_topic_archives WHERE id=?`, archiveID)
	if err != nil {
		return "", fmt.Errorf("channels: delete topic archive: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrNotFound
	}
	return channelID, nil
}

// CountTopicArchives returns how many archived backups exist for channelID.
func (s *Store) CountTopicArchives(channelID string) int {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM channel_topic_archives WHERE channel_id=?`, channelID).Scan(&n); err != nil {
		return 0
	}
	return n
}
