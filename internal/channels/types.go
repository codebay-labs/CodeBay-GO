// Package channels implements project-scoped multi-agent group chat rooms
// ("Channels") that coordinate local and remote ACP agents through @mention
// handoffs and an optional default lead member. Each channel owns a shared
// member roster and hosts multiple isolated topics (features, bugs, tasks),
// each with its own message timeline and per-member ACP sessions.
package channels

import (
	"context"
	"strings"
	"time"
)

// DefaultMaxAutoHops bounds autonomous member-to-member relay hops after one
// user turn so two agents cannot loop forever.
const DefaultMaxAutoHops = 6

// MaxAutoHopsLimit is the upper bound accepted from settings or UI inputs.
const MaxAutoHopsLimit = 20

// TopicKind classifies a topic inside a channel.
type TopicKind string

const (
	TopicGeneral     TopicKind = "general"
	TopicFeature     TopicKind = "feature"
	TopicBug         TopicKind = "bug"
	TopicInvestigate TopicKind = "investigate"
)

// NormalizeTopicKind coerces unknown values to TopicGeneral.
func NormalizeTopicKind(k TopicKind) TopicKind {
	switch k {
	case TopicFeature, TopicBug, TopicInvestigate, TopicGeneral:
		return k
	default:
		return TopicGeneral
	}
}

// TopicStatus tracks whether a topic is active or resolved/archived.
type TopicStatus string

const (
	TopicOpen     TopicStatus = "open"
	TopicResolved TopicStatus = "resolved"
)

// SenderType identifies who produced a channel message.
type SenderType string

const (
	SenderUser     SenderType = "user"
	SenderMember   SenderType = "member"
	SenderSystem   SenderType = "system"
	SenderExternal SenderType = "external"
)

// MessageStatus tracks the lifecycle of one channel message.
type MessageStatus string

const (
	MessageStreaming MessageStatus = "streaming"
	MessageDone      MessageStatus = "done"
	MessageError     MessageStatus = "error"
	MessageCancelled MessageStatus = "cancelled"
)

// SourceCodeBayUI is the default message origin for messages sent in the app.
const SourceCodeBayUI = "codebay_ui"

// Channel is one project-scoped collaboration team. It owns the shared ACP
// member roster and hosts multiple isolated Topics.
type Channel struct {
	ID               string            `json:"id"`
	ProjectKey       string            `json:"project_key"`
	Name             string            `json:"name"`
	Description      string            `json:"description,omitempty"`
	LeadMemberID     string            `json:"lead_member_id,omitempty"`
	MaxAutoHops      int               `json:"max_auto_hops"`
	Members          []Member          `json:"members,omitempty"`
	Topics           []Topic           `json:"topics,omitempty"`
	ExternalBindings []ExternalBinding `json:"external_bindings,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

// Topic is one isolated workstream (feature, bug, investigation, or general
// thread) inside a channel. Messages and per-member ACP sessions are scoped to
// one topic while sharing the parent channel's member roster.
type Topic struct {
	ID          string      `json:"id"`
	ChannelID   string      `json:"channel_id"`
	Title       string      `json:"title"`
	Kind        TopicKind   `json:"kind"`
	Status      TopicStatus `json:"status"`
	Description string      `json:"description,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// EffectiveMaxAutoHops returns the channel's hop cap with safe defaults.
func (c Channel) EffectiveMaxAutoHops() int {
	if c.MaxAutoHops <= 0 {
		return DefaultMaxAutoHops
	}
	if c.MaxAutoHops > MaxAutoHopsLimit {
		return MaxAutoHopsLimit
	}
	return c.MaxAutoHops
}

// MemberByID returns the member with id and whether it exists.
func (c Channel) MemberByID(id string) (Member, bool) {
	for _, m := range c.Members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

// MemberByHandle returns the member with a case-insensitive handle match.
func (c Channel) MemberByHandle(handle string) (Member, bool) {
	want := NormalizeHandle(handle)
	if want == "" {
		return Member{}, false
	}
	for _, m := range c.Members {
		if strings.EqualFold(NormalizeHandle(m.Handle), want) {
			return m, true
		}
	}
	return Member{}, false
}

// TopicByID returns the topic with id and whether it exists.
func (c Channel) TopicByID(id string) (Topic, bool) {
	for _, t := range c.Topics {
		if t.ID == id {
			return t, true
		}
	}
	return Topic{}, false
}

// Member is one configured ACP participant inside a channel. Each member has
// exactly one project endpoint: either local (Remote == "") or remote (SSH host).
type Member struct {
	ID            string    `json:"id"`
	ChannelID     string    `json:"channel_id"`
	Handle        string    `json:"handle"`
	DisplayName   string    `json:"display_name,omitempty"`
	AgentKind     string    `json:"agent_kind"`
	Remote        string    `json:"remote,omitempty"`
	WorkDir       string    `json:"work_dir"`
	Role          string    `json:"role,omitempty"`
	Persona       string    `json:"persona,omitempty"`
	Skills        []string  `json:"skills,omitempty"`
	AutoApprove   bool      `json:"auto_approve,omitempty"`
	Enabled       bool      `json:"enabled"`
	SessionID     string    `json:"session_id,omitempty"`
	ConfigVersion int       `json:"config_version"`
	LastSeenMsgID int64     `json:"last_seen_msg_id"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Label returns the human-facing name for UI headers and timeline chips.
func (m Member) Label() string {
	if s := strings.TrimSpace(m.DisplayName); s != "" {
		return s
	}
	return strings.TrimSpace(m.Handle)
}

// EndpointChanged reports whether updating m to next requires recreating the
// backing ACP session (agent binary, host, or working directory changed).
func (m Member) EndpointChanged(next Member) bool {
	return m.AgentKind != next.AgentKind ||
		strings.TrimSpace(m.Remote) != strings.TrimSpace(next.Remote) ||
		strings.TrimSpace(m.WorkDir) != strings.TrimSpace(next.WorkDir)
}

// ToolSummary records a compact ACP-aligned view of one tool call executed
// during a member turn.
type ToolSummary struct {
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name"`
	Kind      string `json:"kind,omitempty"`
	Status    string `json:"status,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Command   string `json:"command,omitempty"`
	Output    string `json:"output,omitempty"`
	StartedMs int64  `json:"started_ms,omitempty"`
	EndedMs   int64  `json:"ended_ms,omitempty"`
}

// Message is one timeline entry inside a channel topic.
type Message struct {
	ID           int64         `json:"id"`
	ChannelID    string        `json:"channel_id"`
	TopicID      string        `json:"topic_id"`
	SenderType   SenderType    `json:"sender_type"`
	SenderID     string        `json:"sender_id,omitempty"`
	SenderName   string        `json:"sender_name,omitempty"`
	SenderHandle string        `json:"sender_handle,omitempty"`
	SenderKind   string        `json:"sender_kind,omitempty"`
	SenderRemote string        `json:"sender_remote,omitempty"`
	Source       string        `json:"source"`
	Text         string        `json:"text"`
	Mentions     []string      `json:"mentions,omitempty"`
	Tools        []ToolSummary `json:"tools,omitempty"`
	Status       MessageStatus `json:"status"`
	Error        string        `json:"error,omitempty"`
	Hop          int           `json:"hop,omitempty"`
	CreatedAt    time.Time     `json:"created_at"`
}

// ExternalBinding reserves metadata for future external IM bridges (Feishu,
// Slack, WeCom, Webhook, etc.) attached to a channel.
type ExternalBinding struct {
	ID         string    `json:"id"`
	ChannelID  string    `json:"channel_id"`
	Provider   string    `json:"provider"`
	ExternalID string    `json:"external_id"`
	Name       string    `json:"name,omitempty"`
	Enabled    bool      `json:"enabled"`
	MetaJSON   string    `json:"meta_json,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// InboundMessage is a normalized external message accepted by Hub via a
// ChannelAdapter.
type InboundMessage struct {
	ChannelID  string
	TopicID    string
	Source     string
	SenderID   string
	SenderName string
	Text       string
}

// OutboundEvent is emitted to registered ChannelAdapters whenever a topic
// produces a completed message or status change.
type OutboundEvent struct {
	ChannelID string
	TopicID   string
	Message   Message
}

// ChannelAdapter is the extension point for future external bot/IM integrations.
// No adapter is shipped in v1, but Hub routes inbound and outbound events
// through this interface so external bridges can plug in without changing core.
type ChannelAdapter interface {
	Name() string
	Start(ctx context.Context, onInbound func(InboundMessage)) error
	Push(ctx context.Context, ev OutboundEvent) error
}

// NormalizeHandle strips leading '@' markers and whitespace so handles compare
// consistently in storage and @mention routing.
func NormalizeHandle(raw string) string {
	s := strings.TrimSpace(raw)
	for strings.HasPrefix(s, "@") {
		s = strings.TrimPrefix(s, "@")
	}
	s = strings.TrimSpace(s)
	fields := strings.Fields(s)
	return strings.Join(fields, "-")
}

// CleanSkills trims empty items and deduplicates a skill list preserving order.
func CleanSkills(skills []string) []string {
	out := make([]string, 0, len(skills))
	seen := make(map[string]bool, len(skills))
	for _, raw := range skills {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

// SessionKey returns the daemon-scoped ACP session ID for one member inside one
// topic. Using the "chan:" prefix isolates channel sessions from ordinary Agent tabs.
func SessionKey(channelID, topicID, memberID string) string {
	return "chan:" + channelID + ":" + topicID + ":" + memberID
}

// ParseSessionKey extracts (channelID, topicID, memberID) from a channel ACP
// session ID.
func ParseSessionKey(id string) (channelID, topicID, memberID string, ok bool) {
	rest, found := strings.CutPrefix(id, "chan:")
	if !found {
		return "", "", "", false
	}
	parts := strings.Split(rest, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}
