// Package settingsapi exposes settings.json over the control plane.
package settingsapi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// MethodMarkMigrated records that a client finished one of the one-time
// migrations AppSettings tracks.
const MethodMarkMigrated = "settings.markMigrated"

// Service answers settings.* methods.
type Service struct{ store *settings.Store }

// New serves one store; every call re-reads the file under the store's mutex.
func New(store *settings.Store) *Service { return &Service{store: store} }

// Register wires settings.get, settings.patch and settings.markMigrated.
func Register(reg *rpc.Registry, store *settings.Store) {
	service := New(store)
	reg.RegisterWithMeta(protocol.MethodSettingsGet, rpc.LocalOnlyMeta(false, true), service.Get)
	reg.RegisterWithMeta(protocol.MethodSettingsPatch, rpc.LocalOnlyMeta(true, true), service.Patch)
	reg.RegisterWithMeta(MethodMarkMigrated, rpc.LocalOnlyMeta(true, true), service.MarkMigrated)
}

// Get answers settings.get with the whole tree and the migrations still owed to
// a client, so the client migrates rather than this side guessing.
func (s *Service) Get(context.Context, json.RawMessage) (any, error) {
	doc, err := s.store.Load()
	if err != nil {
		return nil, storeError(err)
	}
	return result(doc), nil
}

// Patch answers settings.patch. Its patch is RFC 7386: null removes, objects
// merge, other values replace. Unknown keys belong to the client.
func (s *Service) Patch(_ context.Context, raw json.RawMessage) (any, error) {
	body, err := param(raw, "patch")
	if err != nil {
		return nil, err
	}
	patch, err := settings.DecodeObject(body)
	if err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed patch: %v", err)
	}
	doc, err := s.store.Patch(patch)
	if err != nil {
		return nil, storeError(err)
	}
	return result(doc), nil
}

// MarkMigrated answers settings.markMigrated for one of the three markers.
func (s *Service) MarkMigrated(_ context.Context, raw json.RawMessage) (any, error) {
	body, err := param(raw, "name")
	if err != nil {
		return nil, err
	}
	var name string
	if err := json.Unmarshal(body, &name); err != nil || name == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "name is required")
	}
	doc, err := s.store.MarkMigrated(name)
	if err != nil {
		return nil, storeError(err)
	}
	return result(doc), nil
}

type replaceParams struct {
	Settings map[string]any `json:"settings"`
}

// Replace answers settings.replace: the client's whole tree, markers included.
func (s *Service) Replace(_ context.Context, raw json.RawMessage) (any, error) {
	var p replaceParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if len(p.Settings) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "settings are required")
	}
	doc, err := s.store.Replace(p.Settings)
	if err != nil {
		return nil, storeError(err)
	}
	return result(doc), nil
}

func result(doc settings.Document) map[string]any {
	missing := doc.MissingMigrations
	if missing == nil {
		missing = []string{}
	}
	return map[string]any{
		"settings":             doc.Values,
		"missingMigrations":    missing,
		"needsClientMigration": doc.NeedsClientMigration(),
	}
}

// param pulls one named field out of the params object, refusing an absent one.
func param(raw json.RawMessage, name string) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	value, ok := params[name]
	if !ok || len(value) == 0 || string(value) == "null" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "%s is required", name)
	}
	return value, nil
}

func storeError(err error) error {
	switch {
	case errors.Is(err, settings.ErrCorrupt):
		return protocol.Errorf(protocol.CodeInternal, "%v", err)
	case errors.Is(err, settings.ErrInvalid), errors.Is(err, settings.ErrUnknownMigration):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	}
	return err
}
