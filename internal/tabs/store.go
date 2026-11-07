// Package tabs owns terminal-tabs.json: the per-workspace tab strips shared by
// every client. It is the single writer of that file.
package tabs

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Tab mirrors CodeBayCore.TerminalTab's JSON. Title is not stored: it is derived
// from number by whichever client renders it.
type Tab struct {
	ID            string  `json:"id"`
	ProjectID     string  `json:"projectID"`
	WorkspacePath string  `json:"workspacePath"`
	Number        int     `json:"number"`
	Order         int     `json:"order"`
	SessionID     *string `json:"sessionID,omitempty"`
	// AgentKind is which agent the tab ran: a restore names it when the session
	// itself cannot say, so the tab keeps its mark.
	AgentKind        string  `json:"agentKind,omitempty"`
	DaemonSessionID  *string `json:"daemonSessionID,omitempty"`
	DaemonGeneration *uint32 `json:"daemonGeneration,omitempty"`
}

// Strips is the file's shape: workspace path to that workspace's tabs.
type Strips map[string][]Tab

// Store reads and writes one terminal-tabs.json. Mutations are read-modify-write
// under one mutex; two clients writing through this store cannot lose a tab.
type Store struct {
	path string
	mu   sync.Mutex
}

func Open(path string) *Store { return &Store{path: path} }

// Path is the file this store owns.
func (s *Store) Path() string { return s.path }

// Load returns the strips, or an empty map for a fresh install.
func (s *Store) Load() (Strips, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *Store) loadLocked() (Strips, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Strips{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("tabs: read %s: %w", s.path, err)
	}
	// A file written before workspaces existed is keyed by project UUID. Its
	// values are the same tab shape, so it decodes into Strips and is then
	// re-keyed by Migrate using the project list.
	var raw Strips
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("tabs: decode %s: %w", s.path, err)
	}
	if raw == nil {
		raw = Strips{}
	}
	for workspace, list := range raw {
		for i := range list {
			list[i].ID = normalizeID(list[i].ID)
			list[i].ProjectID = normalizeID(list[i].ProjectID)
		}
		raw[workspace] = list
	}
	return raw, nil
}

// Migrate re-keys a legacy file (project UUID to tabs) onto the project paths
// and numbers any tab that has no place in the global strip. It reports whether
// anything changed, so a caller writes only when there was work to do.
func (s *Store) Migrate(projectPaths map[string]string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	strips, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	changed := false
	migrated := Strips{}
	for key, list := range strips {
		workspace := key
		if path, ok := projectPaths[normalizeID(key)]; ok {
			workspace = path
			changed = true
			for i := range list {
				if list[i].WorkspacePath == "" {
					list[i].WorkspacePath = path
				}
			}
		}
		migrated[workspace] = append(migrated[workspace], list...)
	}
	// Numbering walks known paths first, then the rest sorted, so the result does
	// not depend on map order.
	next := 0
	for _, list := range migrated {
		for _, tab := range list {
			if tab.Order > next {
				next = tab.Order
			}
		}
	}
	keys := make([]string, 0, len(migrated))
	for key := range migrated {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		list := migrated[key]
		for i := range list {
			if list[i].Order < 1 {
				next++
				list[i].Order = next
				changed = true
			}
		}
		migrated[key] = list
	}
	if changed {
		if err := s.saveLocked(migrated); err != nil {
			return false, err
		}
	}
	return changed, nil
}

// Replace writes one workspace's strip, leaving every other workspace alone.
func (s *Store) Replace(workspace string, list []Tab) error {
	return s.mutate(func(strips Strips) (Strips, error) {
		if len(list) == 0 {
			delete(strips, workspace)
			return strips, nil
		}
		for i := range list {
			list[i].ID = normalizeID(list[i].ID)
			list[i].ProjectID = normalizeID(list[i].ProjectID)
			if list[i].WorkspacePath == "" {
				list[i].WorkspacePath = workspace
			}
		}
		strips[workspace] = list
		return strips, nil
	})
}

// RemoveWorkspace drops a workspace's strip, for a removed worktree.
func (s *Store) RemoveWorkspace(workspace string) error {
	return s.mutate(func(strips Strips) (Strips, error) {
		delete(strips, workspace)
		return strips, nil
	})
}

// Reorder rewrites the global order from ids in strip order. Ids not present in
// the file are ignored, so a stale client cannot invent tabs.
func (s *Store) Reorder(ids []string) error {
	return s.mutate(func(strips Strips) (Strips, error) {
		rank := make(map[string]int, len(ids))
		for i, id := range ids {
			rank[normalizeID(id)] = i + 1
		}
		for workspace, list := range strips {
			for i := range list {
				if order, ok := rank[list[i].ID]; ok {
					list[i].Order = order
				}
			}
			sort.SliceStable(list, func(i, j int) bool { return list[i].Order < list[j].Order })
			strips[workspace] = list
		}
		return strips, nil
	})
}

func (s *Store) mutate(change func(Strips) (Strips, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	strips, err := s.loadLocked()
	if err != nil {
		return err
	}
	next, err := change(strips)
	if err != nil {
		return err
	}
	return s.saveLocked(next)
}

// saveLocked writes the Swift shape: an object keyed by workspace, pretty
// printed, keys sorted, and no trailing newline.
func (s *Store) saveLocked(strips Strips) error {
	if strips == nil {
		strips = Strips{}
	}
	data, err := json.MarshalIndent(strips, "", "  ")
	if err != nil {
		return fmt.Errorf("tabs: encode: %w", err)
	}
	return writeAtomic(s.path, data)
}

func normalizeID(id string) string {
	if len(id) != 36 || strings.Count(id, "-") != 4 {
		return id
	}
	return strings.ToUpper(id)
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("tabs: create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".tabs-*.tmp")
	if err != nil {
		return fmt.Errorf("tabs: temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	if handle, err := os.Open(dir); err == nil {
		_ = handle.Sync()
		_ = handle.Close()
	}
	return nil
}
