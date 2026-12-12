// Package agentsession is the agent-session data contract shared by every
// platform: the record, its identity and its Swift-compatible JSON shape.
package agentsession

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// AgentKind is a coding agent's identity: a built-in raw value, or "custom:<id>"
// for a user-defined agent. Identity is the raw value alone, so a kind with and
// without its resolved definition compares equal.
type AgentKind string

// Built-ins keep their raw values: settings, indexes and saved tabs store them.
const (
	ClaudeCode  AgentKind = "claudeCode"
	Codex       AgentKind = "codex"
	OpenCode    AgentKind = "openCode"
	DeepSeek    AgentKind = "deepSeek"
	Antigravity AgentKind = "antigravity"
	OMP         AgentKind = "omp"
	Pi          AgentKind = "pi"
)

// CustomPrefix keeps a user's agent from colliding with a built-in name.
const CustomPrefix = "custom:"

// CustomKind is the kind of a user-defined agent.
func CustomKind(id string) AgentKind { return AgentKind(CustomPrefix + id) }

// Raw is the value stored on disk.
func (k AgentKind) Raw() string { return string(k) }

// IsCustom reports whether the kind is user-defined.
func (k AgentKind) IsCustom() bool {
	return strings.HasPrefix(string(k), CustomPrefix)
}

// CustomID is the identifier inside a custom raw value.
func (k AgentKind) CustomID() (string, bool) {
	if !k.IsCustom() {
		return "", false
	}
	return strings.TrimPrefix(string(k), CustomPrefix), true
}

// Valid reports whether the kind carries a usable raw value.
func (k AgentKind) Valid() bool { return k != "" }

// UnmarshalJSON rejects the empty raw value, which no writer should produce.
func (k *AgentKind) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == "" {
		return errors.New("agentsession: empty agent kind")
	}
	*k = AgentKind(raw)
	return nil
}

// FileURL is a file's URL as Swift's URL Codable writes it ("file:///path").
// It is kept as a string so the JSON is exactly Swift's; Path converts it.
type FileURL string

// FileURLForPath is the file URL of a local path, percent-encoded the way
// Foundation encodes absoluteString.
func FileURLForPath(path string) FileURL {
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	slash := filepath.ToSlash(path)
	// A Windows drive has no leading slash, which would turn the drive into a
	// URL host.
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return FileURL((&url.URL{Scheme: "file", Path: slash}).String())
}

// Path is the local path the URL names.
func (u FileURL) Path() string {
	parsed, err := url.Parse(string(u))
	if err != nil || parsed.Scheme != "file" {
		return string(u)
	}
	path := parsed.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
	}
	return filepath.FromSlash(path)
}

// AgentSession is one agent conversation indexed from the agent's own storage.
// CodeBay does not copy conversation content: FileURL names the original file.
type AgentSession struct {
	ID           string            `json:"id"`
	Agent        AgentKind         `json:"agent"`
	ProjectID    string            `json:"projectID"`
	Title        string            `json:"title"`
	LastActiveAt time.Time         `json:"lastActiveAt"`
	MessageCount *int              `json:"messageCount,omitempty"`
	FileURL      *FileURL          `json:"fileURL,omitempty"`
	RawMeta      map[string]string `json:"rawMeta"`
}

// StorageScopeKey says what FileURL names: this session's own transcript, or a
// store every session of the agent shares.
const StorageScopeKey = "storageScope"

// SharedStorageScope marks FileURL as a shared store such as a SQLite database.
const SharedStorageScope = "shared-store"

// StableIdentity is the index key: agent, project and id together.
func (s AgentSession) StableIdentity() string {
	return string(s.Agent) + ":" + s.ProjectID + ":" + s.ID
}

// FileURLIsSharedStore reports whether FileURL names a store holding several
// sessions. The difference matters where a path is used as an identity.
func (s AgentSession) FileURLIsSharedStore() bool {
	return s.RawMeta[StorageScopeKey] == SharedStorageScope
}

const iso8601Layout = "2006-01-02T15:04:05Z"

// sessionJSON is the wire form. Fields are alphabetical because Swift's writer
// sorts keys, and nil optionals are omitted as Swift omits them.
type sessionJSON struct {
	Agent        AgentKind         `json:"agent"`
	FileURL      *string           `json:"fileURL,omitempty"`
	ID           string            `json:"id"`
	LastActiveAt string            `json:"lastActiveAt"`
	MessageCount *int              `json:"messageCount,omitempty"`
	ProjectID    string            `json:"projectID"`
	RawMeta      map[string]string `json:"rawMeta"`
	Title        string            `json:"title"`
}

// MarshalJSON writes the Swift shape: UTC ISO-8601 to the second, nil optionals
// omitted, and rawMeta always an object.
func (s AgentSession) MarshalJSON() ([]byte, error) {
	wire := sessionJSON{
		Agent:        s.Agent,
		ID:           s.ID,
		LastActiveAt: s.LastActiveAt.UTC().Format(iso8601Layout),
		MessageCount: s.MessageCount,
		ProjectID:    s.ProjectID,
		RawMeta:      s.RawMeta,
		Title:        s.Title,
	}
	if wire.RawMeta == nil {
		wire.RawMeta = map[string]string{}
	}
	if s.FileURL != nil {
		raw := string(*s.FileURL)
		wire.FileURL = &raw
	}
	return json.Marshal(wire)
}

// UnmarshalJSON reads Swift's shape. Dates are also accepted with fractional
// seconds or a numeric offset, which agent files emit.
func (s *AgentSession) UnmarshalJSON(data []byte) error {
	var wire sessionJSON
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	projectID, ok := CanonicalProjectID(wire.ProjectID)
	if !ok {
		return fmt.Errorf("agentsession: invalid projectID %q", wire.ProjectID)
	}
	when, err := parseISO8601(wire.LastActiveAt)
	if err != nil {
		return err
	}
	*s = AgentSession{
		ID:           wire.ID,
		Agent:        wire.Agent,
		ProjectID:    projectID,
		Title:        wire.Title,
		LastActiveAt: when,
		MessageCount: wire.MessageCount,
		RawMeta:      wire.RawMeta,
	}
	if wire.FileURL != nil {
		fileURL := FileURL(*wire.FileURL)
		s.FileURL = &fileURL
	}
	return nil
}

var dateLayouts = []string{
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05Z07:00",
}

func parseISO8601(raw string) (time.Time, error) {
	for _, layout := range dateLayouts {
		if when, err := time.Parse(layout, raw); err == nil {
			return when, nil
		}
	}
	return time.Time{}, fmt.Errorf("agentsession: unrecognized date %q", raw)
}

// CanonicalProjectID is the uppercase hyphenated UUID form Swift's UUID writes.
// It reports false for anything that is not a UUID.
func CanonicalProjectID(raw string) (string, bool) {
	if !IsUUID(raw) {
		return "", false
	}
	return strings.ToUpper(raw), true
}

// IsUUID reports whether raw is a canonical 8-4-4-4-12 UUID.
func IsUUID(raw string) bool {
	if len(raw) != 36 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}
