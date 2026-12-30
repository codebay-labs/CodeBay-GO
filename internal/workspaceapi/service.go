// Package workspaceapi exposes workspace-state.json over the control plane.
//
// Workspace states hold desktop-private layout: open files, pane widths, and
// the diff the window was showing. The daemon is the single writer, and every
// workspace.* method is local-only so paired devices never observe them.
package workspaceapi

import (
	"context"
	"encoding/json"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// Service answers workspace.* methods.
type Service struct {
	store     *workspace.Store
	broadcast func(kind string, payload any)
}

// New serves one workspace store.
func New(store *workspace.Store) *Service { return &Service{store: store} }

// SetBroadcast wires the daemon event publisher; nil disables notifications.
func (s *Service) SetBroadcast(fn func(kind string, payload any)) { s.broadcast = fn }

// Get answers workspace.get with every project's saved workspace state.
func (s *Service) Get(context.Context, json.RawMessage) (any, error) {
	states, err := s.store.Load()
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	return map[string]any{"workspace": states}, nil
}

type saveParams struct {
	Workspace *workspace.States `json:"workspace"`
}

// Save answers workspace.save: it replaces the whole state map and notifies
// local clients to refetch workspace.get.
func (s *Service) Save(_ context.Context, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	var p saveParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.Workspace == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "workspace is required")
	}
	states := *p.Workspace
	if states == nil {
		states = workspace.States{}
	}
	if err := s.store.Save(states); err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	if s.broadcast != nil {
		s.broadcast(protocol.EventWorkspaceChanged, map[string]any{})
	}
	return map[string]any{"saved": true, "count": len(states)}, nil
}
