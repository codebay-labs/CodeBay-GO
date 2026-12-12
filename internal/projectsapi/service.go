// Package projectsapi exposes projects.json over the control plane.
package projectsapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers projects.* methods.
type Service struct {
	store *projects.Store
	index *indexdb.Store
}

// New wires the project list; index may be nil in tests that do not own one.
func New(store *projects.Store, index *indexdb.Store) *Service {
	return &Service{store: store, index: index}
}

// List answers projects.list in the user's order.
func (s *Service) List(context.Context, json.RawMessage) (any, error) {
	list, err := s.store.Load()
	if err != nil {
		return nil, storeError(err)
	}
	return map[string]any{"projects": list, "count": len(list)}, nil
}

type addParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
}

// Add answers projects.add. A duplicate id is a no-op, not an error.
func (s *Service) Add(_ context.Context, raw json.RawMessage) (any, error) {
	var p addParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id and path are required")
	}
	if p.Name == "" {
		p.Name = p.Path
	}
	// A project added now was created now; the field is not optional in Swift, and
	// a zero time would render as year 1 in a client that shows it.
	err := s.store.Add(projects.Project{
		ID: p.ID, Name: p.Name, Path: p.Path, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		return nil, storeError(err)
	}
	return map[string]any{"added": p.ID}, nil
}

type removeParams struct {
	ID string `json:"id"`
}

// Remove answers projects.remove. Removing an unknown id is a no-op.
func (s *Service) Remove(_ context.Context, raw json.RawMessage) (any, error) {
	var p removeParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	if err := s.store.Remove(p.ID); err != nil {
		return nil, storeError(err)
	}
	// The removed project's rows go with it: leaving them would list history for a
	// project the user can no longer open.
	if s.index != nil {
		if err := s.index.DeleteProject(context.Background(), p.ID); err != nil {
			return nil, storeError(err)
		}
	}
	return map[string]any{"removed": p.ID}, nil
}

type renameParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Rename answers projects.rename.
func (s *Service) Rename(_ context.Context, raw json.RawMessage) (any, error) {
	var p renameParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" || p.Name == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id and name are required")
	}
	if err := s.store.Rename(p.ID, p.Name); err != nil {
		return nil, storeError(err)
	}
	return map[string]any{"renamed": p.ID}, nil
}

type relocateParams struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

// Relocate answers projects.relocate; the bookmark is dropped because it named
// the old directory.
func (s *Service) Relocate(_ context.Context, raw json.RawMessage) (any, error) {
	var p relocateParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id and path are required")
	}
	if err := s.store.Relocate(p.ID, p.Path); err != nil {
		return nil, storeError(err)
	}
	// Conversations belong to the project's current directory, not the old one.
	if s.index != nil {
		if err := s.index.DeleteProject(context.Background(), p.ID); err != nil {
			return nil, storeError(err)
		}
	}
	return map[string]any{"relocated": p.ID}, nil
}

type touchParams struct {
	ID string `json:"id"`
	// At is RFC 3339; empty uses the server's clock.
	At string `json:"at,omitempty"`
}

// Touch answers projects.touch, which orders the recent list.
func (s *Service) Touch(_ context.Context, raw json.RawMessage) (any, error) {
	var p touchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	at := time.Now().UTC()
	if p.At != "" {
		parsed, err := time.Parse(time.RFC3339, p.At)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "at must be RFC 3339")
		}
		at = parsed.UTC()
	}
	if err := s.store.Touch(p.ID, at); err != nil {
		return nil, storeError(err)
	}
	return map[string]any{"touched": p.ID, "at": at.Format(time.RFC3339)}, nil
}

type groupParams struct {
	ID        string `json:"id"`
	GroupPath string `json:"group_path"`
}

// SetGroupPath answers projects.setGroupPath: the workspace folder a project was
// discovered under.
func (s *Service) SetGroupPath(_ context.Context, raw json.RawMessage) (any, error) {
	var p groupParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" || p.GroupPath == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id and group_path are required")
	}
	if err := s.store.SetGroupPath(p.ID, p.GroupPath); err != nil {
		return nil, storeError(err)
	}
	return map[string]any{"id": p.ID, "groupPath": p.GroupPath}, nil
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

func storeError(err error) error {
	if errors.Is(err, projects.ErrNotFound) {
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	}
	return err
}
