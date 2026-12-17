// Package workspace stores the state each project's workspace was left in:
// the work mode the window showed, the file that was open, and the layout of
// the left and right panes. It holds identifiers and flags only, never running
// terminals, editor buffers or language servers: those belong to this process
// and cannot be restored from disk.
package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Mode is one of the window's workspaces.
type Mode int

const (
	// Agent is the session-first workspace: project sidebar, terminal, dock.
	Agent Mode = iota
	// Code is the editor workspace: file tree, open files, diff, dock.
	Code
	// Git is the change workspace: change list, commit form, log, details.
	Git
	// Channels is the project-scoped multi-agent group chat workspace.
	Channels
	Projects
)

// Valid reports whether m is a mode this build knows.
func (m Mode) Valid() bool { return m >= Agent && m <= Projects }

// State is one project's saved workspace.
type State struct {
	ChannelID     string   `json:"channelID,omitempty"`
	TopicID       string   `json:"topicID,omitempty"`
	Mode          Mode     `json:"mode"`
	File          string   `json:"file,omitempty"`
	Open          []string `json:"open,omitempty"`
	Tab           string   `json:"tab,omitempty"`
	DockCollapsed bool     `json:"dockCollapsed,omitempty"`
	DockWidth     float32  `json:"dockWidth,omitempty"`
	// Diff and DiffArea reopen the patch that was in front: the path and the
	// area it changed in, never the patch itself.
	Diff     string `json:"diff,omitempty"`
	DiffArea int    `json:"diffArea,omitempty"`
	// GitPane is the tab the Git workspace showed: changes, history or
	// branches. Each project keeps the one it was reading.
	GitPane int `json:"gitPane,omitempty"`
}

// States maps project IDs to their saved workspace.
type States map[string]State

// Store reads and writes the workspace file.
type Store struct {
	path string
	mu   sync.Mutex
}

// Open returns a store backed by path.
func Open(path string) *Store { return &Store{path: path} }

// Load reads the saved workspace states. A missing file is an empty set.
func (s *Store) Load() (States, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return States{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workspace: read: %w", err)
	}
	states := States{}
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, fmt.Errorf("workspace: decode: %w", err)
	}
	if states == nil {
		states = States{}
	}
	return states, nil
}

// Save writes the whole set atomically, so a crash never leaves half a file.
func (s *Store) Save(states States) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if states == nil {
		states = States{}
	}
	data, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		return fmt.Errorf("workspace: encode: %w", err)
	}
	return writeAtomic(s.path, data)
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("workspace: create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".workspace-*.tmp")
	if err != nil {
		return fmt.Errorf("workspace: temp file: %w", err)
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
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
