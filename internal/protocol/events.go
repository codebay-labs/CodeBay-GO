package protocol

// Event types pushed to subscribed clients. They are the control-plane mirror of
// the data-plane TITLE/ATTENTION/EXIT frames: a client that only draws a list
// does not have to attach to a PTY to learn who is waiting.
const (
	EventSessionCreated   = "session.created"
	EventSessionTitle     = "session.title"
	EventSessionAttention = "session.attention"
	EventSessionExit      = "session.exit"

	// One ACP agent session. Every one names the tab it belongs to, so a
	// window showing another tab can ignore it without a subscription each.
	EventAgentEntry    = "agent.entry"
	EventAgentAppend   = "agent.append"
	EventAgentSnapshot = "agent.snapshot"
	EventAgentStatus   = "agent.status"
	EventAgentRequest  = "agent.request"
	EventAgentExit     = "agent.exit"
	EventAgentMeta     = "agent.meta"
	EventAgentChanges  = "agent.changes"
	EventAgentQueue    = "agent.queue"
	EventAgentElicit   = "agent.elicit"
	EventAgentStderr   = "agent.stderr"
	// EventAgentPolicy reports a tool call a channel prohibition refused, so the
	// conversation can say why and name who should do the work instead.
	EventAgentPolicy = "agent.policy"

	// Channel collaboration events broadcast by the local daemon Hub.
	EventChannelEvent       = "channel.event"
	EventChannelApproval    = "channel.approval"
	EventChannelInputClosed = "channel.input_closed"
	EventChannelPolicy      = "channel.policy"

	// Scheduled cron job lifecycle events broadcast by the local daemon.
	EventCronRun     = "cron.run"
	EventCronChanged = "cron.changed"
)

// EventReason distinguishes genuine turn transitions from state resets,
// reconnect syncs, rewinds, and interrupted-turn recovery so downstream
// consumers never fire completion side effects on non-completion broadcasts.
type EventReason string

const (
	ReasonTurnComplete       EventReason = "turn_complete"
	ReasonTurnFailed         EventReason = "turn_failed"
	ReasonTurnCancelled      EventReason = "turn_cancelled"
	ReasonReset              EventReason = "reset"
	ReasonReconnectSync      EventReason = "reconnect_sync"
	ReasonRewind             EventReason = "rewind"
	ReasonRecoverInterrupted EventReason = "recover_interrupted"
	ReasonUserAction         EventReason = "user_action"
)

// IsTurnTransition reports whether reason represents a real turn ending
// (completed or failed) rather than a reset/sync/cancel broadcast.
func IsTurnTransition(reason EventReason) bool {
	return reason == ReasonTurnComplete || reason == ReasonTurnFailed
}

// IsStateSync reports whether reason represents a state synchronization,
// reset, rewind, or crash-recovery event that must not trigger completion
// notifications, auto-compaction, or follow-up side effects.
func IsStateSync(reason EventReason) bool {
	switch reason {
	case ReasonReset, ReasonReconnectSync, ReasonRewind, ReasonRecoverInterrupted:
		return true
	}
	return false
}

// SubscribeParams is the body of events.subscribe. An empty Kinds list means
// every event: a browser client has no reason to enumerate them.
type SubscribeParams struct {
	Kinds []string `json:"kinds,omitempty"`
}

// SubscribeResult names what the subscription will carry, so a client can assert
// it understood the server.
type SubscribeResult struct {
	Kinds []string `json:"kinds"`
}

// DescribeResult is the capability handshake. A client reads it before deciding
// which panels it can draw; the method list is part of the contract, not an
// implementation detail.
type DescribeResult struct {
	// Protocol is the terminal data-plane protocol version.
	Protocol uint8 `json:"protocol"`
	// Capabilities are coarse features: "rpc", "events", "terminal.data".
	Capabilities []string `json:"capabilities"`
	// Methods are every control-plane method this daemon answers.
	Methods []string `json:"methods"`
	// Events are every event type a client may subscribe to.
	Events []string `json:"events"`
	// Build is the sha256 of the daemon's own binary, so a client can spot a
	// running daemon older than the binary installed on disk.
	Build string `json:"build,omitempty"`
	// Version is the daemon's semantic version from mygo.json (e.g. "2.6.11").
	Version string `json:"version,omitempty"`
	// PID is the OS process ID of the running daemon.
	PID int `json:"pid,omitempty"`
	// StartedAt is the Unix timestamp (seconds) when the daemon started.
	StartedAt int64 `json:"started_at,omitempty"`
}
