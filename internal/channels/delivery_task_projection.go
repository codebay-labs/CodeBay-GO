package channels

import (
	"database/sql"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

func clipStageText(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	s := text[:limit]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}
func safeStageText(text string, limit int) string {
	if !snapshot.SafeAuditSummary(text) {
		return ""
	}
	v, _ := clipStageText(strings.TrimSpace(text), limit)
	return v
}

// Hydrate only the selected stage page with existing TaskRelation semantics.
// All causal roots come from the projection's verified stage grouping, not the
// legacy workspace fallback to GoalID, nor a chronological guess.
func hydrateDeliveryTasks(tx *sql.Tx, channel, topic string, items []Deliverable, exactMessage int64) error {
	byStage := map[string]*Deliverable{}
	byRoot := map[int64]*Deliverable{}
	ids := []string{}
	roots := []int64{}
	for i := range items {
		d := &items[i]
		if d.Kind != "stage" {
			if d.Kind == "reply" || d.Kind == "task_event" {
				d.Title = safeStageText(d.Title, 180)
				if d.Title == "" {
					d.Title = "Historical reply"
				}
				d.Summary = safeStageText(d.Summary, 500)
			}
			continue
		}
		byStage[d.StageID] = d
		byRoot[d.RequestMessageID] = d
		ids = append(ids, d.StageID)
		roots = append(roots, d.RequestMessageID)
		d.RequestExcerpt = safeStageText(d.Title, 800)
		if exactMessage == d.RequestMessageID {
			d.RequestTextTruncated = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	workspaces := map[string]*Workspace{}
	for _, id := range ids {
		d := byStage[id]
		workspaces[id] = &Workspace{GoalID: d.RequestMessageID, Prompts: map[int64]TopicPrompt{d.RequestMessageID: {ID: d.RequestMessageID, Text: d.Title}}}
	}
	rawRoots, _ := json.Marshal(roots)
	rows, err := tx.Query(`SELECT m.id,m.topic_id,m.sender_name,substr(m.text,1,4097),length(m.text) FROM channel_messages m JOIN json_each(?) r ON m.id=r.value WHERE m.channel_id=? AND m.sender_type IN ('user','external')`, string(rawRoots), channel)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var tid, author, body string
		var chars int
		if err = rows.Scan(&id, &tid, &author, &body, &chars); err != nil {
			rows.Close()
			return err
		}
		d := byRoot[id]
		if d == nil || d.TopicID != tid {
			continue
		}
		author = safeStageText(author, 180)
		d.Initiator = author
		if snapshot.SafeAuditSummary(body) {
			d.RequestExcerpt, _ = clipStageText(body, 800)
			if exactMessage == id {
				d.RequestText, d.RequestTextTruncated = clipStageText(body, 4096)
				d.RequestTextTruncated = d.RequestTextTruncated || chars > 4097
			}
		} else if exactMessage == id {
			d.RequestTextTruncated = true
		}
		w := workspaces[d.StageID]
		w.Prompts[id] = TopicPrompt{ID: id, Author: author, Text: d.RequestExcerpt}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var prefs Collaboration
	var prefsRaw string
	if err = tx.QueryRow(`SELECT collaboration_json FROM channels WHERE id=?`, channel).Scan(&prefsRaw); err != nil {
		return err
	}
	_ = json.Unmarshal([]byte(prefsRaw), &prefs)
	rawIDs, _ := json.Marshal(ids)
	// Reuse exactly the same root/trigger projection, including reply-only rows
	// and linked historical files, but load compact task metadata only for roots
	// in this page. No file/media body, image, prompt or tool output is hydrated.
	query := strings.TrimSuffix(deliveryRawCTE, " )") + deliveryReplyUnion + " )" + deliveryScopeCTE + `,filter_args AS (SELECT 0 requested), page_messages AS (SELECT DISTINCT e.stage_id,CAST(json_extract(e.payload,'$.message_id') AS INTEGER) message_id FROM scoped e JOIN json_each(?) wanted ON wanted.value=e.stage_id WHERE e.kind!='stage') SELECT p.stage_id,m.id,m.sender_name,m.sender_id,m.status,m.trigger_id,m.work_json,substr(m.text,1,500) FROM page_messages p JOIN channel_messages m ON m.id=p.message_id LEFT JOIN channel_publications pub ON pub.message=m.id WHERE m.channel_id=? AND m.sender_type='member' ORDER BY p.stage_id,coalesce(pub.seq,9223372036854775807),m.id`
	rows, err = tx.Query(query, channel, topic, topic, string(rawIDs), channel)
	if err != nil {
		return err
	}
	for rows.Next() {
		var sid, author, member, raw, body string
		var id, trigger int64
		var status MessageStatus
		if err = rows.Scan(&sid, &id, &author, &member, &status, &trigger, &raw, &body); err != nil {
			rows.Close()
			return err
		}
		d := byStage[sid]
		w := workspaces[sid]
		if d == nil || w == nil {
			continue
		}
		var turn WorkTurn
		if raw != "" {
			if json.Unmarshal([]byte(raw), &turn) != nil {
				continue
			}
		}
		if strings.HasPrefix(turn.Action, "workspace_") {
			continue
		}
		turn.ID = id
		turn.Root = d.RequestMessageID
		turn.Status = status
		if turn.Trigger == 0 {
			turn.Trigger = trigger
		}
		if turn.Author == "" {
			turn.Author = author
		}
		if turn.Member == "" {
			turn.Member = member
		}
		if turn.Summary == "" && status == MessageDone {
			turn.Summary = brief(body, 140)
		}
		if turn.Status == MessageDone {
			for _, n := range turn.Notes {
				w.merge(n, prefs.DuplicateDetectEnabled())
			}
		}
		w.Turns = append(w.Turns, turn)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		d := byStage[id]
		w := workspaces[id]
		rels := w.TaskRelations()
		if len(rels) > 0 {
			rel := rels[0]
			// Initiator belongs to the original user message, not the first responding member. A missing legacy sender name remains unknown.
			d.Assignees = safeNames(rel.Assignees)
			for _, turn := range w.Turns {
				if turn.Action == "channel_reply" {
					if n := safeStageText(turn.Author, 180); n != "" {
						d.Assignees = appendUniqueStr(d.Assignees, n)
					}
				}
			}
			d.Verifiers = safeNames(rel.Verifiers)
			d.Verdict = safeStageText(rel.Verdict, 40)
			d.LatestMessageID = rel.LatestID
			d.TaskResult = safeStageText(rel.Result, 500)
			if d.Summary == "" {
				d.Summary = d.TaskResult
			}
			d.TaskStatus = resolveTaskStatus(*d, rel.Status)
		} else {
			d.TaskStatus = resolveTaskStatus(*d, "")
		}
		for _, m := range d.RuntimeMembers {
			if n := safeStageText(m.Name, 180); n != "" {
				d.Assignees = appendUniqueStr(d.Assignees, n)
			}
		}
		if len(d.Assignees) > 64 {
			d.Assignees = d.Assignees[:64]
		}
		for _, n := range w.Notes {
			if len(d.PendingNotes) >= 16 {
				break
			}
			if (n.Kind == "待决" || n.Kind == "阻塞") && len(n.Text) <= 2048 && snapshot.SafeAuditSummary(n.Text) {
				d.PendingNotes = append(d.PendingNotes, protocol.DeliveryPendingNote{Kind: n.Kind, Text: n.Text, Source: n.Source})
			}
		}
	}
	return nil
}
func safeNames(in []string) []string {
	out := []string{}
	for _, n := range in {
		if v := safeStageText(n, 180); v != "" {
			out = appendUniqueStr(out, v)
		}
		if len(out) >= 64 {
			break
		}
	}
	return out
}
func resolveTaskStatus(d Deliverable, legacy string) string {
	switch d.Status {
	case "streaming":
		switch d.TaskStatus {
		case "running", "queued", "awaiting_approval":
			return d.TaskStatus
		}
		if legacy == "执行中" {
			return "running"
		}
		return "pending"
	case "error":
		return "failed"
	case "cancelled":
		return "cancelled"
	}
	switch legacy {
	case "失败":
		return "failed"
	case "阻塞":
		return "blocked"
	case "待决":
		return "decision_needed"
	case "完成":
		return "completed"
	case "等待响应":
		return "awaiting_response"
	case "中断":
		return "cancelled"
	case "已回复":
		return "answered"
	}
	// A settled stage cannot be called running because an old task_update note
	// or workspace progress flag survived. Without a terminal reply be explicit.
	if d.ReplyCount > 0 {
		return "answered"
	}
	return "pending"
}
