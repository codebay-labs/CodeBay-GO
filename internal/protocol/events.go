package protocol

import "encoding/json"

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

	// EventAuthScopeRevoked tells connected clients a paired device's scopes
	// changed, so stale connections must be dropped and re-authorized.
	EventAuthScopeRevoked = "auth.scope_revoked"

	// EventQuotaChanged tells subscribers a host's quota snapshot changed, so
	// quota surfaces refetch the authoritative snapshot over quota.snapshot.
	EventQuotaChanged = "quota.changed"

	// Desktop-local store change notifications. They carry no local layout or
	// paths and are delivered to local IPC callers only; clients refetch the
	// authoritative snapshot over the matching read RPC.
	EventSettingsChanged  = "settings.changed"
	EventProjectsChanged  = "projects.changed"
	EventWorkspaceChanged = "workspace.changed"
	EventTabsChanged      = "tabs.changed"
	EventDiffnotesChanged = "diffnotes.changed"

	// Host router events. They describe SSH links managed by the local daemon
	// and are delivered to local IPC callers only: password challenges never
	// cross the paired-device event stream.
	EventHostStatus       = "host.status"
	EventHostProgress     = "host.progress"
	EventHostAuthRequired = "host.auth.required"
	EventHostAuthFailed   = "host.auth.failed"
	EventHostAuthResolved = "host.auth.resolved"
	EventHostAuthClosed   = "host.auth.closed"
	EventHostLog          = "host.log"

	// Language server events. Diagnostics and server state are desktop-local
	// projections; paired devices do not subscribe to editor sessions.
	EventLSPDiagnostics = "lsp.diagnostics"
	EventLSPStatus      = "lsp.status"
	EventLSPInstall     = "lsp.install"

	// EventVFSStatusChanged reports mounted remote filesystems.
	EventVFSStatusChanged = "vfs.status.changed"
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
	Kinds      []string `json:"kinds,omitempty"`
	InstanceID string   `json:"instance_id,omitempty"`
	SinceSeq   uint64   `json:"since_seq,omitempty"`
}

// SubscribeResult names what the subscription will carry, so a client can assert
// it understood the server, and carries the recovery handshake: when
// ResyncRequired is true the client must discard incremental state and request
// a full snapshot instead of applying a partial event list.
type SubscribeResult struct {
	Kinds          []string          `json:"kinds"`
	InstanceID     string            `json:"instance_id"`
	HeadSeq        uint64            `json:"head_seq"`
	ResyncRequired bool              `json:"resync_required"`
	ResyncReason   string            `json:"resync_reason,omitempty"`
	Events         []json.RawMessage `json:"events,omitempty"`
}

// Resync reasons explain why an incremental event cursor cannot be honoured.
const (
	ResyncInstanceChanged = "instance_changed"
	ResyncBufferOverflow  = "buffer_overflow"
)

// DescribeResult is the capability handshake. A client reads it before deciding
// which panels it can draw; the method list is part of the contract, not an
// implementation detail.
type DescribeResult struct {
	// Protocol is the terminal data-plane protocol version.
	Protocol uint8 `json:"protocol"`
	// ProtocolVersion is the control-plane contract version.
	ProtocolVersion int `json:"protocol_version"`
	// SchemaVersion is the semantic version of the exported DTO/contract schema.
	SchemaVersion string `json:"schema_version"`
	// InstanceID identifies this daemon process generation.
	InstanceID string `json:"instance_id"`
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
	// GrantedScopes is the authoritative scope list resolved for the caller,
	// never a value supplied by the request.
	GrantedScopes []string `json:"granted_scopes"`
	// MaxFrameBytes is the largest single transport frame accepted.
	MaxFrameBytes int `json:"max_frame_bytes"`
	// MinSupportedClient is the oldest client contract version still accepted.
	MinSupportedClient string `json:"min_supported_client"`
}

// EventResyncRequired invalidates a live cursor after a replay gap.
const EventResyncRequired = "resync_required"
