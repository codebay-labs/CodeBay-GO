package channels

import (
	"database/sql"
	"errors"
	"strings"
)

// Local execution bookkeeping, not part of the replicated Topic schema.
// The authoritative title itself remains an ordinary mesh-replicated topic
// field. A generation prevents a stale turn from renaming a manually edited
// or newly re-armed topic.
const topicAutoTitleAttempts = 3

func initTopicAutoTitle(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS channel_topic_auto_title (
		topic_id TEXT PRIMARY KEY REFERENCES channel_topics(id) ON DELETE CASCADE,
		provisional TEXT NOT NULL,
		generation TEXT NOT NULL,
		attempts INTEGER NOT NULL DEFAULT 0
	)`)
	return err
}

func setTopicAutoTitle(tx *sql.Tx, id, title string, enabled bool) error {
	if !enabled {
		// Keep an explicit manual-name marker, even when it happens to
		// match a historical fallback exactly. Future startups must not
		// reinterpret the user's own title as an accidental legacy one.
		_, err := tx.Exec(`INSERT INTO channel_topic_auto_title(topic_id,provisional,generation,attempts)
			VALUES(?,?,'',?) ON CONFLICT(topic_id) DO UPDATE SET provisional=excluded.provisional,generation='',attempts=excluded.attempts`,
			id, title, topicAutoTitleAttempts)
		return err
	}
	_, err := tx.Exec(`INSERT INTO channel_topic_auto_title(topic_id,provisional,generation,attempts)
		VALUES(?,?,?,0) ON CONFLICT(topic_id) DO UPDATE SET provisional=excluded.provisional,generation=excluded.generation,attempts=0`,
		id, title, newID("title"))
	return err
}

func (s *Store) claimTopicAutoTitle(topicID string) string {
	var generation string
	// Count only actual turns that will receive the hint, not stream events.
	// A bounded number of attempts may run concurrently, but only one can
	// atomically adopt the title.
	err := s.db.QueryRow(`UPDATE channel_topic_auto_title SET attempts=attempts+1
		WHERE topic_id=? AND attempts<? AND EXISTS(SELECT 1 FROM channel_topics t
		WHERE t.id=topic_id AND t.title=provisional)
		RETURNING generation`, topicID, topicAutoTitleAttempts).Scan(&generation)
	if err != nil {
		return ""
	}
	return generation
}

func (s *Store) adoptTopicAutoTitle(topicID, generation, title string, kind TopicKind) (bool, error) {
	if generation == "" || !validAutoTopicTitle(title) {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE channel_topics SET title=?,kind=?
		WHERE id=? AND EXISTS(SELECT 1 FROM channel_topic_auto_title a WHERE a.topic_id=channel_topics.id
		AND a.generation=? AND a.provisional=channel_topics.title)`, title, NormalizeTopicKind(kind), topicID, generation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.Exec("DELETE FROM channel_topic_auto_title WHERE topic_id=? AND generation=?", topicID, generation); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Repair only an unmistakable legacy path-truncation fallback: the stored
// title must be exactly what the former algorithm generated from the first
// request, and must itself be just a truncated path. Never re-title ordinary
// manually named topics, reorder the list, or mutate messages. Mesh followers
// do not write another execution owner's topic.
func (s *Store) RepairLegacyPathTopicTitles() (int, error) {
	rows, err := s.db.Query(`SELECT t.id,t.channel_id,t.title,
		coalesce((SELECT substr(m.text,1,4096) FROM channel_messages m WHERE m.topic_id=t.id
		AND m.sender_type IN ('user','external') AND m.status='done' ORDER BY m.id LIMIT 1),'')
		FROM channel_topics t WHERE t.parent_msg_id=0 AND t.is_main=0 AND t.status='open'
		AND t.title LIKE '%…' AND (instr(t.title,'/')>0 OR instr(t.title,char(92))>0)
		AND NOT EXISTS(SELECT 1 FROM channel_topic_auto_title a WHERE a.topic_id=t.id)
		ORDER BY t.id LIMIT 500`)
	if err != nil {
		return 0, err
	}
	type candidate struct{ id, channel, title, text string }
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err = rows.Scan(&c.id, &c.channel, &c.title, &c.text); err != nil {
			rows.Close()
			return 0, err
		}
		candidates = append(candidates, c)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	count := 0
	for _, c := range candidates {
		if !titlePathOnly(c.title) || s.RequireExecutionOwner(c.channel) != nil {
			continue
		}
		ch, err := s.GetChannel(c.channel)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return count, err
		}
		if ch.IsDM() {
			continue
		}
		clean := stripLeadingMentions(stripTopicMetaTags(c.text), ch.Members)
		if legacyDeriveTopicTitle(clean) != c.title {
			continue
		}
		title := deriveTopicTitle(clean)
		if title == c.title || !validAutoTopicTitle(title) || strings.TrimSpace(clean) == "" {
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			return count, err
		}
		res, err := tx.Exec("UPDATE channel_topics SET title=? WHERE id=? AND title=? AND NOT EXISTS(SELECT 1 FROM channel_topic_auto_title a WHERE a.topic_id=channel_topics.id)", title, c.id, c.title)
		if err != nil {
			tx.Rollback()
			return count, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			tx.Rollback()
			return count, err
		}
		if n > 0 {
			// Refine on a subsequent ordinary turn, without starting a new
			// paid model call. Retain the existing user-visible topic kind.
			if err = setTopicAutoTitle(tx, c.id, title, true); err != nil {
				tx.Rollback()
				return count, err
			}
		}
		if err = tx.Commit(); err != nil {
			return count, err
		}
		count += int(n)
	}
	return count, nil
}
