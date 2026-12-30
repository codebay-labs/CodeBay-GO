package lspapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service adapts the Manager to the daemon's RPC registry: one exported method
// per lsp.* method, each taking the raw JSON params and returning a protocol
// DTO (or a *protocol.Error).
type Service struct {
	m *Manager
}

// NewService wraps a manager in the RPC-facing service.
func NewService(m *Manager) *Service {
	return &Service{m: m}
}

// Manager exposes the underlying manager (used by tests and shutdown hooks).
func (s *Service) Manager() *Manager {
	return s.m
}

// decodeParams unmarshals RPC params into out. Empty and null payloads leave
// out untouched so parameterless methods need no special case.
func decodeParams(raw json.RawMessage, out any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(trimmed, out); err != nil {
		return codedError(protocol.CodeInvalidParams, "invalid params: "+err.Error(), nil)
	}
	return nil
}

// docSnapshot is the shadow document state a query runs against.
type docSnapshot struct {
	URI     string
	Path    string
	Text    string
	Version int
}

// snapshotLocked returns the query view of a shadow document. Caller holds
// w.mu.
func snapshotLocked(doc *document) docSnapshot {
	return docSnapshot{URI: doc.uri, Path: doc.path, Text: doc.text, Version: doc.version}
}

// runningClient returns the live server connection. Caller must not hold w.mu.
func (w *workspace) runningClient() (*lsp.Client, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, errWorkspaceClosed
	}
	if w.client == nil || w.client.Err() != nil {
		return nil, errServerGone
	}
	w.lastUsed = w.m.now()
	return w.client, nil
}

// syncForQuery makes the shadow document match the text a query carries. The
// query text is the live editor buffer, so when it differs from the stored
// text but carries a version at or below the stored one, the daemon advances
// the version itself instead of rejecting the call: a query never has to wait
// for a separate sync round trip. When text is nil the document must already
// be open.
func (w *workspace) syncForQuery(path string, text *string, version int) (docSnapshot, error) {
	uri := lsp.DocumentURI(path)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return docSnapshot{}, errWorkspaceClosed
	}
	doc := w.docs[uri]
	if text == nil {
		if doc == nil {
			return docSnapshot{}, errDocumentNotOpen
		}
		w.lastUsed = w.m.now()
		return snapshotLocked(doc), nil
	}
	newText := *text
	if doc == nil {
		if version <= 0 {
			version = 1
		}
		languageID := lsp.LanguageIDForPath(path)
		if languageID == "" && w.spec != nil {
			languageID = w.spec.LanguageID
		}
		doc = &document{uri: uri, path: path, languageID: languageID, version: version, text: newText}
		w.docs[uri] = doc
		if err := w.applyDocumentTextLocked(doc, version, newText, false); err != nil {
			delete(w.docs, uri)
			return docSnapshot{}, err
		}
		w.lastUsed = w.m.now()
		return snapshotLocked(doc), nil
	}
	if newText == doc.text {
		if version > doc.version {
			if err := w.applyDocumentTextLocked(doc, version, newText, true); err != nil {
				return docSnapshot{}, err
			}
		}
	} else {
		target := version
		if target <= doc.version {
			target = doc.version + 1
		}
		if err := w.applyDocumentTextLocked(doc, target, newText, false); err != nil {
			return docSnapshot{}, err
		}
	}
	w.lastUsed = w.m.now()
	return snapshotLocked(doc), nil
}

// resolveRuntimeTarget resolves and finds the existing workspace for a request
// that does not create workspaces on demand.
func (m *Manager) resolveRuntimeTarget(host, workspace, path, specID string, requirePath bool) (workspaceTarget, *workspace, error) {
	target, err := m.resolveTarget(host, workspace, path, specID, requirePath)
	if err != nil {
		return workspaceTarget{}, nil, err
	}
	w := m.findWorkspace(target, target.samplePath)
	if w == nil {
		return workspaceTarget{}, nil, codedError(protocol.CodeNotFound, "language server workspace is not open", map[string]any{
			"reason":    "workspace_not_open",
			"workspace": target.workspace,
			"path":      target.samplePath,
			"spec_id":   target.spec.ID,
		})
	}
	return target, w, nil
}

// runtimeWorkspace resolves a running workspace, starting it when it was
// stopped, and returns a request-scoped context. The caller must call cancel.
func (s *Service) runtimeWorkspace(ctx context.Context, host, workspace, path, specID string, timeout time.Duration, requirePath bool) (context.Context, *workspace, func(), error) {
	m := s.m
	if m.isClosed() {
		return nil, nil, nil, m.mapError(errManagerClosed, nil)
	}
	_, w, err := m.resolveRuntimeTarget(host, workspace, path, specID, requirePath)
	if err != nil {
		return nil, nil, nil, err
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	for attempt := 0; ; attempt++ {
		if err := w.ensureStarted(qctx); err != nil {
			if errors.Is(err, errServerGone) && attempt == 0 && qctx.Err() == nil {
				continue
			}
			cancel()
			return nil, nil, nil, m.mapError(err, w)
		}
		w.touch()
		return qctx, w, cancel, nil
	}
}

// prepareDocumentQuery validates the target, ensures the workspace is running
// and synchronizes the shadow document with the query's optional text.
func (s *Service) prepareDocumentQuery(ctx context.Context, params protocol.LSPDocumentParams) (context.Context, *workspace, docSnapshot, func(), error) {
	m := s.m
	if m.isClosed() {
		return nil, nil, docSnapshot{}, nil, m.mapError(errManagerClosed, nil)
	}
	target, err := m.resolveTarget(params.Host, params.Workspace, params.Path, params.SpecID, true)
	if err != nil {
		return nil, nil, docSnapshot{}, nil, err
	}
	w := m.findWorkspace(target, target.samplePath)
	if w == nil {
		// A query that carries text may create the workspace and open the
		// document itself, so an editor keystroke racing the explicit open
		// call still gets an answer. Textless queries require a workspace
		// that is already open and never start a server on their own.
		if params.Text == nil {
			return nil, nil, docSnapshot{}, nil, codedError(protocol.CodeNotFound, "language server workspace is not open", map[string]any{
				"reason":    "workspace_not_open",
				"workspace": target.workspace,
				"path":      target.samplePath,
				"spec_id":   target.spec.ID,
			})
		}
		w = m.getOrCreateWorkspace(target)
	}
	qctx, cancel := context.WithTimeout(ctx, m.requestTimeout)
	for attempt := 0; ; attempt++ {
		if err := w.ensureStarted(qctx); err != nil {
			cancel()
			return nil, nil, docSnapshot{}, nil, m.mapError(err, w)
		}
		snap, err := w.syncForQuery(target.samplePath, params.Text, params.Version)
		if err == nil {
			w.touch()
			return qctx, w, snap, cancel, nil
		}
		if errors.Is(err, errServerGone) && attempt == 0 && qctx.Err() == nil {
			continue
		}
		cancel()
		return nil, nil, docSnapshot{}, nil, m.mapError(err, w)
	}
}

// ---------------------------------------------------------------------------
// Workspace, shutdown and status methods
// ---------------------------------------------------------------------------

// WorkspaceOpen implements lsp.workspace.open.
func (s *Service) WorkspaceOpen(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPWorkspaceOpenParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	info, err := s.m.OpenWorkspace(ctx, params.Host, params.Workspace, params.Path, params.SpecID)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return info, nil
}

// WorkspaceList implements lsp.workspace.list.
func (s *Service) WorkspaceList(_ context.Context, raw json.RawMessage) (any, error) {
	var params struct{}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return protocol.LSPWorkspaceListResult{Workspaces: s.m.WorkspaceInfos()}, nil
}

// WorkspaceRestart implements lsp.workspace.restart.
func (s *Service) WorkspaceRestart(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPWorkspaceFilter
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	restarted, infos, err := s.m.RestartWorkspaces(ctx, params)
	if err != nil && restarted == 0 {
		return nil, s.m.mapError(err, nil)
	}
	if infos == nil {
		infos = []protocol.LSPWorkspaceInfo{}
	}
	return protocol.LSPWorkspaceRestartResult{Restarted: restarted, Workspaces: infos}, nil
}

// WorkspaceClose implements lsp.workspace.close.
func (s *Service) WorkspaceClose(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPWorkspaceFilter
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	closed, err := s.m.CloseWorkspaces(ctx, params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return protocol.LSPWorkspaceCloseResult{Closed: closed}, nil
}

// Shutdown implements lsp.shutdown: it stops every language server without
// closing the manager, so a later request starts a server again on demand.
func (s *Service) Shutdown(ctx context.Context, raw json.RawMessage) (any, error) {
	var params struct{}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	closed, err := s.m.Shutdown(ctx)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return protocol.LSPShutdownResult{Closed: closed}, nil
}

// Servers implements lsp.servers.
func (s *Service) Servers(_ context.Context, raw json.RawMessage) (any, error) {
	var params struct{}
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return s.m.Servers(), nil
}

// Status implements lsp.status.
func (s *Service) Status(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPStatusParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if err := checkHost(params.Host); err != nil {
		return nil, err
	}
	return s.m.Status(params.Host), nil
}

// Reload implements lsp.reload: it re-reads LSP settings from the store and
// reconciles running workspaces.
func (s *Service) Reload(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPReloadParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if err := checkHost(params.Host); err != nil {
		return nil, err
	}
	if s.m.isClosed() {
		return nil, s.m.mapError(errManagerClosed, nil)
	}
	workspaces := s.m.Reload()
	if workspaces == nil {
		workspaces = []protocol.LSPWorkspaceInfo{}
	}
	return protocol.LSPReloadResult{Workspaces: workspaces}, nil
}

// ConfigSet implements lsp.config.set: it validates and persists custom
// servers and per-language overrides, then reconciles running workspaces.
func (s *Service) ConfigSet(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPConfigSetParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	result, err := s.m.ConfigSet(params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Document methods
// ---------------------------------------------------------------------------

// DocumentOpen implements lsp.document.open.
func (s *Service) DocumentOpen(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDocumentOpenParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	result, err := s.m.OpenDocument(ctx, params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return result, nil
}

// DocumentChange implements lsp.document.change.
func (s *Service) DocumentChange(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDocumentChangeParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	result, err := s.m.ChangeDocument(ctx, params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return result, nil
}

// DocumentSync implements lsp.document.sync: a forced full-text resync that
// always advances the shadow version monotonically.
func (s *Service) DocumentSync(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDocumentSyncParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	result, err := s.m.SyncDocument(ctx, params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return result, nil
}

// DocumentClose implements lsp.document.close.
func (s *Service) DocumentClose(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDocumentRef
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	result, err := s.m.CloseDocument(ctx, params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return result, nil
}

// DocumentSave implements lsp.document.save.
func (s *Service) DocumentSave(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDocumentRef
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	result, err := s.m.SaveDocument(ctx, params)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return result, nil
}

// DiagnosticsGet implements lsp.diagnostics.get: the cached diagnostics for
// one path, for a client that attached after the last publish.
func (s *Service) DiagnosticsGet(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDiagnosticsGetParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	return s.m.Diagnostics(params), nil
}

// ---------------------------------------------------------------------------
// Editor query methods
// ---------------------------------------------------------------------------

// Completion implements lsp.completion.
func (s *Service) Completion(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPCompletionParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	items, err := client.Completion(qctx, snap.URI, toLSPPosition(params.Position))
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("completion: %w", err), w)
	}
	result := protocol.LSPCompletionResult{Items: make([]protocol.LSPCompletionItem, 0, len(items))}
	for index, item := range items {
		if index >= maxCompletions {
			result.Truncated = true
			break
		}
		if strings.TrimSpace(item.Label) == "" {
			continue
		}
		result.Items = append(result.Items, toProtocolCompletionItem(item))
	}
	return result, nil
}

// CompletionResolve implements lsp.completion.resolve.
func (s *Service) CompletionResolve(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPCompletionResolveParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, cancel, err := s.runtimeWorkspace(ctx, params.Host, params.Workspace, params.Path, params.SpecID, s.m.requestTimeout, true)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	resolved, err := client.ResolveCompletionItem(qctx, toInternalCompletionItem(params.Item))
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("completion resolve: %w", err), w)
	}
	return protocol.LSPCompletionResolveResult{Item: toProtocolCompletionItem(resolved)}, nil
}

// Hover implements lsp.hover.
func (s *Service) Hover(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPHoverParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	hover, err := client.Hover(qctx, snap.URI, toLSPPosition(params.Position))
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("hover: %w", err), w)
	}
	contents := lsp.ParseHoverMarkdown(hover.Contents)
	result := protocol.LSPHoverResult{Contents: contents, Found: strings.TrimSpace(contents) != ""}
	if hover.Range != nil {
		rng := toProtocolRange(*hover.Range)
		result.Range = &rng
	}
	return result, nil
}

// Definition implements lsp.definition.
func (s *Service) Definition(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDefinitionParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	locations, err := client.Definition(qctx, snap.URI, toLSPPosition(params.Position))
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("definition: %w", err), w)
	}
	list, truncated := toProtocolLocations(locations, maxDefinitions)
	return protocol.LSPLocationsResult{Locations: list, Truncated: truncated}, nil
}

// References implements lsp.references.
func (s *Service) References(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPReferencesParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	locations, err := client.References(qctx, snap.URI, toLSPPosition(params.Position), params.IncludeDeclaration)
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("references: %w", err), w)
	}
	list, truncated := toProtocolLocations(locations, maxReferences)
	return protocol.LSPLocationsResult{Locations: list, Truncated: truncated}, nil
}

// Rename implements lsp.rename: it answers the merged workspace edit; the
// client previews and applies it (or applies it itself and reports failures).
func (s *Service) Rename(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPRenameParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if strings.TrimSpace(params.NewName) == "" {
		return nil, codedError(protocol.CodeInvalidParams, "new_name is required", nil)
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	edit, err := client.Rename(qctx, snap.URI, toLSPPosition(params.Position), params.NewName)
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("rename: %w", err), w)
	}
	merged, err := toProtocolWorkspaceEdit(edit)
	if err != nil {
		return nil, err
	}
	return protocol.LSPRenameResult{Edit: merged}, nil
}

// Format implements lsp.format: server formatting for a whole document or a
// range. Edits are returned in reverse-application order.
func (s *Service) Format(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPFormatParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	options := lsp.FormattingOptions{TabSize: 4, InsertSpaces: true}
	if params.Options != nil {
		if params.Options.TabSize > 0 {
			options.TabSize = params.Options.TabSize
		}
		if options.TabSize > 32 {
			options.TabSize = 32
		}
		if params.Options.InsertSpaces != nil {
			options.InsertSpaces = *params.Options.InsertSpaces
		}
	}
	var edits []lsp.TextEdit
	if params.Range != nil {
		edits, err = client.RangeFormatting(qctx, snap.URI, toLSPRange(*params.Range), options)
	} else {
		edits, err = client.Formatting(qctx, snap.URI, options)
	}
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("format: %w", err), w)
	}
	result := protocol.LSPFormatResult{Edits: make([]protocol.LSPTextEdit, 0, len(edits))}
	for _, edit := range edits {
		result.Edits = append(result.Edits, toProtocolTextEdit(edit))
	}
	sortEditsReverse(result.Edits)
	return result, nil
}

// CodeAction implements lsp.codeAction. Actions without an edit are dropped:
// the client applies edits, and a command-only action cannot be represented.
func (s *Service) CodeAction(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPCodeActionParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	diagnostics := make([]lsp.Diagnostic, 0, len(params.Diagnostics))
	for _, item := range params.Diagnostics {
		diagnostics = append(diagnostics, toInternalDiagnostic(item))
	}
	actions, err := client.CodeActions(qctx, snap.URI, toLSPRange(params.Range), params.Only, diagnostics...)
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("code action: %w", err), w)
	}
	result := protocol.LSPCodeActionResult{Actions: make([]protocol.LSPCodeAction, 0, len(actions))}
	for _, action := range actions {
		if action.Edit == nil {
			continue
		}
		if len(result.Actions) >= maxCodeActions {
			result.Truncated = true
			break
		}
		merged, err := toProtocolWorkspaceEdit(*action.Edit)
		if err != nil {
			return nil, err
		}
		result.Actions = append(result.Actions, protocol.LSPCodeAction{
			Title: action.Title,
			Kind:  action.Kind,
			Edit:  &merged,
		})
	}
	return result, nil
}

// InlayHints implements lsp.inlayHints.
func (s *Service) InlayHints(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPInlayHintsParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	hints, err := client.InlayHints(qctx, snap.URI, toLSPRange(params.Range))
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("inlay hints: %w", err), w)
	}
	result := protocol.LSPInlayHintsResult{Hints: make([]protocol.LSPInlayHint, 0, len(hints))}
	for _, hint := range hints {
		if len(result.Hints) >= maxInlayHints {
			break
		}
		label := strings.TrimSpace(lsp.InlayHintLabel(hint.Label))
		if label == "" {
			continue
		}
		if hint.PaddingLeft {
			label = " " + label
		}
		if hint.PaddingRight {
			label += " "
		}
		offset := clampOffset(lsp.OffsetAt(snap.Text, hint.Position), len(snap.Text))
		result.Hints = append(result.Hints, protocol.LSPInlayHint{
			Offset:   offset,
			Label:    label,
			Trailing: hint.Kind == 1,
		})
	}
	return result, nil
}

// SignatureHelp implements lsp.signatureHelp.
func (s *Service) SignatureHelp(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPSignatureHelpParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	signature, err := client.SignatureHelp(qctx, snap.URI, toLSPPosition(params.Position))
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("signature help: %w", err), w)
	}
	result := protocol.LSPSignatureHelpResult{
		Label:         signature.Label,
		Parameter:     signature.Parameter,
		Documentation: signature.Documentation,
		Found:         strings.TrimSpace(signature.Label) != "",
	}
	return result, nil
}

// DocumentSymbols implements lsp.documentSymbols.
func (s *Service) DocumentSymbols(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPDocumentSymbolsParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, snap, cancel, err := s.prepareDocumentQuery(ctx, params.LSPDocumentParams)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	symbols, err := client.DocumentSymbols(qctx, snap.URI)
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("document symbols: %w", err), w)
	}
	list, truncated := toProtocolSymbols(symbols, snap.URI, maxDocumentSymbols)
	return protocol.LSPSymbolsResult{Symbols: list, Truncated: truncated}, nil
}

// WorkspaceSymbols implements lsp.workspaceSymbols. It needs a running
// workspace but not an open document.
func (s *Service) WorkspaceSymbols(ctx context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPWorkspaceSymbolsParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	qctx, w, cancel, err := s.runtimeWorkspace(ctx, params.Host, params.Workspace, params.Path, params.SpecID, s.m.requestTimeout, true)
	if err != nil {
		return nil, err
	}
	defer cancel()
	client, err := w.runningClient()
	if err != nil {
		return nil, s.m.mapError(err, w)
	}
	symbols, err := client.WorkspaceSymbols(qctx, params.Query)
	if err != nil {
		return nil, s.m.mapError(fmt.Errorf("workspace symbols: %w", err), w)
	}
	list, truncated := toProtocolSymbols(symbols, "", maxWorkspaceSymbols)
	return protocol.LSPSymbolsResult{Symbols: list, Truncated: truncated}, nil
}

// ---------------------------------------------------------------------------
// Install methods
// ---------------------------------------------------------------------------

// Install implements lsp.install: it starts an unattended install and reports
// progress through lsp.install events.
func (s *Service) Install(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPInstallParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	state, err := s.m.StartInstall(params.Host, params.SpecID)
	if err != nil {
		return nil, s.m.mapError(err, nil)
	}
	return protocol.LSPInstallParamsResult{Install: state}, nil
}

// InstallStatus implements lsp.install.status.
func (s *Service) InstallStatus(_ context.Context, raw json.RawMessage) (any, error) {
	var params protocol.LSPInstallStatusParams
	if err := decodeParams(raw, &params); err != nil {
		return nil, err
	}
	if err := checkHost(params.Host); err != nil {
		return nil, err
	}
	installs := s.m.InstallStates(params.Host, params.SpecID)
	if installs == nil {
		installs = []protocol.LSPInstallState{}
	}
	return protocol.LSPInstallStatusResult{Installs: installs}, nil
}

// ---------------------------------------------------------------------------
// Conversions
// ---------------------------------------------------------------------------

// toLSPPosition converts a wire position to the internal shape.
func toLSPPosition(pos protocol.LSPPosition) lsp.Position {
	return lsp.Position{Line: pos.Line, Character: pos.Character}
}

// toLSPRange converts a wire range to the internal shape.
func toLSPRange(rng protocol.LSPRange) lsp.Range {
	return lsp.Range{Start: toLSPPosition(rng.Start), End: toLSPPosition(rng.End)}
}

// toProtocolTextEdit converts one edit to the wire shape.
func toProtocolTextEdit(edit lsp.TextEdit) protocol.LSPTextEdit {
	return protocol.LSPTextEdit{Range: toProtocolRange(edit.Range), NewText: edit.NewText}
}

// toInternalTextEdit converts one wire edit to the internal shape.
func toInternalTextEdit(edit protocol.LSPTextEdit) lsp.TextEdit {
	return lsp.TextEdit{Range: toLSPRange(edit.Range), NewText: edit.NewText}
}

// toProtocolTextEdits converts a list of edits, returning nil for an empty
// input so omitempty fields stay absent.
func toProtocolTextEdits(edits []lsp.TextEdit) []protocol.LSPTextEdit {
	if len(edits) == 0 {
		return nil
	}
	out := make([]protocol.LSPTextEdit, 0, len(edits))
	for _, edit := range edits {
		out = append(out, toProtocolTextEdit(edit))
	}
	return out
}

// toProtocolCompletionItem converts a completion item, flattening
// documentation and snippet details into fields an editor can consume without
// parsing LSP JSON.
func toProtocolCompletionItem(item lsp.CompletionItem) protocol.LSPCompletionItem {
	out := protocol.LSPCompletionItem{
		Label:               item.Label,
		Kind:                item.Kind,
		Tags:                append([]int(nil), item.Tags...),
		Detail:              lsp.CompletionDetail(item),
		Documentation:       lsp.CompletionDocumentation(item),
		Deprecated:          item.Deprecated,
		Preselect:           item.Preselect,
		SortText:            item.SortText,
		FilterText:          item.FilterText,
		InsertText:          item.InsertText,
		InsertTextFormat:    item.InsertTextFormat,
		Text:                lsp.CompletionText(item),
		Data:                append(json.RawMessage(nil), item.Data...),
		AdditionalTextEdits: toProtocolTextEdits(item.AdditionalTextEdits),
	}
	if snippet, ok := lsp.CompletionSnippetRaw(item); ok {
		out.Snippet = snippet
	}
	if item.LabelDetails.Detail != "" || item.LabelDetails.Description != "" {
		out.LabelDetails = &protocol.LSPCompletionLabelDetails{
			Detail:      item.LabelDetails.Detail,
			Description: item.LabelDetails.Description,
		}
	}
	if edit := completionTextEdit(item.TextEdit); edit != nil {
		out.TextEdit = edit
	}
	return out
}

// completionTextEdit decodes a completion item's text edit, which may be a
// plain TextEdit or an InsertReplaceEdit.
func completionTextEdit(raw json.RawMessage) *protocol.LSPTextEdit {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var plain struct {
		Range   *lsp.Range `json:"range"`
		NewText string     `json:"newText"`
	}
	if err := json.Unmarshal(trimmed, &plain); err == nil && plain.Range != nil {
		edit := protocol.LSPTextEdit{Range: toProtocolRange(*plain.Range), NewText: plain.NewText}
		return &edit
	}
	var insertReplace struct {
		NewText string     `json:"newText"`
		Insert  *lsp.Range `json:"insert"`
		Replace *lsp.Range `json:"replace"`
	}
	if err := json.Unmarshal(trimmed, &insertReplace); err == nil {
		rng := insertReplace.Replace
		if rng == nil {
			rng = insertReplace.Insert
		}
		if rng != nil {
			edit := protocol.LSPTextEdit{Range: toProtocolRange(*rng), NewText: insertReplace.NewText}
			return &edit
		}
	}
	return nil
}

// toInternalCompletionItem converts a wire item back for completion resolve.
func toInternalCompletionItem(item protocol.LSPCompletionItem) lsp.CompletionItem {
	out := lsp.CompletionItem{
		Label:            item.Label,
		Kind:             item.Kind,
		Tags:             append([]int(nil), item.Tags...),
		Detail:           item.Detail,
		Deprecated:       item.Deprecated,
		Preselect:        item.Preselect,
		SortText:         item.SortText,
		FilterText:       item.FilterText,
		InsertText:       item.InsertText,
		InsertTextFormat: item.InsertTextFormat,
		Data:             append(json.RawMessage(nil), item.Data...),
	}
	if out.InsertText == "" && item.Text != "" {
		out.InsertText = item.Text
	}
	if out.InsertTextFormat == 0 && item.Snippet != "" {
		out.InsertTextFormat = 2
	}
	if item.TextEdit != nil {
		if raw, err := json.Marshal(struct {
			Range   lsp.Range `json:"range"`
			NewText string    `json:"newText"`
		}{Range: toLSPRange(item.TextEdit.Range), NewText: item.TextEdit.NewText}); err == nil {
			out.TextEdit = raw
		}
	}
	for _, edit := range item.AdditionalTextEdits {
		out.AdditionalTextEdits = append(out.AdditionalTextEdits, toInternalTextEdit(edit))
	}
	return out
}

// toProtocolLocations converts locations with resolved local paths, capping the
// list and reporting whether anything was dropped.
func toProtocolLocations(locations []lsp.Location, max int) ([]protocol.LSPLocation, bool) {
	truncated := false
	if max > 0 && len(locations) > max {
		locations = locations[:max]
		truncated = true
	}
	out := make([]protocol.LSPLocation, 0, len(locations))
	for _, location := range locations {
		out = append(out, protocol.LSPLocation{
			URI:   location.URI,
			Path:  lsp.PathForURI(location.URI),
			Range: toProtocolRange(location.Range),
		})
	}
	return out, truncated
}

// toProtocolWorkspaceEdit merges the changes and documentChanges forms of a
// WorkspaceEdit into one path-ordered file list and enforces size caps.
func toProtocolWorkspaceEdit(edit lsp.WorkspaceEdit) (protocol.LSPWorkspaceEdit, error) {
	type fileAccumulator struct {
		uri   string
		edits []lsp.TextEdit
	}
	byURI := map[string]*fileAccumulator{}
	order := make([]string, 0, len(edit.Changes))
	add := func(uri string, edits []lsp.TextEdit) error {
		if uri == "" || len(edits) == 0 {
			return nil
		}
		acc, ok := byURI[uri]
		if !ok {
			if len(byURI) >= maxWorkspaceEditFiles {
				return codedError(protocol.CodeInternal, "workspace edit touches too many files", map[string]any{"reason": "workspace_edit_too_large", "max_files": maxWorkspaceEditFiles})
			}
			acc = &fileAccumulator{uri: uri}
			byURI[uri] = acc
			order = append(order, uri)
		}
		acc.edits = append(acc.edits, edits...)
		return nil
	}
	for uri, edits := range edit.Changes {
		if err := add(uri, edits); err != nil {
			return protocol.LSPWorkspaceEdit{}, err
		}
	}
	for _, change := range edit.DocumentChanges {
		if err := add(change.TextDocument.URI, change.Edits); err != nil {
			return protocol.LSPWorkspaceEdit{}, err
		}
	}
	files := make([]protocol.LSPFileEdits, 0, len(order))
	totalEdits := 0
	for _, uri := range order {
		acc := byURI[uri]
		totalEdits += len(acc.edits)
		if totalEdits > maxWorkspaceEditEdits {
			return protocol.LSPWorkspaceEdit{}, codedError(protocol.CodeInternal, "workspace edit has too many text edits", map[string]any{"reason": "workspace_edit_too_large", "max_edits": maxWorkspaceEditEdits})
		}
		item := protocol.LSPFileEdits{
			URI:   uri,
			Path:  lsp.PathForURI(uri),
			Edits: make([]protocol.LSPTextEdit, 0, len(acc.edits)),
		}
		for _, textEdit := range acc.edits {
			item.Edits = append(item.Edits, toProtocolTextEdit(textEdit))
		}
		files = append(files, item)
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].Path != files[j].Path {
			return files[i].Path < files[j].Path
		}
		return files[i].URI < files[j].URI
	})
	return protocol.LSPWorkspaceEdit{Files: files}, nil
}

// toProtocolSymbols converts document or workspace symbols with resolved local
// paths, capping the list.
func toProtocolSymbols(symbols []lsp.Symbol, fallbackURI string, max int) ([]protocol.LSPSymbol, bool) {
	truncated := false
	if max > 0 && len(symbols) > max {
		symbols = symbols[:max]
		truncated = true
	}
	out := make([]protocol.LSPSymbol, 0, len(symbols))
	for _, symbol := range symbols {
		uri := symbol.URI
		if uri == "" {
			uri = fallbackURI
		}
		out = append(out, protocol.LSPSymbol{
			Name:          symbol.Name,
			Detail:        symbol.Detail,
			ContainerName: symbol.ContainerName,
			Kind:          symbol.Kind,
			URI:           uri,
			Path:          lsp.PathForURI(uri),
			Range:         toProtocolRange(symbol.Range),
		})
	}
	return out, truncated
}

// toInternalDiagnostic converts a wire diagnostic back for codeAction context.
func toInternalDiagnostic(item protocol.LSPDiagnostic) lsp.Diagnostic {
	return lsp.Diagnostic{
		Range:    toLSPRange(item.Range),
		Severity: item.Severity,
		Code:     append(json.RawMessage(nil), item.Code...),
		Source:   item.Source,
		Message:  item.Message,
		Tags:     append([]int(nil), item.Tags...),
	}
}

// sortEditsReverse orders edits so they can be applied in one forward pass
// from the end of the document backwards.
func sortEditsReverse(edits []protocol.LSPTextEdit) {
	sort.SliceStable(edits, func(i, j int) bool {
		a, b := edits[i].Range, edits[j].Range
		if a.Start.Line != b.Start.Line {
			return a.Start.Line > b.Start.Line
		}
		if a.Start.Character != b.Start.Character {
			return a.Start.Character > b.Start.Character
		}
		if a.End.Line != b.End.Line {
			return a.End.Line > b.End.Line
		}
		return a.End.Character > b.End.Character
	})
}
