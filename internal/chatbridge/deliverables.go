package chatbridge

import (
	"context"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"net/http"
	"strconv"
)

type mobileMilestoneRequest struct {
	GroupID   string   `json:"group_id"`
	TopicID   string   `json:"topic_id"`
	Title     string   `json:"title"`
	Summary   string   `json:"summary"`
	ResultIDs []string `json:"result_ids"`
}
type deliverablesBackend interface {
	deliverablesCall(context.Context, string, map[string]any, any) error
}

func (b *IPCBackend) deliverablesCall(ctx context.Context, method string, p map[string]any, out any) error {
	return b.call(ctx, method, p, out)
}
func (s *Server) handleDeliverables(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, e := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.deliverables"))
	if e != nil || !validID(q["group_id"]) || (q["topic_id"] != "" && !validID(q["topic_id"])) {
		writeError(w, 400, "invalid deliverable scope")
		return
	}
	before, limit := int64(0), int64(0)
	if q["before"] != "" {
		before, e = strconv.ParseInt(q["before"], 10, 64)
		if e != nil || before < 0 {
			writeError(w, 400, "invalid before")
			return
		}
	}
	if q["limit"] != "" {
		limit, e = strconv.ParseInt(q["limit"], 10, 32)
		if e != nil || limit < 0 {
			writeError(w, 400, "invalid limit")
			return
		}
	}
	b, ok := s.backend.(deliverablesBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	messageID := int64(0)
	if q["message_id"] != "" {
		messageID, e = strconv.ParseInt(q["message_id"], 10, 64)
		if e != nil || messageID < 0 {
			writeError(w, 400, "invalid message_id")
			return
		}
	}
	if q["view"] != "" && q["view"] != "turns" || q["stage_id"] != "" && q["topic_id"] == "" || len(q["stage_id"]) > 128 {
		writeError(w, 400, "invalid stage scope")
		return
	}
	var out protocol.DeliverableList
	e = b.deliverablesCall(ctx, protocol.MethodChannelsDeliverablesList, map[string]any{"channel_id": q["group_id"], "topic_id": q["topic_id"], "before": before, "before_id": q["before_id"], "limit": limit, "view": q["view"], "stage_id": q["stage_id"], "message_id": messageID}, &out)
	if e != nil {
		writeBackendError(w, e)
		return
	}
	writeBoundedJSON(w, 200, out, maxWorkspaceResponseBytes)
}
func (s *Server) handleDeliverableBlob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, e := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.deliverable.blob"))
	if e != nil || !validID(q["group_id"]) || !validID(q["topic_id"]) || q["deliverable_id"] == "" || q["hash"] == "" {
		writeError(w, 400, "invalid deliverable scope")
		return
	}
	offset, limit := int64(0), int64(0)
	if q["offset"] != "" {
		offset, e = strconv.ParseInt(q["offset"], 10, 32)
		if e != nil || offset < 0 {
			writeError(w, 400, "invalid offset")
			return
		}
	}
	if q["limit"] != "" {
		limit, e = strconv.ParseInt(q["limit"], 10, 32)
		if e != nil || limit < 0 {
			writeError(w, 400, "invalid limit")
			return
		}
	}
	b, ok := s.backend.(deliverablesBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	var out protocol.DeliverableBlob
	e = b.deliverablesCall(ctx, protocol.MethodChannelsDeliverablesBlob, map[string]any{"channel_id": q["group_id"], "topic_id": q["topic_id"], "deliverable_id": q["deliverable_id"], "hash": q["hash"], "offset": offset, "limit": limit}, &out)
	if e != nil {
		writeBackendError(w, e)
		return
	}
	writeBoundedJSON(w, 200, out, maxWorkspaceResponseBytes)
}
func (s *Server) handleDeliverableMilestone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	var p mobileMilestoneRequest
	if !s.decodeJSON(w, r, &p) {
		return
	}
	if !validID(p.GroupID) || !validID(p.TopicID) || p.Title == "" || len(p.ResultIDs) == 0 {
		writeError(w, 400, "invalid milestone")
		return
	}
	b, ok := s.backend.(deliverablesBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	var out protocol.Deliverable
	e := b.deliverablesCall(ctx, protocol.MethodChannelsDeliverablesMilestone, map[string]any{"channel_id": p.GroupID, "topic_id": p.TopicID, "title": p.Title, "summary": p.Summary, "result_ids": p.ResultIDs}, &out)
	if e != nil {
		writeBackendError(w, e)
		return
	}
	writeBoundedJSON(w, 200, out, maxWorkspaceResponseBytes)
}

func (s *Server) handleDeliverableArtifactBlob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	q, e := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.workspace.deliverable.artifact.blob"))
	if e != nil || !validID(q["group_id"]) || !validID(q["topic_id"]) || q["hash"] == "" {
		writeError(w, 400, "invalid artifact scope")
		return
	}
	id, e := strconv.ParseInt(q["id"], 10, 64)
	if e != nil || id <= 0 {
		writeError(w, 400, "invalid id")
		return
	}
	version, e := strconv.ParseInt(q["version"], 10, 32)
	if e != nil || version <= 0 {
		writeError(w, 400, "invalid version")
		return
	}
	offset, limit := int64(0), int64(0)
	if q["offset"] != "" {
		offset, e = strconv.ParseInt(q["offset"], 10, 32)
		if e != nil || offset < 0 {
			writeError(w, 400, "invalid offset")
			return
		}
	}
	if q["limit"] != "" {
		limit, e = strconv.ParseInt(q["limit"], 10, 32)
		if e != nil || limit < 0 {
			writeError(w, 400, "invalid limit")
			return
		}
	}
	b, ok := s.backend.(deliverablesBackend)
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	var out protocol.DeliverableBlob
	e = b.deliverablesCall(ctx, protocol.MethodChannelsDeliverablesArtifactBlob, map[string]any{"channel_id": q["group_id"], "topic_id": q["topic_id"], "id": id, "version": version, "hash": q["hash"], "offset": offset, "limit": limit}, &out)
	if e != nil {
		writeBackendError(w, e)
		return
	}
	writeBoundedJSON(w, 200, out, maxWorkspaceResponseBytes)
}
