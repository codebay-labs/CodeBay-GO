package channels

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// KnowledgeKind categorizes durable channel-scoped knowledge entries.
type KnowledgeKind string

const (
	KnowledgeDecision     KnowledgeKind = "decision"
	KnowledgeArchitecture KnowledgeKind = "architecture"
	KnowledgeFact         KnowledgeKind = "fact"
	KnowledgeConvention   KnowledgeKind = "convention"
)

// NormalizeKnowledgeKind coerces unknown values to KnowledgeFact.
func NormalizeKnowledgeKind(k KnowledgeKind) KnowledgeKind {
	switch k {
	case KnowledgeDecision, KnowledgeArchitecture, KnowledgeFact, KnowledgeConvention:
		return k
	default:
		return KnowledgeFact
	}
}

// Label returns the human-facing name for a knowledge kind.
func (k KnowledgeKind) Label() string {
	switch NormalizeKnowledgeKind(k) {
	case KnowledgeDecision:
		return "决策"
	case KnowledgeArchitecture:
		return "架构"
	case KnowledgeConvention:
		return "约定"
	default:
		return "事实"
	}
}

// KnowledgeStatus indicates whether an item is current or replaced.
type KnowledgeStatus string

const (
	KnowledgeActive     KnowledgeStatus = "active"
	KnowledgeSuperseded KnowledgeStatus = "superseded"
)

// KnowledgeItem is one durable note shared across every topic in a channel.
type KnowledgeItem struct {
	ID           string          `json:"id"`
	ChannelID    string          `json:"channel_id"`
	TopicID      string          `json:"topic_id,omitempty"`
	SourceMsgID  int64           `json:"source_msg_id,omitempty"`
	Kind         KnowledgeKind   `json:"kind"`
	Title        string          `json:"title"`
	Content      string          `json:"content"`
	Status       KnowledgeStatus `json:"status"`
	Pinned       bool            `json:"pinned,omitempty"`
	CreatedBy    string          `json:"created_by,omitempty"`
	SupersededBy string          `json:"superseded_by,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

func initKnowledgeSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS channel_knowledge (
			id TEXT PRIMARY KEY,
			channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
			topic_id TEXT NOT NULL DEFAULT '',
			source_msg_id INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL DEFAULT 'fact',
			title TEXT NOT NULL,
			content TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			pinned INTEGER NOT NULL DEFAULT 0,
			created_by TEXT NOT NULL DEFAULT '',
			superseded_by TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_channel_knowledge_channel ON channel_knowledge(channel_id, status, pinned, updated_at);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("channels: init channel_knowledge: %w", err)
		}
	}
	return nil
}

// AddKnowledge persists a new channel-scoped knowledge entry.
func (s *Store) AddKnowledge(item KnowledgeItem) (KnowledgeItem, error) {
	return s.insertKnowledge(item, false)
}

func (s *Store) insertKnowledge(item KnowledgeItem, promote bool) (KnowledgeItem, error) {
	item.ChannelID = strings.TrimSpace(item.ChannelID)
	item.Title = strings.TrimSpace(item.Title)
	item.Content = strings.TrimSpace(item.Content)
	if item.ChannelID == "" {
		return KnowledgeItem{}, errors.New("channels: knowledge channel_id is required")
	}
	if item.Content == "" {
		return KnowledgeItem{}, errors.New("channels: knowledge content is required")
	}
	if item.Title == "" {
		item.Title = brief(item.Content, 36)
	}
	if item.ID == "" {
		item.ID = newID("kn")
	}
	item.Kind = NormalizeKnowledgeKind(item.Kind)
	if item.Status != KnowledgeSuperseded {
		item.Status = KnowledgeActive
	}
	now := time.Now().UnixMilli()
	item.CreatedAt = time.UnixMilli(now)
	item.UpdatedAt = item.CreatedAt

	item.TopicID = strings.TrimSpace(item.TopicID)
	query := `INSERT INTO channel_knowledge(
            id, channel_id, topic_id, source_msg_id, kind, title, content, status, pinned, created_by, superseded_by, created_at, updated_at
        ) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?`
	args := []any{item.ID, item.ChannelID, item.TopicID, item.SourceMsgID,
		string(item.Kind), item.Title, item.Content, string(item.Status), boolInt(item.Pinned),
		strings.TrimSpace(item.CreatedBy), strings.TrimSpace(item.SupersededBy), now, now}
	// The workspace and message popover can promote the same note. Check and
	// insert in a single statement, including when two windows race.
	const existing = `SELECT id FROM channel_knowledge WHERE channel_id=? AND topic_id=? AND source_msg_id=? AND kind=? AND content=?`
	if promote {
		query += " WHERE NOT EXISTS (" + existing + ")"
		args = append(args, item.ChannelID, item.TopicID, item.SourceMsgID, string(item.Kind), item.Content)
	}
	result, err := s.db.Exec(query, args...)
	if err != nil {
		return KnowledgeItem{}, fmt.Errorf("channels: insert knowledge: %w", err)
	}
	if promote {
		n, err := result.RowsAffected()
		if err != nil {
			return KnowledgeItem{}, err
		}
		if n == 0 {
			var id string
			if err := s.db.QueryRow(existing, item.ChannelID, item.TopicID, item.SourceMsgID, string(item.Kind), item.Content).Scan(&id); err != nil {
				return KnowledgeItem{}, err
			}
			return s.GetKnowledge(id)
		}
	}
	return item, nil
}

// UpdateKnowledge updates an existing channel knowledge item.
func (s *Store) UpdateKnowledge(item KnowledgeItem) (KnowledgeItem, error) {
	item.ID = strings.TrimSpace(item.ID)
	item.Content = strings.TrimSpace(item.Content)
	item.Title = strings.TrimSpace(item.Title)
	if item.ID == "" || item.Content == "" {
		return KnowledgeItem{}, errors.New("channels: knowledge id and content are required")
	}
	if item.Title == "" {
		item.Title = brief(item.Content, 36)
	}
	item.Kind = NormalizeKnowledgeKind(item.Kind)
	if item.Status != KnowledgeSuperseded {
		item.Status = KnowledgeActive
	}
	now := time.Now().UnixMilli()
	res, err := s.db.Exec(
		`UPDATE channel_knowledge
		 SET kind=?, title=?, content=?, status=?, pinned=?, superseded_by=?, updated_at=?
		 WHERE id=?`,
		string(item.Kind), item.Title, item.Content, string(item.Status), boolInt(item.Pinned),
		strings.TrimSpace(item.SupersededBy), now, item.ID,
	)
	if err != nil {
		return KnowledgeItem{}, fmt.Errorf("channels: update knowledge: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return KnowledgeItem{}, ErrNotFound
	}
	return s.GetKnowledge(item.ID)
}

// GetKnowledge loads a single knowledge entry by ID.
func (s *Store) GetKnowledge(id string) (KnowledgeItem, error) {
	var item KnowledgeItem
	var kind, status string
	var pinned int
	var created, updated int64
	err := s.db.QueryRow(
		`SELECT id, channel_id, topic_id, source_msg_id, kind, title, content, status, pinned, created_by, superseded_by, created_at, updated_at
		 FROM channel_knowledge WHERE id=?`, id,
	).Scan(&item.ID, &item.ChannelID, &item.TopicID, &item.SourceMsgID, &kind, &item.Title, &item.Content,
		&status, &pinned, &item.CreatedBy, &item.SupersededBy, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return KnowledgeItem{}, ErrNotFound
	}
	if err != nil {
		return KnowledgeItem{}, fmt.Errorf("channels: get knowledge: %w", err)
	}
	item.Kind = NormalizeKnowledgeKind(KnowledgeKind(kind))
	item.Status = KnowledgeStatus(status)
	item.Pinned = pinned != 0
	item.CreatedAt = time.UnixMilli(created)
	item.UpdatedAt = time.UnixMilli(updated)
	return item, nil
}

// DeleteKnowledge deletes a channel knowledge entry by ID.
func (s *Store) DeleteKnowledge(id string) error {
	res, err := s.db.Exec(`DELETE FROM channel_knowledge WHERE id=?`, id)
	if err != nil {
		return fmt.Errorf("channels: delete knowledge: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListChannelKnowledge lists knowledge entries for channelID ordered with pinned
// items first, then most recently updated.
func (s *Store) ListChannelKnowledge(channelID string, activeOnly bool) ([]KnowledgeItem, error) {
	query := `SELECT id, channel_id, topic_id, source_msg_id, kind, title, content, status, pinned, created_by, superseded_by, created_at, updated_at
		FROM channel_knowledge WHERE channel_id=?`
	if activeOnly {
		query += ` AND status='active'`
	}
	query += ` ORDER BY CASE WHEN status='active' THEN 0 ELSE 1 END ASC, pinned DESC, updated_at DESC`
	rows, err := s.db.Query(query, channelID)
	if err != nil {
		return nil, fmt.Errorf("channels: list knowledge: %w", err)
	}
	defer rows.Close()
	var out []KnowledgeItem
	for rows.Next() {
		var item KnowledgeItem
		var kind, status string
		var pinned int
		var created, updated int64
		if err := rows.Scan(&item.ID, &item.ChannelID, &item.TopicID, &item.SourceMsgID, &kind, &item.Title, &item.Content,
			&status, &pinned, &item.CreatedBy, &item.SupersededBy, &created, &updated); err != nil {
			return nil, fmt.Errorf("channels: scan knowledge: %w", err)
		}
		item.Kind = NormalizeKnowledgeKind(KnowledgeKind(kind))
		item.Status = KnowledgeStatus(status)
		item.Pinned = pinned != 0
		item.CreatedAt = time.UnixMilli(created)
		item.UpdatedAt = time.UnixMilli(updated)
		out = append(out, item)
	}
	return out, rows.Err()
}

// SearchChannelKnowledge searches active knowledge entries in channelID matching query.
func (s *Store) SearchChannelKnowledge(channelID, query string, limit int) ([]KnowledgeItem, error) {
	if limit <= 0 {
		limit = 20
	}
	items, err := s.ListChannelKnowledge(channelID, true)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []KnowledgeItem
	for _, it := range items {
		if q == "" || strings.Contains(strings.ToLower(it.Title+" "+it.Content), q) {
			out = append(out, it)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// KnowledgeKind maps a shared note to its durable channel category.
func (note Note) KnowledgeKind() KnowledgeKind {
	switch note.Kind {
	case "结论":
		return KnowledgeDecision
	case "架构":
		return KnowledgeArchitecture
	case "约定":
		return KnowledgeConvention
	default:
		return KnowledgeFact
	}
}

type PromotedNote struct {
	Source int64
	Kind   KnowledgeKind
	Text   string
}

// PromotedNotes loads only the keys needed by the topic and message cards.
func (s *Store) PromotedNotes(channelID, topicID string) (map[PromotedNote]bool, error) {
	rows, err := s.db.Query(`SELECT source_msg_id,kind,content FROM channel_knowledge
 WHERE channel_id=? AND topic_id=? AND source_msg_id>0`, channelID, topicID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	saved := make(map[PromotedNote]bool)
	for rows.Next() {
		var n PromotedNote
		if err := rows.Scan(&n.Source, &n.Kind, &n.Text); err != nil {
			return nil, err
		}
		saved[n] = true
	}
	return saved, rows.Err()
}

// PromoteNoteToKnowledge promotes a topic workspace note into channel-wide
// durable knowledge so future topics inherit it automatically.
func (s *Store) PromoteNoteToKnowledge(channelID, topicID string, note Note, author string) (KnowledgeItem, error) {
	return s.insertKnowledge(KnowledgeItem{
		ChannelID:   channelID,
		TopicID:     topicID,
		SourceMsgID: note.Source,
		Kind:        note.KnowledgeKind(),
		Title:       brief(note.Text, 36),
		Content:     note.Text,
		Status:      KnowledgeActive,
		CreatedBy:   author,
	}, note.Source > 0)
}

// FormatKnowledgePrompt renders active knowledge entries into a bounded prompt
// block (at most maxItems entries and maxRunes characters of item content).
func FormatKnowledgePrompt(items []KnowledgeItem, maxItems, maxRunes int) string {
	if len(items) == 0 {
		return ""
	}
	if maxItems <= 0 {
		maxItems = 8
	}
	if maxRunes <= 0 {
		maxRunes = 1200
	}
	var lines []string
	used := 0
	for _, it := range items {
		if it.Status != KnowledgeActive {
			continue
		}
		if len(lines) >= maxItems {
			break
		}
		prefix := "- [" + it.Kind.Label() + "] "
		if it.Pinned {
			prefix = "- [置顶·" + it.Kind.Label() + "] "
		}
		line := prefix + strings.Join(strings.Fields(it.Content), " ")
		r := []rune(line)
		remaining := maxRunes - used
		if remaining <= 0 {
			break
		}
		if len(r) > remaining {
			if remaining <= 12 {
				break
			}
			line = string(r[:remaining-1]) + "…"
			r = []rune(line)
		}
		lines = append(lines, line)
		used += len(r)
	}
	if len(lines) == 0 {
		return ""
	}
	return "[频道沉淀知识 / Channel Knowledge]\n" + strings.Join(lines, "\n") + "\n"
}
