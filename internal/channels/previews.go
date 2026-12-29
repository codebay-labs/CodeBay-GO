package channels

import "context"

// TopicPreview is a bounded snippet for the conversation list.
type TopicPreview struct {
	ID        int64  `json:"id"`
	Text      string `json:"text"`
	CreatedAt int64  `json:"created_at"`
}

// TopicPreviews uses the topic/id index and never loads message attachments.
func (s *Store) TopicPreviews(ctx context.Context) (map[string]TopicPreview, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id,m.id,substr(m.text,1,120),m.created_at
 FROM channel_topics t JOIN channel_messages m ON m.id=(
 SELECT id FROM channel_messages WHERE topic_id=t.id AND status!='archived' AND sender_type!='system' AND source!='channel_mcp' ORDER BY id DESC LIMIT 1
 ) AND m.channel_id=t.channel_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]TopicPreview)
	for rows.Next() {
		var key string
		var item TopicPreview
		if err := rows.Scan(&key, &item.ID, &item.Text, &item.CreatedAt); err != nil {
			return nil, err
		}
		out[key] = item
	}
	return out, rows.Err()
}
