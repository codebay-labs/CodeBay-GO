package protocol

import (
	"reflect"
	"strings"
)

// Cross-platform contract constants. Every client and the daemon negotiate these
// through daemon.describe before using any domain endpoint.
const (
	// ContractSchemaVersion is the semantic version of the exported DTO schema.
	ContractSchemaVersion = "2.0.0"
	// MaxFrameBytes is the largest single transport frame accepted by the daemon.
	MaxFrameBytes = 4 << 20
	// MaxResponseBytes is the largest encoded RPC response payload (including
	// its JSON-RPC envelope) that the daemon will return in a single frame.
	MaxResponseBytes = MaxFrameBytes - 4096
	// MinSupportedClient is the oldest client contract version still accepted.
	MinSupportedClient = "2.0.0"
	// ControlProtocolVersion is the control-plane contract revision.
	ControlProtocolVersion = 2
)

// Public cross-platform DTOs. These types are the only domain shapes allowed to
// cross the wire. Desktop UI-private state (window layout, panel collapse,
// scroll positions, drafts, theme/tab selection) and raw database columns,
// host-absolute paths and credentials must never appear here; contract tests
// enforce an explicit deny list against every exported field and JSON tag.

// ChannelDTO is a chat channel summary.
type ChannelDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind,omitempty"`
	Archived     bool   `json:"archived,omitempty"`
	TopicCount   int    `json:"topic_count,omitempty"`
	MessageCount int    `json:"message_count,omitempty"`
	CreatedAt    int64  `json:"created_at,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

// TopicDTO is a conversation topic inside a channel.
type TopicDTO struct {
	ID           string `json:"id"`
	ChannelID    string `json:"channel_id"`
	Title        string `json:"title"`
	Status       string `json:"status,omitempty"`
	MessageCount int    `json:"message_count,omitempty"`
	CreatedAt    int64  `json:"created_at,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

// MessageDTO is one visible message in a topic.
type MessageDTO struct {
	ID            string   `json:"id"`
	ChannelID     string   `json:"channel_id"`
	TopicID       string   `json:"topic_id"`
	MemberID      string   `json:"member_id,omitempty"`
	Role          string   `json:"role,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	Text          string   `json:"text,omitempty"`
	Seq           uint64   `json:"seq,omitempty"`
	AttachmentIDs []string `json:"attachment_ids,omitempty"`
	CreatedAt     int64    `json:"created_at,omitempty"`
}

// MemberDTO is a channel member.
type MemberDTO struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Role        string   `json:"role,omitempty"`
	Description string   `json:"description,omitempty"`
	Enabled     bool     `json:"enabled"`
	ProfileIDs  []string `json:"profile_ids,omitempty"`
	CreatedAt   int64    `json:"created_at,omitempty"`
	UpdatedAt   int64    `json:"updated_at,omitempty"`
}

// ProfileDTO is a reusable agent profile.
type ProfileDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Model       string `json:"model,omitempty"`
	Enabled     bool   `json:"enabled"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

// RuntimeSummaryDTO is the observable runtime state of one member or topic.
type RuntimeSummaryDTO struct {
	MemberID      string `json:"member_id,omitempty"`
	TopicID       string `json:"topic_id,omitempty"`
	ChannelID     string `json:"channel_id,omitempty"`
	State         string `json:"state,omitempty"`
	Active        bool   `json:"active"`
	QueueDepth    int    `json:"queue_depth,omitempty"`
	CurrentTurnID string `json:"current_turn_id,omitempty"`
	StartedAt     int64  `json:"started_at,omitempty"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
}

// WorkspaceSummaryDTO is a portable workspace summary. Host-absolute paths stay
// on the daemon and are never part of the wire contract.
type WorkspaceSummaryDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Branch      string `json:"branch,omitempty"`
	Dirty       bool   `json:"dirty,omitempty"`
	Worktree    bool   `json:"worktree,omitempty"`
	ChangeCount int    `json:"change_count,omitempty"`
	UpdatedAt   int64  `json:"updated_at,omitempty"`
}

// DevicePermissionsDTO is the granted scope snapshot for one paired device.
type DevicePermissionsDTO struct {
	DeviceID    string   `json:"device_id"`
	Scopes      []string `json:"scopes"`
	ScopeRev    uint64   `json:"scope_rev"`
	Online      bool     `json:"online,omitempty"`
	ConnectedAt int64    `json:"connected_at,omitempty"`
}

// MethodContractDTO is the machine-readable descriptor of one RPC method.
type MethodContractDTO struct {
	Method         string   `json:"method"`
	RequiredScopes []string `json:"required_scopes,omitempty"`
	LocalOnly      bool     `json:"local_only,omitempty"`
	Public         bool     `json:"public,omitempty"`
	Mutating       bool     `json:"mutating,omitempty"`
	Idempotent     bool     `json:"idempotent,omitempty"`
	Declared       bool     `json:"declared"`
}

// ContractField describes one exported DTO field.
type ContractField struct {
	Name      string `json:"name"`
	JSONName  string `json:"json_name"`
	Type      string `json:"type"`
	OmitEmpty bool   `json:"omit_empty,omitempty"`
}

// ContractDTO describes one exported DTO type.
type ContractDTO struct {
	Name   string          `json:"name"`
	Fields []ContractField `json:"fields"`
}

// ContractSchema is the exported, platform-neutral schema skeleton. SDK
// generators can derive typed clients from it without reading daemon internals.
type ContractSchema struct {
	SchemaVersion    string        `json:"schema_version"`
	ProtocolVersion  int           `json:"protocol_version"`
	MaxFrameBytes    int           `json:"max_frame_bytes"`
	ErrorCodes       []string      `json:"error_codes"`
	DTOs             []ContractDTO `json:"dtos"`
	EventEnvelope    ContractDTO   `json:"event_envelope"`
	ResyncReasons    []string      `json:"resync_reasons"`
	AssignableScopes []string      `json:"assignable_scopes"`
	DefaultScopes    []string      `json:"default_scopes"`
}

// ContractDTOs returns the closed whitelist of public DTO types in stable order.
func ContractDTOs() []any {
	return []any{
		ChannelDTO{},
		TopicDTO{},
		MessageDTO{},
		MemberDTO{},
		ProfileDTO{},
		RuntimeSummaryDTO{},
		WorkspaceSummaryDTO{},
		DevicePermissionsDTO{},
		MethodContractDTO{},
		MessagePageParams{}, SubscribeParams{}, SubscribeResult{}, DescribeResult{},
	}
}

// ExportContractSchema builds the schema skeleton from the DTO whitelist using
// reflection over exported fields and their JSON tags.
func ExportContractSchema() ContractSchema {
	dtos := make([]ContractDTO, 0, len(ContractDTOs()))
	for _, sample := range ContractDTOs() {
		dtos = append(dtos, describeContractType(sample))
	}
	return ContractSchema{
		SchemaVersion:    ContractSchemaVersion,
		ProtocolVersion:  ControlProtocolVersion,
		MaxFrameBytes:    MaxFrameBytes,
		ErrorCodes:       StandardErrorCodes(),
		DTOs:             dtos,
		EventEnvelope:    describeContractType(Event{}),
		ResyncReasons:    []string{ResyncInstanceChanged, ResyncBufferOverflow},
		AssignableScopes: AllMobileScopes(),
		DefaultScopes:    DefaultMobileScopes(),
	}
}

func describeContractType(sample any) ContractDTO {
	t := reflect.TypeOf(sample)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	out := ContractDTO{Name: t.Name(), Fields: make([]ContractField, 0, t.NumField())}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		parts := strings.Split(tag, ",")
		name := parts[0]
		if name == "" {
			name = f.Name
		}
		omit := false
		for _, opt := range parts[1:] {
			if opt == "omitempty" {
				omit = true
			}
		}
		out.Fields = append(out.Fields, ContractField{
			Name:      f.Name,
			JSONName:  name,
			Type:      f.Type.String(),
			OmitEmpty: omit,
		})
	}
	return out
}

// MessagePageParams describes directional, byte-bounded message pagination.
type MessagePageParams struct {
	View     string `json:"view,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
	TopicID  string `json:"topic_id"`
	Anchor   int64  `json:"anchor,omitempty"`
	Mobile   bool   `json:"mobile,omitempty"`
	Part     string `json:"part,omitempty"`
	Forward  bool   `json:"forward,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}
