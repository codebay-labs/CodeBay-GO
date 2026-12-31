package app

import (
	"context"
	"encoding/json"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"sync"
	"time"
)

type editorLanguageClient interface {
	DidSave(uri string) error
	DidChange(uri string, version int, text string) error
	DidClose(uri string) error
	Completion(ctx context.Context, uri string, pos lsp.Position) ([]lsp.CompletionItem, error)
	ResolveCompletionItem(ctx context.Context, item lsp.CompletionItem) (lsp.CompletionItem, error)
	Hover(ctx context.Context, uri string, pos lsp.Position) (lsp.Hover, error)
	Definition(ctx context.Context, uri string, pos lsp.Position) ([]lsp.Location, error)
	SignatureHelp(ctx context.Context, uri string, pos lsp.Position) (lsp.Signature, error)
	References(ctx context.Context, uri string, pos lsp.Position, includeDeclaration bool) ([]lsp.Location, error)
	Rename(ctx context.Context, uri string, pos lsp.Position, newName string) (lsp.WorkspaceEdit, error)
	Formatting(ctx context.Context, uri string, options lsp.FormattingOptions) ([]lsp.TextEdit, error)
	CodeActions(ctx context.Context, uri string, at lsp.Range, only []string, diags ...lsp.Diagnostic) ([]lsp.CodeAction, error)
	InlayHints(ctx context.Context, uri string, at lsp.Range) ([]lsp.InlayHint, error)
	DocumentSymbols(ctx context.Context, uri string) ([]lsp.Symbol, error)
	WorkspaceSymbols(ctx context.Context, query string) ([]lsp.Symbol, error)
}

// The UI queues immutable buffer snapshots. Requests flush the latest one before querying.
type rpcDocument struct {
	app                         *App
	host, workspace, path, spec string
	mu                          sync.Mutex
	sendMu                      sync.Mutex
	text                        string
	version, sent               int
	running                     bool
}

func (c *rpcDocument) call(ctx context.Context, method string, params map[string]any, out any) error {
	if params == nil {
		params = map[string]any{}
	}
	params["workspace"] = c.workspace
	params["path"] = c.path
	params["spec_id"] = c.spec
	return c.app.lspRPC(ctx, c.host, method, params, out)
}
func (c *rpcDocument) flush(ctx context.Context) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	v, text, sent := c.version, c.text, c.sent
	c.mu.Unlock()
	if v <= sent {
		return nil
	}
	var out protocol.LSPDocumentChangeResult
	err := c.call(ctx, protocol.MethodLSPDocumentChange, map[string]any{"version": v, "text": text}, &out)
	if err == nil {
		c.mu.Lock()
		c.sent = v
		c.mu.Unlock()
	}
	return err
}
func (c *rpcDocument) query(ctx context.Context, method string, params map[string]any, out any) error {
	if err := c.flush(ctx); err != nil {
		return err
	}
	return c.call(ctx, method, params, out)
}
func (c *rpcDocument) DidChange(_ string, v int, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v <= c.version && text == c.text {
		return nil
	}
	c.version = max(c.version+1, v)
	c.text = text
	if !c.running {
		c.running = true
		go func() {
			for {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err := c.flush(ctx)
				cancel()
				c.mu.Lock()
				done := err != nil || c.sent >= c.version
				if done {
					c.running = false
				}
				c.mu.Unlock()
				if done {
					return
				}
			}
		}()
	}
	return nil
}
func (c *rpcDocument) DidSave(string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.query(ctx, protocol.MethodLSPDocumentSave, nil, nil)
}
func (c *rpcDocument) DidClose(string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.query(ctx, protocol.MethodLSPDocumentClose, nil, nil)
}
func editorEdits(wire []protocol.LSPTextEdit) []lsp.TextEdit {
	var edits []lsp.TextEdit
	for _, e := range wire {
		edits = append(edits, lsp.EditorEdit(e))
	}
	return edits
}
func editorWorkspaceEdit(w protocol.LSPWorkspaceEdit) lsp.WorkspaceEdit {
	out := lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{}}
	for _, f := range w.Files {
		out.Changes[f.URI] = append(out.Changes[f.URI], editorEdits(f.Edits)...)
	}
	return out
}
func editorSymbols(w []protocol.LSPSymbol) []lsp.Symbol {
	var out []lsp.Symbol
	for _, x := range w {
		out = append(out, lsp.Symbol{Name: x.Name, Kind: x.Kind, Detail: x.Detail, URI: x.URI, Range: lsp.EditorRange(x.Range), ContainerName: x.ContainerName})
	}
	return out
}
func editorLocations(w []protocol.LSPLocation) []lsp.Location {
	var out []lsp.Location
	for _, x := range w {
		out = append(out, lsp.Location{URI: x.URI, Range: lsp.EditorRange(x.Range)})
	}
	return out
}
func (c *rpcDocument) Completion(ctx context.Context, uri string, pos lsp.Position) ([]lsp.CompletionItem, error) {
	var r protocol.LSPCompletionResult
	err := c.query(ctx, protocol.MethodLSPCompletion, map[string]any{"position": pos}, &r)
	var items []lsp.CompletionItem
	for _, x := range r.Items {
		items = append(items, lsp.EditorCompletion(x))
	}
	return items, err
}
func (c *rpcDocument) ResolveCompletionItem(ctx context.Context, item lsp.CompletionItem) (lsp.CompletionItem, error) {
	var r protocol.LSPCompletionResolveResult
	err := c.query(ctx, protocol.MethodLSPCompletionResolve, map[string]any{"item": lsp.WireCompletion(item)}, &r)
	return lsp.EditorCompletion(r.Item), err
}
func (c *rpcDocument) Hover(ctx context.Context, uri string, pos lsp.Position) (lsp.Hover, error) {
	var r protocol.LSPHoverResult
	err := c.query(ctx, protocol.MethodLSPHover, map[string]any{"position": pos}, &r)
	raw, _ := json.Marshal(r.Contents)
	return lsp.Hover{Contents: raw}, err
}
func (c *rpcDocument) Definition(ctx context.Context, uri string, pos lsp.Position) ([]lsp.Location, error) {
	var r protocol.LSPLocationsResult
	err := c.query(ctx, protocol.MethodLSPDefinition, map[string]any{"position": pos}, &r)
	return editorLocations(r.Locations), err
}
func (c *rpcDocument) References(ctx context.Context, uri string, pos lsp.Position, includeDeclaration bool) ([]lsp.Location, error) {
	var r protocol.LSPLocationsResult
	err := c.query(ctx, protocol.MethodLSPReferences, map[string]any{"position": pos, "include_declaration": includeDeclaration}, &r)
	return editorLocations(r.Locations), err
}
func (c *rpcDocument) Rename(ctx context.Context, uri string, pos lsp.Position, newName string) (lsp.WorkspaceEdit, error) {
	var r protocol.LSPRenameResult
	err := c.query(ctx, protocol.MethodLSPRename, map[string]any{"position": pos, "new_name": newName}, &r)
	return editorWorkspaceEdit(r.Edit), err
}
func (c *rpcDocument) SignatureHelp(ctx context.Context, uri string, pos lsp.Position) (lsp.Signature, error) {
	var r protocol.LSPSignatureHelpResult
	err := c.query(ctx, protocol.MethodLSPSignatureHelp, map[string]any{"position": pos}, &r)
	return lsp.Signature{Label: r.Label, Parameter: r.Parameter, Documentation: r.Documentation}, err
}
func (c *rpcDocument) Formatting(ctx context.Context, uri string, options lsp.FormattingOptions) ([]lsp.TextEdit, error) {
	var r protocol.LSPFormatResult
	err := c.query(ctx, protocol.MethodLSPFormat, map[string]any{"options": protocol.LSPFormattingOptions{TabSize: options.TabSize, InsertSpaces: &options.InsertSpaces}}, &r)
	return editorEdits(r.Edits), err
}
func (c *rpcDocument) CodeActions(ctx context.Context, uri string, at lsp.Range, only []string, diags ...lsp.Diagnostic) ([]lsp.CodeAction, error) {
	var r protocol.LSPCodeActionResult
	err := c.query(ctx, protocol.MethodLSPCodeAction, map[string]any{"range": at, "only": only, "diagnostics": diags}, &r)
	var out []lsp.CodeAction
	for _, x := range r.Actions {
		a := lsp.CodeAction{Title: x.Title, Kind: x.Kind}
		if x.Edit != nil {
			e := editorWorkspaceEdit(*x.Edit)
			a.Edit = &e
		}
		out = append(out, a)
	}
	return out, err
}
func (c *rpcDocument) InlayHints(ctx context.Context, uri string, at lsp.Range) ([]lsp.InlayHint, error) {
	var r protocol.LSPInlayHintsResult
	err := c.query(ctx, protocol.MethodLSPInlayHints, map[string]any{"range": at}, &r)
	var out []lsp.InlayHint
	c.mu.Lock()
	text := c.text
	c.mu.Unlock()
	for _, x := range r.Hints {
		label, _ := json.Marshal(x.Label)
		h := lsp.InlayHint{Position: lsp.PositionAt(text, clampOffset(x.Offset, len(text))), Label: label}
		if x.Trailing {
			h.Kind = 1
		}
		out = append(out, h)
	}
	return out, err
}
func (c *rpcDocument) DocumentSymbols(ctx context.Context, uri string) ([]lsp.Symbol, error) {
	var r protocol.LSPSymbolsResult
	err := c.query(ctx, protocol.MethodLSPDocumentSymbols, map[string]any{}, &r)
	return editorSymbols(r.Symbols), err
}
func (c *rpcDocument) WorkspaceSymbols(ctx context.Context, query string) ([]lsp.Symbol, error) {
	var r protocol.LSPSymbolsResult
	err := c.query(ctx, protocol.MethodLSPWorkspaceSymbols, map[string]any{"query": query}, &r)
	return editorSymbols(r.Symbols), err
}
