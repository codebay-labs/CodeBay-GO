// Package projectsapi exposes projects.json over the control plane.
package projectsapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers projects.* methods.
type Service struct {
	store     *projects.Store
	index     *indexdb.Store
	broadcast func(kind string, payload any)
}

// New wires the project list; index may be nil in tests that do not own one.
func New(store *projects.Store, index *indexdb.Store) *Service {
	return &Service{store: store, index: index}
}

// SetBroadcast wires the daemon event publisher; nil disables notifications.
func (s *Service) SetBroadcast(fn func(kind string, payload any)) { s.broadcast = fn }

// broadcastChanged tells local clients that one project entry changed. The
// payload names only the id and verb; clients refetch projects.list for state.
func (s *Service) broadcastChanged(id, action string) {
	if s.broadcast != nil {
		s.broadcast(protocol.EventProjectsChanged, map[string]any{"id": id, "action": action})
	}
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
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Path      string   `json:"path"`
	Remote    string   `json:"remote,omitempty"`
	Shared    bool     `json:"shared,omitempty"`
	Mirror    string   `json:"mirror,omitempty"`
	GitRepos  []string `json:"git_repos,omitempty"`
	GroupPath *string  `json:"group_path,omitempty"`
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
		ID:          p.ID,
		Name:        p.Name,
		Path:        p.Path,
		Remote:      p.Remote,
		Shared:      p.Shared,
		LocalMirror: p.Mirror,
		GitRepos:    normalizeGitRepos(p.GitRepos),
		GroupPath:   p.GroupPath,
		CreatedAt:   time.Now().UTC(),
	})
	if err != nil {
		return nil, storeError(err)
	}
	s.broadcastChanged(p.ID, "add")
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
	s.broadcastChanged(p.ID, "remove")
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
	s.broadcastChanged(p.ID, "rename")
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
	s.broadcastChanged(p.ID, "relocate")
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
	s.broadcastChanged(p.ID, "touch")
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
	s.broadcastChanged(p.ID, "setGroupPath")
	return map[string]any{"id": p.ID, "groupPath": p.GroupPath}, nil
}

type setRemoteParams struct {
	ID     string `json:"id"`
	Remote string `json:"remote"`
}

// SetRemote answers projects.setRemote. An empty remote points the project back
// at the local machine.
func (s *Service) SetRemote(_ context.Context, raw json.RawMessage) (any, error) {
	var p setRemoteParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	if err := s.store.SetRemote(p.ID, p.Remote); err != nil {
		return nil, storeError(err)
	}
	s.broadcastChanged(p.ID, "setRemote")
	return map[string]any{"id": p.ID, "remote": p.Remote}, nil
}

type setSharingParams struct {
	ID     string `json:"id"`
	Shared bool   `json:"shared"`
	Mirror string `json:"mirror"`
}

// SetSharing answers projects.setSharing: whether the local mirror folder is
// mounted into a remote project's path, and which folder.
func (s *Service) SetSharing(_ context.Context, raw json.RawMessage) (any, error) {
	var p setSharingParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	if err := s.store.SetSharing(p.ID, p.Shared, p.Mirror); err != nil {
		return nil, storeError(err)
	}
	s.broadcastChanged(p.ID, "setSharing")
	return map[string]any{"id": p.ID, "shared": p.Shared, "mirror": p.Mirror}, nil
}

type setGitReposParams struct {
	ID       string   `json:"id"`
	GitRepos []string `json:"git_repos"`
}

// SetGitRepos answers projects.setGitRepos with the normalized repository list:
// trimmed, de-duplicated and free of empty entries. An empty list restores
// automatic discovery.
func (s *Service) SetGitRepos(_ context.Context, raw json.RawMessage) (any, error) {
	var p setGitReposParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "id is required")
	}
	cleaned := normalizeGitRepos(p.GitRepos)
	if err := s.store.SetGitRepos(p.ID, cleaned); err != nil {
		return nil, storeError(err)
	}
	s.broadcastChanged(p.ID, "setGitRepos")
	return map[string]any{"id": p.ID, "git_repos": cleaned}, nil
}

// normalizeGitRepos trims, drops empty entries, and removes duplicates while
// preserving the caller's order.
func normalizeGitRepos(repos []string) []string {
	cleaned := make([]string, 0, len(repos))
	seen := map[string]bool{}
	for _, repo := range repos {
		repo = strings.TrimSpace(repo)
		if repo == "" || seen[repo] {
			continue
		}
		seen[repo] = true
		cleaned = append(cleaned, repo)
	}
	return cleaned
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
