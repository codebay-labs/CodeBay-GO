// Package diffnotesapi exposes diff-notes.json over the control plane. Review
// notes are desktop-local state, so every diffnotes.* method is local-only.
package diffnotesapi

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers diffnotes.* methods.
type Service struct {
	store     *diffnotes.Store
	now       func() time.Time
	broadcast func(kind string, payload any)
}

// New serves one notes store.
func New(store *diffnotes.Store) *Service {
	return &Service{store: store, now: time.Now}
}

// SetBroadcast wires the daemon event publisher; nil disables notifications.
func (s *Service) SetBroadcast(fn func(kind string, payload any)) { s.broadcast = fn }

type listParams struct {
	Paths []string `json:"paths,omitempty"`
}

// List answers diffnotes.list. An empty paths list returns every stored note.
func (s *Service) List(_ context.Context, raw json.RawMessage) (any, error) {
	var p listParams
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	all, err := s.store.Load()
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	var allow map[string]bool
	if len(p.Paths) > 0 {
		allow = make(map[string]bool, len(p.Paths))
		for _, path := range p.Paths {
			allow[path] = true
		}
	}
	out := map[string][]diffnotes.Note{}
	count := 0
	for path, notes := range all {
		if len(notes) == 0 || (allow != nil && !allow[path]) {
			continue
		}
		out[path] = notes
		count += len(notes)
	}
	return map[string]any{"notes": out, "count": count}, nil
}

type addParams struct {
	Path    string `json:"path"`
	Side    int    `json:"side"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Created string `json:"created,omitempty"`
}

// Add answers diffnotes.add. Text is required; created defaults to the server's
// clock when absent.
func (s *Service) Add(_ context.Context, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	var p addParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.Path == "" || strings.TrimSpace(p.Text) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "path and text are required")
	}
	created := s.now().UTC()
	if p.Created != "" {
		parsed, err := time.Parse(time.RFC3339, p.Created)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "created must be RFC 3339")
		}
		created = parsed.UTC()
	}
	note := diffnotes.Note{
		Path:    p.Path,
		Side:    p.Side,
		Line:    p.Line,
		Text:    p.Text,
		Created: created,
	}
	index, err := s.store.Add(p.Path, note)
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	s.broadcastChanged(p.Path, "add")
	return map[string]any{"added": p.Path, "index": index}, nil
}

type deleteParams struct {
	Path  string `json:"path"`
	Index *int   `json:"index"`
}

// Delete answers diffnotes.delete. An out-of-range index is a no-op.
func (s *Service) Delete(_ context.Context, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	var p deleteParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.Path == "" || p.Index == nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "path and index are required")
	}
	if err := s.store.Delete(p.Path, *p.Index); err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	s.broadcastChanged(p.Path, "delete")
	return map[string]any{"deleted": p.Path}, nil
}

type clearParams struct {
	Path string `json:"path"`
}

// Clear answers diffnotes.clear: every note for one patch path is dropped.
func (s *Service) Clear(_ context.Context, raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	var p clearParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "path is required")
	}
	if err := s.store.Clear(p.Path); err != nil {
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	s.broadcastChanged(p.Path, "clear")
	return map[string]any{"cleared": p.Path}, nil
}

func (s *Service) broadcastChanged(path, action string) {
	if s.broadcast != nil {
		s.broadcast(protocol.EventDiffnotesChanged, map[string]any{"path": path, "action": action})
	}
}
