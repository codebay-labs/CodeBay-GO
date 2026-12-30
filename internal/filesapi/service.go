// Package filesapi exposes the project browser's facts over the control plane.
package filesapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers files.* methods.
type Service struct{ files *files.Service }

func New(service *files.Service) *Service { return &Service{files: service} }

type directoryParams struct {
	Directory string `json:"directory"`
}

// List answers files.list.
func (s *Service) List(ctx context.Context, raw json.RawMessage) (any, error) {
	var p directoryParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	tree, err := s.files.List(ctx, p.Directory)
	if err != nil {
		return nil, fileError(err)
	}
	return tree, nil
}

type listDirParams struct {
	Directory string `json:"directory"`
	Path      string `json:"path,omitempty"`
}

// ListDir answers files.listDir: one level, for a browser that opens folders
// on demand instead of transferring the whole tree.
func (s *Service) ListDir(ctx context.Context, raw json.RawMessage) (any, error) {
	var p listDirParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	entries, err := s.files.ListDir(ctx, p.Directory, p.Path)
	if err != nil {
		return nil, fileError(err)
	}
	return entries, nil
}

type searchParams struct {
	Directory string   `json:"directory"`
	Query     string   `json:"query"`
	Paths     []string `json:"paths,omitempty"`
}

// Search answers files.search.
func (s *Service) Search(ctx context.Context, raw json.RawMessage) (any, error) {
	var p searchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.Query == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and query are required")
	}
	matches, err := s.files.Search(ctx, p.Directory, p.Query, p.Paths)
	if err != nil {
		return nil, fileError(err)
	}
	return matches, nil
}

type readParams struct {
	Directory string `json:"directory"`
	Path      string `json:"path"`
	// Base64 asks for the whole file as payload instead of the text head.
	Base64 bool `json:"base64,omitempty"`
}

// Read answers files.read.
func (s *Service) Read(ctx context.Context, raw json.RawMessage) (any, error) {
	var p readParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	if p.Base64 {
		data, err := s.files.ReadBase64(ctx, p.Directory, p.Path)
		if err != nil {
			return nil, fileError(err)
		}
		return files.Text{Path: p.Path, Binary: true, Data: data}, nil
	}
	text, err := s.files.Read(ctx, p.Directory, p.Path)
	if err != nil {
		return nil, fileError(err)
	}
	return text, nil
}

type writeParams struct {
	Directory string `json:"directory"`
	Path      string `json:"path"`
	Text      string `json:"text"`
	// Data carries the payload instead of Text; with Base64 set it is the
	// base64 form used for binary attachments that cannot ride as UTF-8.
	Data   string `json:"data,omitempty"`
	Base64 bool   `json:"base64,omitempty"`
}

// Write answers files.write.
func (s *Service) Write(ctx context.Context, raw json.RawMessage) (any, error) {
	var p writeParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	text := p.Text
	if p.Base64 {
		decoded, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "data is not valid base64: %v", err)
		}
		text = string(decoded)
	} else if p.Data != "" {
		text = p.Data
	}
	if err := s.files.Write(ctx, p.Directory, p.Path, text); err != nil {
		return nil, fileError(err)
	}
	return map[string]bool{"ok": true}, nil
}

// Stat answers files.stat: one entry's facts, not_found when it is gone.
func (s *Service) Stat(ctx context.Context, raw json.RawMessage) (any, error) {
	var p readParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	info, err := s.files.Stat(ctx, p.Directory, p.Path)
	if err != nil {
		return nil, fileError(err)
	}
	return info, nil
}

// Remove answers files.remove.
func (s *Service) Remove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p readParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	if err := s.files.Remove(ctx, p.Directory, p.Path); err != nil {
		return nil, fileError(err)
	}
	return map[string]bool{"ok": true}, nil
}

type renameParams struct {
	Directory string `json:"directory"`
	From      string `json:"from"`
	To        string `json:"to"`
}

// Rename answers files.rename: a move inside the tree, never an overwrite.
func (s *Service) Rename(ctx context.Context, raw json.RawMessage) (any, error) {
	var p renameParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.From == "" || p.To == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory, from and to are required")
	}
	if err := s.files.Rename(ctx, p.Directory, p.From, p.To); err != nil {
		return nil, fileError(err)
	}
	return map[string]bool{"ok": true}, nil
}

// Mkdir answers files.mkdir.
func (s *Service) Mkdir(ctx context.Context, raw json.RawMessage) (any, error) {
	var p readParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	if err := s.files.Mkdir(ctx, p.Directory, p.Path); err != nil {
		return nil, fileError(err)
	}
	return map[string]bool{"ok": true}, nil
}

// Copy answers files.copy: a server-side duplicate, no bytes cross the wire.
func (s *Service) Copy(ctx context.Context, raw json.RawMessage) (any, error) {
	var p renameParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || p.From == "" || p.To == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory, from and to are required")
	}
	if err := s.files.Copy(ctx, p.Directory, p.From, p.To); err != nil {
		return nil, fileError(err)
	}
	return map[string]bool{"ok": true}, nil
}

// Preview answers files.preview: a bounded, root-confined file preview.
func (s *Service) Preview(ctx context.Context, raw json.RawMessage) (any, error) {
	var p files.PreviewRequest
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Roots) == 0 || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "roots and path are required")
	}
	preview, err := s.files.Preview(ctx, p)
	if err != nil {
		return nil, fileError(err)
	}
	return preview, nil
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

func fileError(err error) error {
	switch {
	case errors.Is(err, files.ErrNotADirectory), errors.Is(err, files.ErrOutsideRoot), errors.Is(err, files.ErrExists),
		errors.Is(err, files.ErrInvalid), errors.Is(err, files.ErrNotAFile):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	case errors.Is(err, files.ErrNotFound):
		return protocol.Errorf(protocol.CodeNotFound, "%v", err)
	case errors.Is(err, os.ErrNotExist):
		return protocol.Errorf(protocol.CodeNotFound, "%v", err)
	}
	return err
}
