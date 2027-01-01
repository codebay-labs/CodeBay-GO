package channelsapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type deliverableListParams struct {
	ChannelID string `json:"channel_id"`
	TopicID   string `json:"topic_id"`
	Before    int64  `json:"before"`
	BeforeID  string `json:"before_id"`
	Limit     int    `json:"limit"`
	View      string `json:"view"`
	StageID   string `json:"stage_id"`
	MessageID int64  `json:"message_id"`
}
type deliverableBlobParams struct {
	ChannelID     string `json:"channel_id"`
	TopicID       string `json:"topic_id"`
	DeliverableID string `json:"deliverable_id"`
	Hash          string `json:"hash"`
	Offset        int    `json:"offset"`
	Limit         int    `json:"limit"`
}
type deliverableMilestoneParams struct {
	ChannelID string   `json:"channel_id"`
	TopicID   string   `json:"topic_id"`
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	ResultIDs []string `json:"result_ids"`
}

func deliverableError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Errorf(protocol.CodeNotFound, "deliverable scope or result not found")
	}
	if errors.Is(err, channels.ErrDeliverableSourceOnly) {
		return protocol.Errorf(protocol.CodeHostUnavailable, "deliverable source node required")
	}
	if errors.Is(err, channels.ErrDeliverablePartial) {
		return protocol.Errorf(protocol.CodeHostUnavailable, "deliverable content not yet available on this node")
	}
	return err
}
func (s *Service) deliverables(ctx context.Context, raw json.RawMessage) (any, error) {
	var p deliverableListParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ChannelID == "" || p.Before < 0 || p.Limit < 0 || p.MessageID < 0 || (p.View != "" && p.View != "turns") || (p.StageID != "" && p.TopicID == "") || len(p.StageID) > 128 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid deliverable list scope")
	}
	out, err := s.store.ListDeliverables(p.ChannelID, p.TopicID, p.Before, p.BeforeID, p.Limit, p.View, p.StageID, p.MessageID)
	return out, deliverableError(err)
}
func (s *Service) deliverableBlob(ctx context.Context, raw json.RawMessage) (any, error) {
	var p deliverableBlobParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ChannelID == "" || p.TopicID == "" || p.DeliverableID == "" || p.Offset < 0 || p.Limit < 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid deliverable blob scope")
	}
	out, err := s.store.ReadDeliverableBlob(p.ChannelID, p.TopicID, p.DeliverableID, p.Hash, p.Offset, p.Limit)
	return out, deliverableError(err)
}
func (s *Service) deliverableMilestone(ctx context.Context, raw json.RawMessage) (any, error) {
	var p deliverableMilestoneParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := s.requireMeshTarget(p.ChannelID, p.TopicID, ""); err != nil {
		return nil, err
	}
	out, err := s.store.CreateDeliverableMilestone(p.ChannelID, p.TopicID, p.Title, p.Summary, p.ResultIDs)
	return out, deliverableError(err)
}

func (s *Service) deliverableArtifactBlob(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ChannelID string `json:"channel_id"`
		TopicID   string `json:"topic_id"`
		ID        int64  `json:"id"`
		Version   int    `json:"version"`
		Hash      string `json:"hash"`
		Offset    int    `json:"offset"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ChannelID == "" || p.TopicID == "" || p.ID <= 0 || p.Version <= 0 || p.Offset < 0 || p.Limit < 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid artifact version scope")
	}
	out, err := s.store.ReadArtifactChunk(p.ChannelID, p.TopicID, p.ID, p.Version, p.Hash, p.Offset, p.Limit)
	return out, deliverableError(err)
}
