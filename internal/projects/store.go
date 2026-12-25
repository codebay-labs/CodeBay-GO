// Package projects owns projects.json: the ordered list of directories the user
// added. It is the single writer of that file; the Swift client reads it.
package projects

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Project mirrors CodeBayCore.Project's JSON. Bookmark data stays opaque: it is
// a macOS security-scoped bookmark the Go side must preserve, not interpret.
type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Path string `json:"path"`
	// Remote is the SSH destination whose daemon owns this project's files,
	// git, terminals and agents; empty means the local machine.
	Remote       string     `json:"remote,omitempty"`
	BookmarkData []byte     `json:"bookmarkData,omitempty"`
	CreatedAt    time.Time  `json:"createdAt"`
	LastOpenedAt *time.Time `json:"lastOpenedAt,omitempty"`
	GroupPath    *string    `json:"groupPath,omitempty"`
	// LocalMirror is the Mac folder mounted at this remote project's server
	// path; Shared says whether the mount is wanted. The folder survives
	// switching sharing off, so turning it back on restores the choice.
	LocalMirror string `json:"localMirror,omitempty"`
	Shared      bool   `json:"shared,omitempty"`
	// GitRepos holds optional user-specified Git repository paths (relative to
	// Path or absolute). When non-empty, Git discovery uses these instead of
	// scanning subdirectories.
	GitRepos []string `json:"gitRepos,omitempty"`
}

// Store reads and writes one projects.json. Every mutation is a read-modify-write
// under one mutex, because two goroutines adding projects would otherwise lose
// one addition.
type Store struct {
	path string
	mu   sync.Mutex
}

// Open points at path; the file may not exist yet.
func Open(path string) *Store { return &Store{path: path} }

// Path is the file this store owns.
func (s *Store) Path() string { return s.path }

// Load returns the list in the user's order. A missing file is an empty list,
// not an error: that is a fresh install.
func (s *Store) Load() ([]Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *Store) loadLocked() ([]Project, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return []Project{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("projects: read %s: %w", s.path, err)
	}
	var out []Project
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("projects: decode %s: %w", s.path, err)
	}
	if out == nil {
		out = []Project{}
	}
	for i := range out {
		out[i].ID = normalizeID(out[i].ID)
	}
	return out, nil
}

// Add appends a project unless the id is already present. The order is the
// user's; a duplicate add is a no-op rather than an error.
func (s *Store) Add(p Project) error {
	return s.mutate(func(list []Project) ([]Project, error) {
		for _, existing := range list {
			if existing.ID == normalizeID(p.ID) {
				return list, nil
			}
		}
		p.ID = normalizeID(p.ID)
		return append(list, p), nil
	})
}

// Remove drops one project. Removing an id that is not there is a no-op.
func (s *Store) Remove(id string) error {
	id = normalizeID(id)
	return s.mutate(func(list []Project) ([]Project, error) {
		out := list[:0]
		for _, p := range list {
			if p.ID != id {
				out = append(out, p)
			}
		}
		return out, nil
	})
}

// Rename changes only the display name.
func (s *Store) Rename(id, name string) error {
	return s.update(id, func(p *Project) { p.Name = name })
}

// Relocate changes the directory and clears the bookmark, which described the
// old directory.
func (s *Store) Relocate(id, path string) error {
	return s.update(id, func(p *Project) {
		p.Path = path
		p.BookmarkData = nil
	})
}

// SetGroupPath files a project under the workspace folder it was found in.
func (s *Store) SetGroupPath(id, groupPath string) error {
	value := groupPath
	return s.update(id, func(p *Project) { p.GroupPath = &value })
}

// Touch records selection for the RECENT order.
func (s *Store) Touch(id string, at time.Time) error {
	return s.update(id, func(p *Project) { p.LastOpenedAt = &at })
}

// SetSharing records whether the Mac folder is mounted into a remote
// project's path, and which folder.
func (s *Store) SetSharing(id string, shared bool, localMirror string) error {
	return s.update(id, func(p *Project) {
		p.Shared = shared
		p.LocalMirror = localMirror
	})
}

// SetGitRepos replaces a project's explicit Git repository list. Passing an
// empty slice clears it and restores automatic directory scanning.
func (s *Store) SetGitRepos(id string, repos []string) error {
	cleaned := make([]string, 0, len(repos))
	seen := map[string]bool{}
	for _, r := range repos {
		r = strings.TrimSpace(r)
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		cleaned = append(cleaned, r)
	}
	return s.update(id, func(p *Project) { p.GitRepos = cleaned })
}

// SetRemote repoints a project at another SSH destination; the old server's
// daemon keeps its sessions, exactly like a removed project.
func (s *Store) SetRemote(id, remote string) error {
	return s.update(id, func(p *Project) { p.Remote = remote })
}

// ErrNotFound is returned by mutations that name a project that is not listed.
var ErrNotFound = errors.New("projects: not found")

func (s *Store) update(id string, change func(*Project)) error {
	id = normalizeID(id)
	return s.mutate(func(list []Project) ([]Project, error) {
		for i := range list {
			if list[i].ID == id {
				change(&list[i])
				return list, nil
			}
		}
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	})
}

func (s *Store) mutate(change func([]Project) ([]Project, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadLocked()
	if err != nil {
		return err
	}
	next, err := change(list)
	if err != nil {
		return err
	}
	return s.saveLocked(next)
}

// saveLocked writes the Swift shape: pretty-printed, keys sorted, ISO-8601 dates
// in UTC to the second, and no trailing newline. A Swift client parses it and a
// diff against a Swift-written file stays readable.
func (s *Store) saveLocked(list []Project) error {
	if list == nil {
		list = []Project{}
	}
	rows := make([]map[string]any, 0, len(list))
	for _, p := range list {
		row := map[string]any{
			"id":        normalizeID(p.ID),
			"name":      p.Name,
			"path":      p.Path,
			"createdAt": formatDate(p.CreatedAt),
		}
		if len(p.BookmarkData) > 0 {
			row["bookmarkData"] = base64.StdEncoding.EncodeToString(p.BookmarkData)
		}
		if p.LastOpenedAt != nil {
			row["lastOpenedAt"] = formatDate(*p.LastOpenedAt)
		}
		if p.GroupPath != nil {
			row["groupPath"] = *p.GroupPath
		}
		if p.Remote != "" {
			row["remote"] = p.Remote
		}
		if p.LocalMirror != "" {
			row["localMirror"] = p.LocalMirror
		}
		if p.Shared {
			row["shared"] = true
		}
		if len(p.GitRepos) > 0 {
			row["gitRepos"] = p.GitRepos
		}
		rows = append(rows, row)
	}
	data, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return fmt.Errorf("projects: encode: %w", err)
	}
	return writeAtomic(s.path, data)
}

// formatDate matches Foundation's .iso8601 exactly: UTC, second precision, Z.
func formatDate(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// normalizeID upper-cases a UUID the way Foundation writes it; ids that are not
// UUIDs pass through unchanged rather than being rejected mid-mutation.
func normalizeID(id string) string {
	if len(id) != 36 {
		return id
	}
	if strings.Count(id, "-") != 4 {
		return id
	}
	return strings.ToUpper(id)
}

// writeAtomic writes through a sibling temp file and renames over the target:
// a crash mid-write must not leave a half projects.json behind.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("projects: create directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".projects-*.tmp")
	if err != nil {
		return fmt.Errorf("projects: temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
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
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if dirHandle, err := os.Open(dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}
	return nil
}

// SortedByName is a convenience for callers that need a stable order when the
// user's order is not meaningful (imports, diagnostics).
func SortedByName(list []Project) []Project {
	out := append([]Project(nil), list...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
