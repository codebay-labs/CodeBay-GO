package channels

import "github.com/codebay-labs/codebay-go/internal/protocol"

// ChangeKind classifies fine-grained Hub state changes so clients can patch
// streaming text in place or refresh only the affected topic instead of
// reloading the entire channel database on every token chunk.
type ChangeKind string

const (
	ChangeStreamDelta ChangeKind = "stream_delta"
	ChangeMessage     ChangeKind = "message"
	ChangeMemberState ChangeKind = "member_state"
	ChangeWorkspace   ChangeKind = "workspace"
	ChangeMeta        ChangeKind = "meta"
)

// ChangeEvent carries one Hub update to UI views or daemon subscribers.
type ChangeEvent struct {
	Kind      ChangeKind           `json:"kind"`
	Reason    protocol.EventReason `json:"reason,omitempty"`
	ChannelID string               `json:"channel_id,omitempty"`
	TopicID   string               `json:"topic_id,omitempty"`
	MemberID  string               `json:"member_id,omitempty"`
	MessageID int64                `json:"message_id,omitempty"`
	Text      string               `json:"text,omitempty"`
	Tools     []ToolSummary        `json:"tools,omitempty"`
}
