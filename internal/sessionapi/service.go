// Package sessionapi exposes the session index over the control plane. It holds
// no state of its own: the index database is the only source of truth.
package sessionapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers sessions.* methods.
type Service struct {
	store *indexdb.Store
}

func New(store *indexdb.Store) *Service { return &Service{store: store} }

type listParams struct {
	ProjectID string   `json:"project_id"`
	Agents    []string `json:"agents,omitempty"`
	Limit     int      `json:"limit,omitempty"`
}

type searchParams struct {
	Query  string   `json:"query"`
	Agents []string `json:"agents,omitempty"`
	Limit  int      `json:"limit,omitempty"`
}

// sessionsResult is the envelope clients decode. A count lets a client show
// "N sessions" without walking the array again.
type sessionsResult struct {
	Sessions []agentsession.AgentSession `json:"sessions"`
	Count    int                         `json:"count"`
}

// List answers sessions.list.
func (s *Service) List(ctx context.Context, raw json.RawMessage) (any, error) {
	var p listParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ProjectID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "project_id is required")
	}
	rows, err := s.store.Load(ctx, p.ProjectID, p.Agents, p.Limit)
	if err != nil {
		return nil, storeError(err)
	}
	return sessionsResult{Sessions: rows, Count: len(rows)}, nil
}

// Search answers sessions.search.
func (s *Service) Search(ctx context.Context, raw json.RawMessage) (any, error) {
	var p searchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Query) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "query is required")
	}
	rows, err := s.store.Search(ctx, p.Query, p.Agents, p.Limit)
	if err != nil {
		return nil, storeError(err)
	}
	return sessionsResult{Sessions: rows, Count: len(rows)}, nil
}

// Status answers index.status: which process owns the index, and where it is.
func (s *Service) Status(ctx context.Context, _ json.RawMessage) (any, error) {
	marker, err := s.store.WriterMarker(ctx)
	if err != nil {
		return nil, storeError(err)
	}
	return map[string]any{"path": s.store.Path(), "writer": marker}, nil
}

type archiveParams struct {
	StableIdentity string `json:"stable_identity"`
	ProjectID      string `json:"project_id"`
	ID             string `json:"id"`
}

// Archive answers sessions.archive: the row moves out of the live table, and a
// later scan cannot bring it back.
func (s *Service) Archive(ctx context.Context, raw json.RawMessage) (any, error) {
	var p archiveParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ProjectID == "" || p.ID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "project_id and id are required")
	}
	sessions, err := s.store.Load(ctx, p.ProjectID, nil, 0)
	if err != nil {
		return nil, storeError(err)
	}
	for _, session := range sessions {
		if session.ID != p.ID {
			continue
		}
		if err := s.store.Archive(ctx, session, time.Now().UTC()); err != nil {
			return nil, storeError(err)
		}
		return map[string]any{"archived": session.ID}, nil
	}
	return nil, protocol.Errorf(protocol.CodeInvalidParams,
		"no session %q in project %q", p.ID, p.ProjectID)
}

func decode(raw json.RawMessage, into any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

// storeError maps the one condition a client can act on (a writer holding the
// database) to busy; everything else is this process's problem.
func storeError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return protocol.Errorf(protocol.CodeTimeout, "index %v", err)
	}
	if strings.Contains(err.Error(), "database is locked") {
		return protocol.Errorf(protocol.CodeBusy, "session index is busy")
	}
	return err
}
