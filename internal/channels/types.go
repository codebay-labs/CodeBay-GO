// Package channels implements project-scoped multi-agent group chat rooms
// ("Channels") that coordinate local and remote ACP agents through @mention
// handoffs and an optional default lead member. Each channel owns a shared
// member roster and hosts multiple isolated topics (features, bugs, tasks),
// each with its own message timeline and per-member ACP sessions.
package channels

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/policy"
)

// ErrHandleImmutable is returned when a caller attempts to change an already
// assigned member or profile @handle.
var ErrHandleImmutable = errors.New("channels: handle cannot be modified after creation")

// ProfileAffectedMember captures one linked member changed by a global profile
// update, forced sync, or unlink operation.
type ProfileAffectedMember struct {
	ChannelID       string
	MemberID        string
	Before          Member
	After           Member
	EndpointChanged bool
}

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

// IsolationMode controls how concurrent writable turns targeting the same
// (remote, directory) are isolated from each other.
type IsolationMode string

const (
	IsolationAuto     IsolationMode = ""         // Git repo -> worktree on conflict; non-git -> shared
	IsolationWorktree IsolationMode = "worktree" // Always isolate writable turns with git worktrees
	IsolationShared   IsolationMode = "shared"   // Unrestricted shared directory
)

// NormalizeIsolationMode coerces unknown values to IsolationAuto and maps the
// retired directory-lock mode to shared.
func NormalizeIsolationMode(m IsolationMode) IsolationMode {
	switch m {
	case IsolationWorktree, IsolationShared:
		return m
	case "lease":
		return IsolationShared
	default:
		return IsolationAuto
	}
}

// ChannelKind distinguishes group collaboration channels from 1v1 bot DMs.
type ChannelKind string

const (
	ChannelGroup ChannelKind = "group"
	ChannelDM    ChannelKind = "dm"
)

// NormalizeChannelKind coerces empty or unknown kinds to ChannelGroup.
func NormalizeChannelKind(k ChannelKind) ChannelKind {
	switch k {
	case ChannelDM:
		return ChannelDM
	default:
		return ChannelGroup
	}
}

// Channel is one project-scoped collaboration team or a 1v1 bot DM. It owns
// the shared ACP member roster and hosts multiple isolated Topics.
type Channel struct {
	Collaboration Collaboration `json:"collaboration"`
	ID            string        `json:"id"`
	Kind          ChannelKind   `json:"kind,omitempty"`
	DMProfileID   string        `json:"dm_profile_id,omitempty"`
	Avatar        string        `json:"avatar,omitempty"`
	Pinned        bool          `json:"pinned,omitempty"`
	// HiddenInAll keeps a DM or group row out of the "All" list until a new
	// message arrives in its main conversation.
	HiddenInAll    bool          `json:"hidden_in_all,omitempty"`
	ProjectKey     string        `json:"project_key"`
	Name           string        `json:"name"`
	Description    string        `json:"description,omitempty"`
	LeadMemberID   string        `json:"lead_member_id,omitempty"`
	MaxAutoHops    int           `json:"max_auto_hops"`
	IsolationMode  IsolationMode `json:"isolation_mode,omitempty"`
	Members        []Member      `json:"members,omitempty"`
	KnowledgeCount int           `json:"-"` // Includes superseded entries shown in the channel dock.
	ArchiveCount   int           `json:"archive_count,omitempty"`
	// Policies are the channel's hard prohibitions per machine. They outrank a
	// member's persona, memory, auto-approve and model judgement.
	Policies         []policy.Rule     `json:"policies,omitempty"`
	Topics           []Topic           `json:"topics,omitempty"`
	ExternalBindings []ExternalBinding `json:"external_bindings,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

// ThreadSummary summarizes replies inside a message-anchored topic thread.
type ThreadSummary struct {
	TopicID      string    `json:"topic_id"`
	ParentMsgID  int64     `json:"parent_msg_id"`
	Title        string    `json:"title"`
	ReplyCount   int       `json:"reply_count"`
	Participants []string  `json:"participants,omitempty"`
	LastReplyAt  time.Time `json:"last_reply_at"`
}

// ChannelPreview holds the latest non-system message summary for a sidebar row.
type ChannelPreview struct {
	ChannelID  string    `json:"channel_id"`
	Text       string    `json:"text"`
	SenderName string    `json:"sender_name"`
	CreatedAt  time.Time `json:"created_at"`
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
	IsMain      bool        `json:"is_main,omitempty"`
	ParentMsgID int64       `json:"parent_msg_id,omitempty"`
	Description string      `json:"description,omitempty"`
	// DoneMeans is what "finished" means, in the owner's words. A topic without
	// it never ends, it is only forgotten.
	DoneMeans string `json:"done_means,omitempty"`
	// VerifyCommand is the check that decides it, run on VerifyRemote rather than
	// reported by the member that did the work: a machine's verdict, not an
	// agent's own account of itself.
	VerifyCommand    string            `json:"verify_command,omitempty"`
	VerifyRemote     string            `json:"verify_remote,omitempty"`
	VerifyWorkDir    string            `json:"verify_workdir,omitempty"`
	Verify           Verify            `json:"verify"`
	IsolationMode    IsolationMode     `json:"isolation_mode,omitempty"`
	ExecMode         string            `json:"exec_mode,omitempty"` // Only "read_only" enables the topic restriction.
	NextHint         string            `json:"next_hint,omitempty"`
	WorkDirOverrides map[string]string `json:"workdir_overrides,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

// EffectiveWorkDir returns the topic-specific directory override for m, or m's
// default WorkDir when no override is configured.
func (t Topic) EffectiveWorkDir(m Member) string {
	if t.WorkDirOverrides != nil {
		if dir := strings.TrimSpace(t.WorkDirOverrides[m.ID]); dir != "" {
			return dir
		}
	}
	return strings.TrimSpace(m.WorkDir)
}

// TopicWorktree tracks a git worktree provisioned for one (topic, member).
type TopicWorktree struct {
	TopicID      string    `json:"topic_id"`
	MemberID     string    `json:"member_id"`
	Remote       string    `json:"remote,omitempty"`
	BaseDir      string    `json:"base_dir,omitempty"`
	RepoRoot     string    `json:"repo_root"`
	WorktreePath string    `json:"worktree_path"`
	Branch       string    `json:"branch"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
}

// VerifyState is the last machine verdict on a topic.
type VerifyState string

const (
	VerifyNone    VerifyState = ""
	VerifyRunning VerifyState = "running"
	VerifyPass    VerifyState = "pass"
	VerifyFail    VerifyState = "fail"
	VerifyError   VerifyState = "error" // the check itself could not run
)

// Verify is one run of a topic's acceptance check.
type Verify struct {
	State    VerifyState `json:"state,omitempty"`
	ExitCode int         `json:"exit_code,omitempty"`
	Output   string      `json:"output,omitempty"`
	Remote   string      `json:"remote,omitempty"`
	Command  string      `json:"command,omitempty"`
	At       time.Time   `json:"at,omitempty"`
}

// HasVerify reports whether the topic can be checked by a machine.
func (t Topic) HasVerify() bool {
	return strings.TrimSpace(t.VerifyCommand) != ""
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

// IsDM reports whether c is a 1v1 direct-message conversation with one bot.
func (c Channel) IsDM() bool {
	return NormalizeChannelKind(c.Kind) == ChannelDM
}

// DMMember returns the single bot participant for a DM channel.
func (c Channel) DMMember() (Member, bool) {
	if c.LeadMemberID != "" {
		if m, ok := c.MemberByID(c.LeadMemberID); ok && m.Enabled {
			return m, true
		}
	}
	for _, m := range c.Members {
		if m.Enabled {
			return m, true
		}
	}
	if len(c.Members) > 0 {
		return c.Members[0], true
	}
	return Member{}, false
}

// syncDMName keeps a DM's cached title in step with its bot's resolved label:
// a profile rename must show in the conversation list and pinned grid at once.
func (c *Channel) syncDMName() {
	if !c.IsDM() {
		return
	}
	if m, ok := c.DMMember(); ok {
		if name := m.Label(); name != "" {
			c.Name = name
		}
	}
}

// MainTopic returns the channel's main feed topic. For legacy channels created
// before is_main existed, it falls back to the "默认对话" topic or the oldest
// open general topic.
func (c Channel) MainTopic() (Topic, bool) {
	for _, t := range c.Topics {
		if t.IsMain {
			return t, true
		}
	}
	for _, t := range c.Topics {
		if t.ParentMsgID == 0 && t.Title == "默认对话" {
			return t, true
		}
	}
	var fallback Topic
	var found bool
	for _, t := range c.Topics {
		if t.ParentMsgID == 0 && t.Status == TopicOpen && t.Kind == TopicGeneral {
			if !found || t.CreatedAt.Before(fallback.CreatedAt) {
				fallback = t
				found = true
			}
		}
	}
	if found {
		return fallback, true
	}
	return Topic{}, false
}

// NonMainTopics returns all standalone or message-anchored topics excluding the
// channel's main feed topic.
func (c Channel) NonMainTopics() []Topic {
	main, hasMain := c.MainTopic()
	var out []Topic
	for _, t := range c.Topics {
		if hasMain && t.ID == main.ID {
			continue
		}
		if t.IsMain {
			continue
		}
		out = append(out, t)
	}
	return out
}

// ThreadForMessage returns the topic anchored to parentMsgID, if any.
func (c Channel) ThreadForMessage(parentMsgID int64) (Topic, bool) {
	if parentMsgID <= 0 {
		return Topic{}, false
	}
	for _, t := range c.Topics {
		if t.ParentMsgID == parentMsgID {
			return t, true
		}
	}
	return Topic{}, false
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
	SkillMode        SkillMode `json:"skill_mode,omitempty"`
	DiscoveredSkills []string  `json:"-"`
	ID               string    `json:"id"`
	ChannelID        string    `json:"channel_id"`
	Handle           string    `json:"handle"`
	DisplayName      string    `json:"display_name,omitempty"`
	Avatar           string    `json:"-"` // Local UI only; never sent to an agent.
	AgentKind        string    `json:"agent_kind"`
	// Model is the agent's own config value for the model this member runs on.
	// Empty leaves the agent's default.
	Model string `json:"model,omitempty"`
	// ThoughtLevel is the agent-advertised reasoning effort value applied after
	// Model. Empty leaves the agent's default.
	ThoughtLevel string `json:"thought_level,omitempty"`
	// PermissionMode is the agent-advertised mode ID, scoped to this member.
	PermissionMode string `json:"permission_mode,omitempty"`
	// Kind separates a member that executes on a machine from one that only
	// judges. "Which model for design?" is a question about judgement, not about
	// a machine, so it needs a member that owns no toolchain at all.
	Kind MemberKind `json:"kind,omitempty"`
	// RoleKind is the trade this member practises; it supplies a default model.
	RoleKind RoleKind `json:"role_kind,omitempty"`
	Remote   string   `json:"remote,omitempty"`
	WorkDir  string   `json:"work_dir"`
	Role     string   `json:"role,omitempty"`
	Persona  string   `json:"persona,omitempty"`
	Skills   []string `json:"skills,omitempty"`
	// SkillNotes carries each skill's own "use when…" line, filled by the app
	// from what the member's machine reported. json:"-" keeps a runtime fact out
	// of anything persisted or sent: the store writes named columns only.
	SkillNotes       map[string]string `json:"-"`
	ProfileID        string            `json:"profile_id,omitempty"`
	ProfileOverrides map[string]bool   `json:"profile_overrides,omitempty"`
	AutoApprove      bool              `json:"auto_approve,omitempty"`
	CompactPercent   int               `json:"compact_percent,omitempty"` // Zero disables automatic compaction.
	BillionContext   bool              `json:"billion_context,omitempty"` // Manages context via billion-context proxy.
	Enabled          bool              `json:"enabled"`
	SessionID        string            `json:"session_id,omitempty"`
	ConfigVersion    int               `json:"config_version"`
	LastSeenMsgID    int64             `json:"last_seen_msg_id"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

// NormalizeCompactPercent clamps invalid auto-compact thresholds to zero (off).
func NormalizeCompactPercent(v int) int {
	if v <= 0 || v >= 100 {
		return 0
	}
	return v
}

// Label returns the human-facing name for UI headers and timeline chips.
func (m Member) Label() string {
	if s := strings.TrimSpace(m.DisplayName); s != "" {
		return s
	}
	return strings.TrimSpace(m.Handle)
}

// EndpointChanged reports whether updating m to next requires recreating the
// backing ACP session (agent binary, host, working directory, or context proxy changed).
func (m Member) EndpointChanged(next Member) bool {
	return m.AgentKind != next.AgentKind ||
		strings.TrimSpace(m.Remote) != strings.TrimSpace(next.Remote) ||
		strings.TrimSpace(m.WorkDir) != strings.TrimSpace(next.WorkDir) ||
		m.BillionContext != next.BillionContext
}

// ToolSummary records a compact ACP-aligned view of one tool call executed
// during a member turn.
type ToolSummary struct {
	SavedTokens int64  `json:"saved_tokens,omitempty"`
	CallID      string `json:"call_id,omitempty"`
	Name        string `json:"name"`
	Kind        string `json:"kind,omitempty"`
	Status      string `json:"status,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Command     string `json:"command,omitempty"`
	Output      string `json:"output,omitempty"`
	PhaseIdx    int    `json:"phase_idx,omitempty"`
	Phase       string `json:"phase,omitempty"`
	StartedMs   int64  `json:"started_ms,omitempty"`
	EndedMs     int64  `json:"ended_ms,omitempty"`
}

// Message is one timeline entry inside a channel topic.
type Message struct {
	failureTask  string // Runtime-only failure feedback to the dispatching member.
	cronRun      *cronRun
	Context      *acp.TurnContext `json:"context,omitempty"`
	quotaHandoff *quotaHandoff    // Runtime-only handoff context; persisted by the receiving WorkTurn.
	// TriggerID links a reply to the exact message that started the turn.
	TriggerID    int64         `json:"trigger_id,omitempty"`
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
	Images       []acp.Image   `json:"images,omitempty"`
	Status       MessageStatus `json:"status"`
	Error        string        `json:"error,omitempty"`
	Hop          int           `json:"hop,omitempty"`
	TurnGroup    string        `json:"-"`
	DispatchMode string        `json:"dispatch_mode,omitempty"`
	WorkAction   string        `json:"work_action,omitempty"`
	DurationMs   int64         `json:"duration_ms,omitempty"`
	HasRequests  bool          `json:"has_requests,omitempty"`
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
	Images     []acp.Image
	Members    []string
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

// GenerateHandle returns a short, ASCII-only immutable member or profile handle.
func GenerateHandle() string {
	var buf [3]byte
	_, _ = rand.Read(buf[:])
	return "bot-" + hex.EncodeToString(buf[:])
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
