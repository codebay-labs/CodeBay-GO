package channels

import (
	"fmt"
	"strings"
)

// enrichKnowledgeItems joins only metadata and exact source identity, never
// artifact bytes or entire source messages. Call after closing cursor rows.
func (s *Store) enrichKnowledgeItems(items []KnowledgeItem) error {
	for start := 0; start < len(items); start += 128 {
		end := min(start+128, len(items))
		byID := map[string]*KnowledgeItem{}
		args := make([]any, 0, end-start)
		fields := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			k := &items[i]
			k.Automatic = strings.HasPrefix(k.ID, "kn-auto-") && (k.CreatedBy == autoArtifactAuthor || k.CreatedBy == autoStageAuthor)
			args = append(args, k.ID)
			fields = append(fields, "?")
			byID[k.ID] = k
		}
		rows, err := s.db.Query(`SELECT k.id,coalesce(t.title,''),m.id IS NOT NULL,
 coalesce(root.id,0),
 coalesce(a.artifact,0),coalesce(a.message,0),coalesce(a.version,0),coalesce(a.name,''),coalesce(a.kind,''),coalesce(a.mime,''),coalesce(a.digest,''),
 CASE WHEN a.source_only!=0 THEN coalesce(a.body_size,0) ELSE coalesce(length(a.body),0) END,
 coalesce(a.source_only,0),coalesce(a.source_node,0),
 CASE WHEN a.message IS NULL THEN 0 WHEN a.source_only=0 THEN 1 ELSE EXISTS(SELECT 1 FROM channel_artifact_local l WHERE l.message=a.message AND length(l.body)=a.body_size) END
 FROM channel_knowledge k LEFT JOIN channel_topics t ON t.id=k.topic_id AND t.channel_id=k.channel_id
 LEFT JOIN channel_messages m ON m.id=k.source_msg_id AND m.topic_id=k.topic_id AND m.channel_id=k.channel_id
 LEFT JOIN channel_artifacts a ON a.message=m.id AND a.topic=k.topic_id
 LEFT JOIN channel_messages root ON root.id=CASE WHEN k.created_by='auto:stage' THEN k.source_msg_id WHEN json_valid(m.work_json) THEN coalesce(json_extract(m.work_json,'$.Root'),0) ELSE 0 END
 AND root.channel_id=k.channel_id AND root.topic_id=k.topic_id AND root.sender_type IN ('user','external')
 WHERE k.id IN (`+strings.Join(fields, ",")+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, topicTitle string
			var sourceAvailable bool
			var root int64
			var a KnowledgeArtifactRef
			if err = rows.Scan(&id, &topicTitle, &sourceAvailable, &root, &a.ID, &a.MessageID, &a.Version, &a.Name, &a.Kind, &a.Mime, &a.Digest, &a.Size, &a.SourceOnly, &a.SourceNode, &a.LocalAvailable); err != nil {
				rows.Close()
				return err
			}
			k := byID[id]
			k.SourceTopicTitle = safeKnowledgeText(topicTitle, 180)
			k.SourceAvailable = sourceAvailable
			if k.Automatic && root > 0 {
				k.RequestMessageID = root
				k.StageID = fmt.Sprintf("stage:%s:%d", k.TopicID, root)
			}
			if k.Automatic && k.CreatedBy == autoArtifactAuthor && a.ID > 0 && a.MessageID == k.SourceMsgID && a.Version > 0 && validDeliverableHash(a.Digest) && k.ID == autoKnowledgeID("artifact", k.ChannelID, k.TopicID, a.ID, a.Version, a.Digest) {
				a.TopicID = k.TopicID
				k.Artifact = &a
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
