package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
)

// Store is the single writer of one settings.json. Every mutation is a
// read-modify-write under one mutex, so two patches cannot lose each other.
type Store struct {
	path string
	mu   sync.Mutex
}

// Open points at path; the file may not exist yet.
func Open(path string) *Store { return &Store{path: path} }

// Path is the file this store owns.
func (s *Store) Path() string { return s.path }

// Load returns the tree with Swift defaults filled and the missing migration
// markers reported. A missing file is a fresh install, not an error.
func (s *Store) Load() (Document, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	values, err := s.readLocked()
	if err != nil {
		return Document{}, err
	}
	return document(values), nil
}

// Patch applies one RFC 7386 merge patch. Unknown keys are written as given; the
// migration markers are refused; a corrupt file is reported and left alone.
func (s *Store) Patch(patch map[string]any) (Document, error) {
	if err := checkMarkerPatch(patch); err != nil {
		return Document{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	values, err := s.readLocked()
	if err != nil {
		return Document{}, err
	}
	before := deepCopy(values)
	merged := mergePatch(values, patch)
	fillObject(merged, known)
	if err := validateObject(merged, known, ""); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if reflect.DeepEqual(merged, before) {
		return document(merged), nil
	}
	if err := s.writeLocked(merged); err != nil {
		return Document{}, err
	}
	return document(merged), nil
}

// Replace writes the client's whole tree, migration markers included.
//
// The client owns those three markers (it is the only side that knows whether a
// migration ran), so this is its hand: patch still refuses them, and only this
// method may set them from a document.
func (s *Store) Replace(values map[string]any) (Document, error) {
	if values == nil {
		return Document{}, fmt.Errorf("%w: empty document", ErrInvalid)
	}
	if err := validateObject(values, known, ""); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	fillObject(values, known)
	s.mu.Lock()
	defer s.mu.Unlock()
	// A corrupt file is still refused: replacing it would throw away whatever the
	// client could have recovered.
	if _, err := s.readLocked(); err != nil && !errors.Is(err, ErrCorrupt) {
		return Document{}, err
	}
	if err := s.writeLocked(values); err != nil {
		return Document{}, err
	}
	return document(values), nil
}

// MarkMigrated records that the client ran one named migration. It sets that
// key alone and leaves the other two exactly as the file had them.
func (s *Store) MarkMigrated(name string) (Document, error) {
	if !isMarker(name) {
		return Document{}, fmt.Errorf("%w: %q", ErrUnknownMigration, name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	values, err := s.readLocked()
	if err != nil {
		return Document{}, err
	}
	if migrated, ok := values[name].(bool); ok && migrated {
		return document(values), nil
	}
	values[name] = true
	if err := s.writeLocked(values); err != nil {
		return Document{}, err
	}
	return document(values), nil
}

func document(values map[string]any) Document {
	return Document{Values: values, MissingMigrations: missingMigrations(values)}
}

func (s *Store) readLocked() (map[string]any, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultValues(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("settings: read %s: %w", s.path, err)
	}
	values, decodeErr := DecodeObject(data)
	if decodeErr != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, s.path, decodeErr)
	}
	if err := validateObject(values, known, ""); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, s.path, err)
	}
	fillObject(values, known)
	return values, nil
}

func (s *Store) writeLocked(values map[string]any) error {
	data, err := encode(values)
	if err != nil {
		return fmt.Errorf("settings: encode: %w", err)
	}
	return writeAtomic(s.path, data)
}

// encode writes the shape the other shared files use: pretty-printed, keys
// sorted, no trailing newline, and no HTML escaping so a path with & stays
// readable. The client's own encoder decides the separators when it writes.
func encode(values map[string]any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(values); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte{0x0a}), nil
}

// writeAtomic renames a sibling temp file over the target, so a crash mid-write
// cannot leave a half settings.json behind.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("settings: create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("settings: temp file: %w", err)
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
