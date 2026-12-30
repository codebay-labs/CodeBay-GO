// Package diffnotes owns diff-notes.json: the review notes the desktop app
// attaches to lines of a patch. It keeps the legacy app's JSON shape
// (map[string][]Note) so existing files migrate without conversion.
package diffnotes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Note is one review note on a line of a file's patch.
type Note struct {
	Path    string    `json:"path"`
	Side    int       `json:"side"`
	Line    int       `json:"line"`
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
}

// Store reads and writes one diff-notes.json. The whole map lives in memory
// after the first read, so every mutation is one read-modify-write under mu.
type Store struct {
	path string
	mu   sync.Mutex

	loaded bool
	notes  map[string][]Note
}

// Open points at path; the file may not exist yet.
func Open(path string) *Store { return &Store{path: path} }

// Path is the file this store owns.
func (s *Store) Path() string { return s.path }

// Load returns a copy of every stored note list. A missing or unreadable file
// reads as an empty map: notes are never worth refusing to start for.
func (s *Store) Load() (map[string][]Note, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	out := make(map[string][]Note, len(s.notes))
	for path, list := range s.notes {
		if len(list) == 0 {
			continue
		}
		out[path] = append([]Note(nil), list...)
	}
	return out, nil
}

// Add appends one note to path's list and persists the store. The returned
// index is the note's position in that list. A failed save rolls the in-memory
// state back so callers never observe an unpersisted note.
func (s *Store) Add(path string, note Note) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	previous, existed := s.notes[path]
	index := len(previous)
	next := make([]Note, len(previous)+1)
	copy(next, previous)
	next[index] = note
	s.notes[path] = next
	if err := s.saveLocked(); err != nil {
		if existed {
			s.notes[path] = previous
		} else {
			delete(s.notes, path)
		}
		return 0, err
	}
	return index, nil
}

// Delete removes one note by position. An out-of-range index is a no-op, and
// removing the last note drops the key so the file stays compact.
func (s *Store) Delete(path string, index int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	notes := s.notes[path]
	if index < 0 || index >= len(notes) {
		return nil
	}
	remaining := make([]Note, 0, len(notes)-1)
	remaining = append(remaining, notes[:index]...)
	remaining = append(remaining, notes[index+1:]...)
	if len(remaining) == 0 {
		delete(s.notes, path)
	} else {
		s.notes[path] = remaining
	}
	if err := s.saveLocked(); err != nil {
		s.notes[path] = notes
		return err
	}
	return nil
}

// Clear drops every note for path and persists the change.
func (s *Store) Clear(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	previous, existed := s.notes[path]
	if !existed {
		return nil
	}
	delete(s.notes, path)
	if err := s.saveLocked(); err != nil {
		s.notes[path] = previous
		return err
	}
	return nil
}

func (s *Store) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	s.notes = map[string][]Note{}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var parsed map[string][]Note
	if err := json.Unmarshal(data, &parsed); err != nil {
		return
	}
	if parsed != nil {
		s.notes = parsed
	}
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("diffnotes: create directory: %w", err)
	}
	data, err := json.MarshalIndent(s.notes, "", "  ")
	if err != nil {
		return fmt.Errorf("diffnotes: encode: %w", err)
	}
	return writeAtomic(s.path, data)
}

// writeAtomic writes through a sibling temp file and renames over the target:
// a crash mid-write must not leave a half diff-notes.json behind.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".diff-notes-*.tmp")
	if err != nil {
		return fmt.Errorf("diffnotes: temp file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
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
	return os.Rename(name, path)
}
