package channels

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// SideCommand identifies an explicit query before any normal send path.
type SideCommand struct {
	Kind, Target, Question string
}

func ParseSideCommand(text string) (SideCommand, bool, string) {
	text = strings.TrimSpace(text)
	word, rest := text, ""
	// Split on all Unicode whitespace without altering the question.
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		word, rest = text[:i], strings.TrimSpace(text[i:])
	} else {
		word, rest = text, ""
	}
	kind := strings.ToLower(word)
	if kind != "/btw" && kind != "/progress" {
		return SideCommand{}, false, ""
	}
	c := SideCommand{Kind: kind[1:]}
	if strings.HasPrefix(rest, "@") {
		target := rest[1:]
		if strings.HasPrefix(target, `"`) {
			end := strings.Index(target[1:], `"`)
			if end < 0 {
				return c, true, "成员名称引号未闭合"
			}
			c.Target = target[1 : end+1]
			rest = strings.TrimSpace(target[end+2:])
		} else {
			i := strings.IndexFunc(target, unicode.IsSpace)
			if i < 0 {
				i = len(target)
			}
			c.Target = target[:i]
			rest = strings.TrimSpace(target[i:])
		}
		if c.Target == "" || strings.HasPrefix(rest, "@") {
			return c, true, "请一次只指定一位成员"
		}
	}
	c.Question = rest
	if kind == "/progress" && rest != "" || kind == "/btw" && (rest == "" || utf8.RuneCountInString(rest) > 1000) {
		return c, true, "用法：/progress [@成员] 或 /btw [@成员] 问题（最多 1000 字）"
	}
	switch strings.TrimRight(rest, "?？") {
	case "当前进度如何", "进度怎么样", "现在到哪了":
		c.Kind, c.Question = "progress", ""
	}
	return c, true, ""
}

// SideToolStep is a bounded, read-only snapshot of one tool call executed in the active turn.
type SideToolStep struct {
	Name      string
	Kind      string
	Status    string
	Target    string
	Output    string // bounded tail for failed/error tools only
	StartedMs int64
	EndedMs   int64
}

// SideRuntime contains only safe runtime fields; Attempt identifies retries
// even if the message ID is reused.
type SideRuntime struct {
	State             MemberState
	Attempt           string
	MessageID         int64
	StartedAt         time.Time
	LastEventAt       time.Time
	Queued, ToolCount int
	Activity          string
	ActiveToolName    string
	Task              string
	Plan              []acp.PlanItem
	Thought           string
	Tools             []SideToolStep
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

func (h *Hub) SideRuntime(channelID, topicID, memberID string) SideRuntime {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := SideRuntime{State: MemberIdle}
	m := h.live[SessionKey(channelID, topicID, memberID)]
	if m != nil {
		r.State, r.Attempt, r.MessageID, r.StartedAt = m.state, m.lastAttempt, m.activeMsgID, m.started
		r.LastEventAt = m.lastEventAt
		r.Task = m.work.Task
		r.Thought = m.lastThought
		if len(m.plan) > 0 {
			r.Plan = append([]acp.PlanItem(nil), m.plan...)
		}
		r.Queued, r.ToolCount = len(m.queue), len(m.tools)
		if len(m.tools) > 0 {
			start := 0
			if len(m.tools) > 64 {
				start = len(m.tools) - 64
			}
			r.Tools = make([]SideToolStep, 0, len(m.tools)-start)
			for _, tl := range m.tools[start:] {
				target := strings.TrimSpace(tl.Command)
				if target == "" {
					target = strings.TrimSpace(tl.Detail)
				}
				out := ""
				st := strings.ToLower(tl.Status)
				if st == "failed" || st == "error" {
					out = tailUTF8(tl.Output, 600)
				}
				r.Tools = append(r.Tools, SideToolStep{
					Name:      tl.Name,
					Kind:      tl.Kind,
					Status:    tl.Status,
					Target:    target,
					Output:    out,
					StartedMs: tl.StartedMs,
					EndedMs:   tl.EndedMs,
				})
			}
		}
		for i := len(m.tools) - 1; i >= 0; i-- {
			tl := m.tools[i]
			switch strings.ToLower(tl.Status) {
			case "pending", "in_progress", "running":
				switch strings.ToLower(tl.Kind) {
				case "read", "search", "edit", "execute", "think", "fetch":
					r.Activity = strings.ToLower(tl.Kind)
				default:
					r.Activity = "tool"
				}
				name := firstNonEmptyLine(tl.Name)
				if name == "" {
					name = firstNonEmptyLine(tl.Command)
				}
				if name == "" {
					name = strings.TrimSpace(tl.Kind)
				}
				r.ActiveToolName = name
			}
			if r.Activity != "" {
				break
			}
		}
	}
	if r.State == MemberIdle || r.State == MemberError {
		if !h.store.quotaCooldown(memberID).until.IsZero() {
			r.State = MemberQuota
		}
	}
	return r
}

// LatestSideMessage reads a single member's latest primary turn.
func (s *Store) LatestSideMessage(topic, member string) (Message, error) {
	rows, err := s.db.Query(`SELECT id, channel_id, topic_id, sender_type, sender_id, sender_name, sender_handle,
 sender_kind, sender_remote, source, text, mentions_json, tools_json, images_json,
 status, error, hop, created_at, trigger_id, work_json
 FROM channel_messages WHERE topic_id=? AND sender_type=? AND sender_id=? AND source!='channel_mcp' ORDER BY id DESC LIMIT 1`, topic, SenderMember, member)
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

// SideTurnText copies only the current visible assistant text for an exact
// attempt. It never flushes or advances stream state.
func (h *Hub) SideTurnText(channelID, topicID, memberID, attempt string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.live[SessionKey(channelID, topicID, memberID)]; m != nil && attempt != "" && m.attempt == attempt {
		text := m.lastCleaned
		// Bound copies without cutting a UTF-8 sequence.
		if len(text) > 24000 {
			end := 24000
			for end > 0 && !utf8.RuneStart(text[end]) {
				end--
			}
			text = text[:end]
		}
		return text
	}
	return ""
}
