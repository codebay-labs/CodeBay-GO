// Package tabsapi exposes terminal-tabs.json over the control plane.
package tabsapi

import (
	"context"
	"encoding/json"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/tabs"
)

// Service answers tabs.* methods.
type Service struct {
	store     *tabs.Store
	broadcast func(kind string, payload any)
}

func New(store *tabs.Store) *Service { return &Service{store: store} }

// SetBroadcast wires the daemon event publisher; nil disables notifications.
func (s *Service) SetBroadcast(fn func(kind string, payload any)) { s.broadcast = fn }

// broadcastChanged tells local clients to refetch tabs.list.
func (s *Service) broadcastChanged() {
	if s.broadcast != nil {
		s.broadcast(protocol.EventTabsChanged, map[string]any{})
	}
}

// List answers tabs.list.
func (s *Service) List(context.Context, json.RawMessage) (any, error) {
	strips, err := s.store.Load()
	if err != nil {
		return nil, err
	}
	return map[string]any{"workspaces": strips, "count": len(strips)}, nil
}

type saveParams struct {
	Workspace string     `json:"workspace"`
	Tabs      []tabs.Tab `json:"tabs"`
}

// Save answers tabs.save: it replaces one workspace's strip.
func (s *Service) Save(_ context.Context, raw json.RawMessage) (any, error) {
	var p saveParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Workspace == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "workspace is required")
	}
	if err := s.store.Replace(p.Workspace, p.Tabs); err != nil {
		return nil, err
	}
	s.broadcastChanged()
	return map[string]any{"saved": p.Workspace, "count": len(p.Tabs)}, nil
}

type reorderParams struct {
	IDs []string `json:"ids"`
}

// Reorder answers tabs.reorder, the global strip order.
func (s *Service) Reorder(_ context.Context, raw json.RawMessage) (any, error) {
	var p reorderParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if len(p.IDs) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "ids are required")
	}
	if err := s.store.Reorder(p.IDs); err != nil {
		return nil, err
	}
	s.broadcastChanged()
	return map[string]any{"count": len(p.IDs)}, nil
}

type removeWorkspaceParams struct {
	Workspace string `json:"workspace"`
}

// RemoveWorkspace answers tabs.removeWorkspace for a removed worktree.
func (s *Service) RemoveWorkspace(_ context.Context, raw json.RawMessage) (any, error) {
	var p removeWorkspaceParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Workspace == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "workspace is required")
	}
	if err := s.store.RemoveWorkspace(p.Workspace); err != nil {
		return nil, err
	}
	s.broadcastChanged()
	return map[string]any{"removed": p.Workspace}, nil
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
