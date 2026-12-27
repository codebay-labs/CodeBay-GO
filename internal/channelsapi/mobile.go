package channelsapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

const mobilePageBudget = 900 << 10

// A continuation pins the message and its revision so edits cannot mix chunks.
func mobileTextPart(m channels.Message, offset int, revision string) (map[string]any, error) {
	if offset < 0 || offset >= len(m.Text) || !utf8.RuneStart(m.Text[offset]) {
		return nil, fmt.Errorf("invalid text offset")
	}
	version := fmt.Sprintf("%x", sha256.Sum256([]byte(m.Text)))
	if offset != 0 && version != revision {
		return nil, fmt.Errorf("message changed")
	}
	// Even escaped control characters occupy at most six JSON bytes per byte.
	end := offset + min(128<<10, len(m.Text)-offset)
	for end < len(m.Text) && !utf8.RuneStart(m.Text[end]) {
		end--
	}
	part := map[string]any{"id": m.ID, "text": m.Text[offset:end]}
	if end < len(m.Text) {
		part["next_part"] = fmt.Sprintf("%d:%d:%s", m.ID, end, version)
	}
	return part, nil
}

// Project before IPC encoding. The normal timeline includes full tool logs,
// images and work history, which can exceed the frame limit in one turn.
func mobilePage(msgs []channels.Message, older bool) (map[string]any, error) {
	rows := make([]json.RawMessage, 0, len(msgs))
	var nextPart string
	var split bool
	size := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		tools := make([]map[string]string, 0, min(20, len(m.Tools)))
		for _, tool := range m.Tools {
			if name := strings.TrimSpace(tool.Name); name != "" {
				tools = append(tools, map[string]string{"name": name})
				if len(tools) == 20 {
					break
				}
			}
		}
		fields := map[string]any{
			"id": m.ID, "sender_type": m.SenderType, "sender_id": m.SenderID,
			"sender_name": m.SenderName, "sender_handle": m.SenderHandle, "sender_remote": m.SenderRemote,
			"text": m.Text, "status": m.Status, "created_at": m.CreatedAt, "tools": tools,
		}
		row, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		// Leave room for the HTTP envelope and keep the newest contiguous suffix.
		if size+len(row) > mobilePageBudget {
			if len(rows) > 0 {
				older, split = true, true
				break
			}
			part, err := mobileTextPart(m, 0, "")
			if err != nil {
				return nil, err
			}
			fields["text"] = part["text"]
			nextPart, _ = part["next_part"].(string)
			row, err = json.Marshal(fields)
			if err != nil || len(row) > mobilePageBudget {
				return nil, fmt.Errorf("oversized message metadata")
			}
			rows = append(rows, row)
			split = i > 0
			older = older || split
			break
		}
		size += len(row)
		rows = append(rows, row)
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return map[string]any{"messages": rows, "older": older, "split": split, "next_part": nextPart}, nil
}

// Keep local avatars out of the generic member JSON used in agent prompts.
func mobileChannels(list []channels.Channel) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, ch := range list {
		members := make([]map[string]any, 0, len(ch.Members))
		for _, m := range ch.Members {
			profile := m.ProfileID
			if profile == "" && ch.IsDM() {
				profile = ch.DMProfileID
			}
			members = append(members, map[string]any{
				"profile_id": profile,
				"id":         m.ID, "avatar": m.Avatar, "handle": m.Handle, "display_name": m.DisplayName,
				"remote": m.Remote, "agent_kind": m.AgentKind, "model": m.Model,
			})
		}
		topics := make([]map[string]any, 0, len(ch.Topics))
		main, _ := ch.MainTopic()
		for _, t := range ch.Topics {
			topics = append(topics, map[string]any{
				"id": t.ID, "title": t.Title, "is_main": t.ID == main.ID, "parent_msg_id": t.ParentMsgID,
				"done_means": t.DoneMeans, "verify": map[string]any{"state": t.Verify.State},
			})
		}
		out = append(out, map[string]any{
			"id": ch.ID, "name": ch.Name, "avatar": ch.Avatar, "kind": ch.Kind,
			"pinned": ch.Pinned, "members": members, "topics": topics,
		})
	}
	return out
}
