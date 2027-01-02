package channels

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// InputReceipt is the bounded audit projection of a real, persisted interaction.
// Prompts, answers, commands and other tool/body text never leave the database.
type InputReceipt struct {
	ChannelID  string `json:"channel_id"`
	TopicID    string `json:"topic_id"`
	MemberID   string `json:"member_id"`
	MemberName string `json:"member_name"`
	Kind       string `json:"kind"`
	Outcome    string `json:"outcome"`
	MessageID  int64  `json:"message_id"`
	RequestID  int64  `json:"request_id"`
	StartedMs  int64  `json:"started_ms"`
	EndedMs    int64  `json:"ended_ms"`
}

type InputReceiptPage struct {
	Items          []InputReceipt `json:"items"`
	NextBeforeID   int64          `json:"next_before_id"`
	NextBeforeTool int            `json:"next_before_tool,omitempty"`
}

const inputReceiptScan = 500
const inputReceiptLimit = 200

// InputReceipts traverses at most 500 message rows and returns at most 200
// receipts, with a stable exclusive message/tool cursor. Empty intermediate
// pages are intentional: a workspace with sparse receipts must not scan its
// entire history for one request. The tool cursor is its array index plus one.
func (s *Store) InputReceipts(ctx context.Context, channelID, topicID string, beforeID int64, beforeTool int) (InputReceiptPage, error) {
	page := InputReceiptPage{Items: []InputReceipt{}}
	if beforeID < 0 || beforeTool < 0 || (beforeTool > 0 && beforeID == 0) {
		return page, fmt.Errorf("invalid input receipt cursor")
	}
	// Read transaction pins the bounded message window and its tool contents to
	// the same snapshot while the streaming writer can still update other turns.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	where := "WHERE 1=1"
	var args []any
	if channelID != "" {
		where += " AND channel_id=?"
		args = append(args, channelID)
	}
	if topicID != "" {
		where += " AND topic_id=?"
		args = append(args, topicID)
	}
	if beforeID > 0 {
		if beforeTool > 0 {
			where += " AND id<=?"
		} else {
			where += " AND id<?"
		}
		args = append(args, beforeID)
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM channel_messages `+where+` ORDER BY id DESC LIMIT ?`, append(args, inputReceiptScan+1)...)
	if err != nil {
		return page, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return page, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(ids) == 0 {
		return page, err
	}
	if len(ids) > inputReceiptScan {
		ids = ids[:inputReceiptScan]
		page.NextBeforeID = ids[len(ids)-1]
	}
	// Only the limited ID range is inspected; SQLite projects reserved metadata
	// and never transfers the unbounded content or raw tools JSON to the UI.
	where += " AND id BETWEEN ? AND ? AND sender_type='member'"
	args = append(args, ids[len(ids)-1], ids[0])
	cursor := ""
	if beforeTool > 0 {
		cursor = " AND (m.id<>? OR CAST(j.key AS INTEGER)<?)"
		args = append(args, beforeID, beforeTool-1)
	}
	query := `WITH messages AS MATERIALIZED (SELECT id,channel_id,topic_id,sender_id,substr(sender_name,1,128) AS sender_name,tools_json FROM channel_messages ` + where + `), entries AS (
 SELECT m.id,m.channel_id,m.topic_id,m.sender_id,m.sender_name,CAST(j.key AS INTEGER) AS ordinal,
 CASE WHEN j.type='object' THEN j.value ELSE '{}' END AS data
 FROM messages m, json_each(CASE WHEN json_valid(m.tools_json) THEN CASE WHEN json_type(m.tools_json)='array' THEN m.tools_json ELSE '[]' END ELSE '[]' END) j
 WHERE j.type='object'` + cursor + `
 ) SELECT id,channel_id,topic_id,sender_id,sender_name,ordinal,
 json_extract(data,'$.call_id'),json_extract(data,'$.kind'),COALESCE(json_extract(data,'$.status'),''),
 COALESCE(CAST(json_extract(data,'$.started_ms') AS INTEGER),0),COALESCE(CAST(json_extract(data,'$.ended_ms') AS INTEGER),0)
 FROM entries WHERE json_extract(data,'$.kind') IN ('channel_question','channel_permission')
 AND substr(json_extract(data,'$.call_id'),1,14)='channel-input:'
 ORDER BY id DESC,ordinal DESC LIMIT ?`
	rows, err = tx.QueryContext(ctx, query, append(args, inputReceiptLimit+1)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var lastID int64
	var lastTool, seen int
	for rows.Next() {
		var r InputReceipt
		var callID string
		var ordinal int
		if err := rows.Scan(&r.MessageID, &r.ChannelID, &r.TopicID, &r.MemberID, &r.MemberName, &ordinal, &callID, &r.Kind, &r.Outcome, &r.StartedMs, &r.EndedMs); err != nil {
			return page, err
		}
		if seen == inputReceiptLimit {
			page.NextBeforeID, page.NextBeforeTool = lastID, lastTool
			break
		}
		lastID, lastTool = r.MessageID, ordinal+1
		seen++
		req, err := strconv.ParseInt(strings.TrimPrefix(callID, "channel-input:"), 10, 64)
		if err != nil || req <= 0 || callID != fmt.Sprintf("channel-input:%d", req) || r.MemberID == "" {
			continue
		}
		r.RequestID = req
		switch r.Outcome {
		case "pending", "closed", "allow_once", "allow_always", "reject_once", "reject_always", "selected", "answered", "decline", "cancel", "cancelled":
		default:
			r.Outcome = "unknown" // Never emit arbitrary provider status text.
		}
		page.Items = append(page.Items, r)
	}
	return page, rows.Err()
}
