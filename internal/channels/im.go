package channels

// MessageCursor returns the last message before a binding was enabled.
// Only IDs are read, avoiding copies of historical attachments.
func (s *Store) MessageCursor(topic string, before int64) (int64, error) {
	var id int64
	err := s.db.QueryRow("SELECT COALESCE(MAX(id),0) FROM channel_messages WHERE status!='archived' AND topic_id=? AND created_at<?", topic, before).Scan(&id)
	return id, err
}

func (s *Store) TopicMessage(topic string, id int64) (Message, error) {
	rows, err := s.db.Query(`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
 sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
 status, error, hop, created_at, trigger_id, work_json FROM channel_messages WHERE status!='archived' AND topic_id=? AND id=?`, topic, id)
	if err != nil {
		return Message{}, err
	}
	defer rows.Close()
	list, err := scanMessages(rows)
	if err != nil {
		return Message{}, err
	}
	if len(list) == 0 {
		return Message{}, ErrNotFound
	}
	return list[0], nil
}
