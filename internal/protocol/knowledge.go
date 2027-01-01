package protocol

import "time"

// KnowledgeKind categorizes durable channel-scoped knowledge entries.
type KnowledgeKind string

const (
	KnowledgeDecision     KnowledgeKind = "decision"
	KnowledgeArchitecture KnowledgeKind = "architecture"
	KnowledgeFact         KnowledgeKind = "fact"
	KnowledgeConvention   KnowledgeKind = "convention"
)

// NormalizeKnowledgeKind coerces unknown values to KnowledgeFact.
func NormalizeKnowledgeKind(k KnowledgeKind) KnowledgeKind {
	switch k {
	case KnowledgeDecision, KnowledgeArchitecture, KnowledgeFact, KnowledgeConvention:
		return k
	default:
		return KnowledgeFact
	}
}

// Label returns the human-facing name for a knowledge kind.
func (k KnowledgeKind) Label() string {
	switch NormalizeKnowledgeKind(k) {
	case KnowledgeDecision:
		return "决策"
	case KnowledgeArchitecture:
		return "架构"
	case KnowledgeConvention:
		return "约定"
	default:
		return "事实"
	}
}

// KnowledgeStatus indicates whether an item is current or replaced.
type KnowledgeStatus string

const (
	KnowledgeActive     KnowledgeStatus = "active"
	KnowledgeSuperseded KnowledgeStatus = "superseded"
)

// KnowledgeArtifactRef identifies an immutable published source without its bytes.
type KnowledgeArtifactRef struct {
	TopicID        string `json:"topic_id"`
	ID             int64  `json:"id"`
	MessageID      int64  `json:"message_id"`
	Version        int    `json:"version"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Mime           string `json:"mime"`
	Digest         string `json:"digest"`
	Size           int    `json:"size"`
	SourceOnly     bool   `json:"source_only"`
	SourceNode     int    `json:"source_node"`
	LocalAvailable bool   `json:"local_available"`
}

// KnowledgeItem is one durable note shared across every topic in a channel.
type KnowledgeItem struct {
	ID               string                `json:"id"`
	ChannelID        string                `json:"channel_id"`
	TopicID          string                `json:"topic_id,omitempty"`
	SourceMsgID      int64                 `json:"source_msg_id,omitempty"`
	Kind             KnowledgeKind         `json:"kind"`
	Title            string                `json:"title"`
	Content          string                `json:"content"`
	Status           KnowledgeStatus       `json:"status"`
	Pinned           bool                  `json:"pinned,omitempty"`
	CreatedBy        string                `json:"created_by,omitempty"`
	SupersededBy     string                `json:"superseded_by,omitempty"`
	CreatedAt        time.Time             `json:"created_at"`
	UpdatedAt        time.Time             `json:"updated_at"`
	Automatic        bool                  `json:"automatic,omitempty"`
	Artifact         *KnowledgeArtifactRef `json:"artifact,omitempty"`
	StageID          string                `json:"stage_id,omitempty"`
	RequestMessageID int64                 `json:"request_message_id,omitempty"`
	SourceTopicTitle string                `json:"source_topic_title,omitempty"`
	SourceAvailable  bool                  `json:"source_available,omitempty"`
	ContentTruncated bool                  `json:"content_truncated,omitempty"`
}
