package lspapi

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// --- query fixture helpers --------------------------------------------------

func strPtr(value string) *string {
	return &value
}

func boolPtr(value bool) *bool {
	return &value
}

func docQuery(h *harness, relPath string) protocol.LSPDocumentParams {
	return protocol.LSPDocumentParams{
		Workspace: h.root,
		Path:      filepath.Join(h.root, relPath),
		SpecID:    "fake",
	}
}

// openQueryDoc opens a document through the service and fails the test when
// the daemon rejects it.
func openQueryDoc(t *testing.T, h *harness, relPath, text string) {
	t.Helper()
	h.t = t
	h.openDoc(relPath, 1, text)
}

func decodeRequest[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	return decodeRaw[T](t, raw)
}

// --- completion -------------------------------------------------------------

func TestCompletionQueryAutoSyncAndResolve(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	text := "package main\n\nfunc main() {}\n"

	// A query carrying text opens the shadow document on demand, so the
	// completion request and the document state can never disagree.
	result := mustCall[protocol.LSPCompletionResult](t, h.svc, h.svc.Completion, protocol.LSPCompletionParams{
		LSPDocumentParams: protocol.LSPDocumentParams{
			Workspace: h.root, Path: path, SpecID: "fake", Text: strPtr(text), Version: 1,
		},
		Position: protocol.LSPPosition{Line: 0, Character: 1},
	})
	if len(result.Items) != 2 || result.Truncated {
		t.Fatalf("completion result = %+v", result)
	}
	first := result.Items[0]
	if first.Label != "Printf" || first.Kind != 3 || first.Text != "Printf" {
		t.Fatalf("first completion item = %+v", first)
	}
	if first.Detail != "func Printf(format string, a ...any)" || first.Documentation != "formats values" {
		t.Fatalf("first item docs = %+v", first)
	}
	if first.TextEdit == nil || first.TextEdit.Range.Start != (protocol.LSPPosition{}) ||
		first.TextEdit.Range.End != (protocol.LSPPosition{Line: 0, Character: 1}) || first.TextEdit.NewText != "Printf" {
		t.Fatalf("first item text edit = %+v", first.TextEdit)
	}
	if len(first.AdditionalTextEdits) != 1 || first.AdditionalTextEdits[0].NewText != "import \"fmt\"\n" {
		t.Fatalf("first item additional edits = %+v", first.AdditionalTextEdits)
	}
	if first.LabelDetails == nil || first.LabelDetails.Detail != "(format string)" || first.LabelDetails.Description != "fmt" {
		t.Fatalf("first item label details = %+v", first.LabelDetails)
	}
	if !strings.Contains(string(first.Data), "printf") {
		t.Fatalf("first item data = %s", first.Data)
	}
	second := result.Items[1]
	if second.Label != "Sprintf" || second.Snippet != "Sprintf(${1:format})" || second.InsertTextFormat != 2 {
		t.Fatalf("second completion item = %+v", second)
	}
	if second.Text != "Sprintf(format)" || second.FilterText != "Sprintf" {
		t.Fatalf("second completion text = %+v", second)
	}

	// The document was opened and kept in sync before the request went out.
	eventually(t, 2*time.Second, "query text applied to fake server", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 1 && doc.text == text
	})
	requests := h.fake.requestsOf("textDocument/completion")
	if len(requests) != 1 {
		t.Fatalf("completion requests = %d, want 1", len(requests))
	}
	sent := decodeRequest[struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position lsp.Position `json:"position"`
	}](t, requests[0])
	if sent.TextDocument.URI != uri || sent.Position != (lsp.Position{Line: 0, Character: 1}) {
		t.Fatalf("completion request = %+v", sent)
	}

	// Resolve sends the opaque data back and merges the lazy fields.
	resolved := mustCall[protocol.LSPCompletionResolveResult](t, h.svc, h.svc.CompletionResolve, protocol.LSPCompletionResolveParams{
		Host: "", Workspace: h.root, Path: path, SpecID: "fake", Item: first,
	})
	if resolved.Item.Documentation != "resolved documentation" || resolved.Item.Detail != "resolved detail" {
		t.Fatalf("resolved item = %+v", resolved.Item)
	}
	if len(resolved.Item.AdditionalTextEdits) != 1 || resolved.Item.AdditionalTextEdits[0].NewText != "import \"fmt\"\n" {
		t.Fatalf("resolved additional edits = %+v", resolved.Item.AdditionalTextEdits)
	}
	resolveRequests := h.fake.requestsOf("completionItem/resolve")
	if len(resolveRequests) != 1 {
		t.Fatalf("resolve requests = %d, want 1", len(resolveRequests))
	}
	resolveSent := decodeRequest[struct {
		Label string          `json:"label"`
		Data  json.RawMessage `json:"data"`
	}](t, resolveRequests[0])
	if resolveSent.Label != "Printf" || len(resolveSent.Data) == 0 {
		t.Fatalf("resolve request = %+v", resolveSent)
	}
}

// --- hover, definition, references ------------------------------------------

func TestHoverDefinitionAndReferences(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	openQueryDoc(t, h, "a.go", "package main\n\nfunc main() {}\n")

	hover := mustCall[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Position:          protocol.LSPPosition{Line: 0, Character: 1},
	})
	if !hover.Found || !strings.Contains(hover.Contents, "func main") {
		t.Fatalf("hover result = %+v", hover)
	}
	if hover.Range == nil || hover.Range.Start != (protocol.LSPPosition{}) ||
		hover.Range.End != (protocol.LSPPosition{Line: 0, Character: 4}) {
		t.Fatalf("hover range = %+v", hover.Range)
	}

	definition := mustCall[protocol.LSPLocationsResult](t, h.svc, h.svc.Definition, protocol.LSPDefinitionParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Position:          protocol.LSPPosition{Line: 0, Character: 1},
	})
	if len(definition.Locations) != 1 || definition.Truncated {
		t.Fatalf("definition result = %+v", definition)
	}
	location := definition.Locations[0]
	if location.URI != "file:///fallback.go" || location.Path != lsp.PathForURI("file:///fallback.go") {
		t.Fatalf("definition location = %+v", location)
	}
	if location.Range.Start != (protocol.LSPPosition{Line: 2, Character: 0}) ||
		location.Range.End != (protocol.LSPPosition{Line: 2, Character: 5}) {
		t.Fatalf("definition range = %+v", location.Range)
	}
	defRequests := h.fake.requestsOf("textDocument/definition")
	if len(defRequests) != 1 {
		t.Fatalf("definition requests = %d, want 1", len(defRequests))
	}
	sentDef := decodeRequest[struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}](t, defRequests[0])
	if sentDef.TextDocument.URI != lsp.DocumentURI(path) {
		t.Fatalf("definition request = %+v", sentDef)
	}

	references := mustCall[protocol.LSPLocationsResult](t, h.svc, h.svc.References, protocol.LSPReferencesParams{
		LSPDocumentParams:  docQuery(h, "a.go"),
		Position:           protocol.LSPPosition{Line: 0, Character: 1},
		IncludeDeclaration: true,
	})
	if len(references.Locations) != 2 || references.Truncated {
		t.Fatalf("references result = %+v", references)
	}
	if references.Locations[0].Path != lsp.PathForURI("file:///same.go") ||
		references.Locations[0].Range.Start.Line != 1 ||
		references.Locations[1].Path != lsp.PathForURI("file:///other.go") ||
		references.Locations[1].Range.Start.Line != 4 {
		t.Fatalf("reference locations = %+v", references.Locations)
	}
	refRequests := h.fake.requestsOf("textDocument/references")
	if len(refRequests) != 1 {
		t.Fatalf("reference requests = %d, want 1", len(refRequests))
	}
	sentRefs := decodeRequest[struct {
		Context struct {
			IncludeDeclaration bool `json:"includeDeclaration"`
		} `json:"context"`
	}](t, refRequests[0])
	if !sentRefs.Context.IncludeDeclaration {
		t.Fatalf("references request lost includeDeclaration: %s", refRequests[0])
	}
}

// --- rename -----------------------------------------------------------------

func TestRenameMergesWorkspaceEdit(t *testing.T) {
	h := newHarness(t)
	h.openDoc("a.go", 1, "package main\n")

	result := mustCall[protocol.LSPRenameResult](t, h.svc, h.svc.Rename, protocol.LSPRenameParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Position:          protocol.LSPPosition{Line: 0, Character: 1},
		NewName:           "Renamed",
	})
	if len(result.Edit.Files) != 2 {
		t.Fatalf("rename files = %+v", result.Edit.Files)
	}
	// Files are sorted by path: /other.go (documentChanges) before /same.go
	// (changes), proving both wire forms were merged.
	other := result.Edit.Files[0]
	if other.Path != lsp.PathForURI("file:///other.go") || len(other.Edits) != 1 || other.Edits[0].NewText != "Renamed" {
		t.Fatalf("other.go edits = %+v", other)
	}
	same := result.Edit.Files[1]
	if same.Path != lsp.PathForURI("file:///same.go") || len(same.Edits) != 1 || same.Edits[0].NewText != "Renamed" {
		t.Fatalf("same.go edits = %+v", same)
	}
	if same.Edits[0].Range.Start != (protocol.LSPPosition{Line: 1, Character: 0}) {
		t.Fatalf("same.go edit range = %+v", same.Edits[0].Range)
	}
	requests := h.fake.requestsOf("textDocument/rename")
	if len(requests) != 1 {
		t.Fatalf("rename requests = %d, want 1", len(requests))
	}
	sent := decodeRequest[struct {
		NewName string `json:"newName"`
	}](t, requests[0])
	if sent.NewName != "Renamed" {
		t.Fatalf("rename request newName = %q", sent.NewName)
	}

	// An empty new name never reaches the server.
	_, err := call[protocol.LSPRenameResult](t, h.svc, h.svc.Rename, protocol.LSPRenameParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Position:          protocol.LSPPosition{Line: 0, Character: 1},
		NewName:           "   ",
	})
	pe := wantErrorCode(t, err, protocol.CodeInvalidParams)
	if !strings.Contains(pe.Message, "new_name") {
		t.Fatalf("rename validation error = %v", pe)
	}
	if got := len(h.fake.requestsOf("textDocument/rename")); got != 1 {
		t.Fatalf("invalid rename reached the server: requests = %d", got)
	}
}

// --- formatting -------------------------------------------------------------

func TestFormatDocumentRangeAndOptions(t *testing.T) {
	h := newHarness(t)
	openQueryDoc(t, h, "a.go", "package main\n\nfunc main() {}\n")

	full := mustCall[protocol.LSPFormatResult](t, h.svc, h.svc.Format, protocol.LSPFormatParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(full.Edits) != 1 || full.Edits[0].NewText != "package main" {
		t.Fatalf("format result = %+v", full)
	}
	requests := h.fake.requestsOf("textDocument/formatting")
	if len(requests) != 1 {
		t.Fatalf("formatting requests = %d, want 1", len(requests))
	}
	sent := decodeRequest[struct {
		Options struct {
			TabSize      int  `json:"tabSize"`
			InsertSpaces bool `json:"insertSpaces"`
		} `json:"options"`
	}](t, requests[0])
	if sent.Options.TabSize != 4 || !sent.Options.InsertSpaces {
		t.Fatalf("default formatting options = %+v", sent.Options)
	}

	// Explicit options are passed through (tab size is clamped to 32).
	_, err := call[protocol.LSPFormatResult](t, h.svc, h.svc.Format, protocol.LSPFormatParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Options:           &protocol.LSPFormattingOptions{TabSize: 100, InsertSpaces: boolPtr(false)},
	})
	if err != nil {
		t.Fatalf("format with options: %v", err)
	}
	requests = h.fake.requestsOf("textDocument/formatting")
	if len(requests) != 2 {
		t.Fatalf("formatting requests = %d, want 2", len(requests))
	}
	sent = decodeRequest[struct {
		Options struct {
			TabSize      int  `json:"tabSize"`
			InsertSpaces bool `json:"insertSpaces"`
		} `json:"options"`
	}](t, requests[1])
	if sent.Options.TabSize != 32 || sent.Options.InsertSpaces {
		t.Fatalf("explicit formatting options = %+v", sent.Options)
	}

	// Omitting insert_spaces keeps the daemon default (true) while a zero tab
	// size falls back to four.
	_, err = call[protocol.LSPFormatResult](t, h.svc, h.svc.Format, protocol.LSPFormatParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Options:           &protocol.LSPFormattingOptions{TabSize: 0},
	})
	if err != nil {
		t.Fatalf("format with partial options: %v", err)
	}
	requests = h.fake.requestsOf("textDocument/formatting")
	if len(requests) != 3 {
		t.Fatalf("formatting requests = %d, want 3", len(requests))
	}
	sent = decodeRequest[struct {
		Options struct {
			TabSize      int  `json:"tabSize"`
			InsertSpaces bool `json:"insertSpaces"`
		} `json:"options"`
	}](t, requests[2])
	if sent.Options.TabSize != 4 || !sent.Options.InsertSpaces {
		t.Fatalf("partial formatting options = %+v", sent.Options)
	}

	// A range selects textDocument/rangeFormatting.
	ranged := mustCall[protocol.LSPFormatResult](t, h.svc, h.svc.Format, protocol.LSPFormatParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Range: &protocol.LSPRange{
			Start: protocol.LSPPosition{Line: 0, Character: 0},
			End:   protocol.LSPPosition{Line: 0, Character: 1},
		},
	})
	if len(ranged.Edits) != 1 || ranged.Edits[0].NewText != "P" {
		t.Fatalf("range format result = %+v", ranged)
	}
	if got := len(h.fake.requestsOf("textDocument/rangeFormatting")); got != 1 {
		t.Fatalf("range formatting requests = %d, want 1", got)
	}

	// Edits come back in reverse-application order.
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "textDocument/formatting" {
			return []map[string]any{
				{"range": testRange(lsp.Position{Line: 0, Character: 0}, lsp.Position{Line: 0, Character: 1}), "newText": "first"},
				{"range": testRange(lsp.Position{Line: 2, Character: 0}, lsp.Position{Line: 2, Character: 1}), "newText": "last"},
			}, true
		}
		return nil, false
	})
	reversed := mustCall[protocol.LSPFormatResult](t, h.svc, h.svc.Format, protocol.LSPFormatParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(reversed.Edits) != 2 || reversed.Edits[0].Range.Start.Line != 2 || reversed.Edits[1].Range.Start.Line != 0 {
		t.Fatalf("reverse-ordered edits = %+v", reversed.Edits)
	}
}

// --- code actions -----------------------------------------------------------

func TestCodeActionFiltersAndForwardsContext(t *testing.T) {
	h := newHarness(t)
	openQueryDoc(t, h, "a.go", "package main\n\nfunc main() {}\n")

	result := mustCall[protocol.LSPCodeActionResult](t, h.svc, h.svc.CodeAction, protocol.LSPCodeActionParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Range: protocol.LSPRange{
			Start: protocol.LSPPosition{Line: 0, Character: 0},
			End:   protocol.LSPPosition{Line: 0, Character: 1},
		},
		Only: []string{"source.organizeImports"},
		Diagnostics: []protocol.LSPDiagnostic{{
			Range:    protocol.LSPRange{Start: protocol.LSPPosition{Line: 0, Character: 0}, End: protocol.LSPPosition{Line: 0, Character: 1}},
			Severity: 1,
			Source:   "fake-lsp",
			Message:  "bad thing",
			Code:     json.RawMessage(`"E1"`),
		}},
	})
	if len(result.Actions) != 1 || result.Truncated {
		t.Fatalf("code actions = %+v", result)
	}
	action := result.Actions[0]
	if action.Title != "Fix it" || action.Kind != "quickfix" || action.Edit == nil {
		t.Fatalf("code action = %+v", action)
	}
	if len(action.Edit.Files) != 1 || action.Edit.Files[0].Path != lsp.PathForURI("file:///same.go") ||
		len(action.Edit.Files[0].Edits) != 1 || action.Edit.Files[0].Edits[0].NewText != "fixed" {
		t.Fatalf("code action edit = %+v", action.Edit)
	}

	requests := h.fake.requestsOf("textDocument/codeAction")
	if len(requests) != 1 {
		t.Fatalf("codeAction requests = %d, want 1", len(requests))
	}
	sent := decodeRequest[struct {
		Context struct {
			Only        []string `json:"only"`
			Diagnostics []struct {
				Message  string          `json:"message"`
				Severity int             `json:"severity"`
				Code     json.RawMessage `json:"code"`
			} `json:"diagnostics"`
		} `json:"context"`
	}](t, requests[0])
	if len(sent.Context.Only) != 1 || sent.Context.Only[0] != "source.organizeImports" {
		t.Fatalf("codeAction only = %+v", sent.Context.Only)
	}
	if len(sent.Context.Diagnostics) != 1 || sent.Context.Diagnostics[0].Message != "bad thing" ||
		sent.Context.Diagnostics[0].Severity != 1 || string(sent.Context.Diagnostics[0].Code) != `"E1"` {
		t.Fatalf("codeAction diagnostics = %+v", sent.Context.Diagnostics)
	}
}

// --- inlay hints and signature help -----------------------------------------

func TestInlayHintsAndSignatureHelp(t *testing.T) {
	h := newHarness(t)
	text := "package main\n\nfunc main() {}\n"
	openQueryDoc(t, h, "a.go", text)

	hints := mustCall[protocol.LSPInlayHintsResult](t, h.svc, h.svc.InlayHints, protocol.LSPInlayHintsParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Range: protocol.LSPRange{
			Start: protocol.LSPPosition{Line: 0, Character: 0},
			End:   protocol.LSPPosition{Line: 2, Character: 0},
		},
	})
	if len(hints.Hints) != 2 {
		t.Fatalf("inlay hints = %+v", hints.Hints)
	}
	if hints.Hints[0].Offset != 1 || hints.Hints[0].Label != " : int " || !hints.Hints[0].Trailing {
		t.Fatalf("first inlay hint = %+v", hints.Hints[0])
	}
	if hints.Hints[1].Offset != 0 || hints.Hints[1].Label != "x:" || hints.Hints[1].Trailing {
		t.Fatalf("second inlay hint = %+v", hints.Hints[1])
	}
	sentRange := decodeRequest[struct {
		Range struct {
			Start lsp.Position `json:"start"`
			End   lsp.Position `json:"end"`
		} `json:"range"`
	}](t, h.fake.requestsOf("textDocument/inlayHint")[0])
	if sentRange.Range.Start != (lsp.Position{}) || sentRange.Range.End != (lsp.Position{Line: 2, Character: 0}) {
		t.Fatalf("inlay hint range = %+v", sentRange.Range)
	}

	signature := mustCall[protocol.LSPSignatureHelpResult](t, h.svc, h.svc.SignatureHelp, protocol.LSPSignatureHelpParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Position:          protocol.LSPPosition{Line: 0, Character: 4},
	})
	if !signature.Found || signature.Label != "func f(a int, b string)" || signature.Parameter != "b string" {
		t.Fatalf("signature help = %+v", signature)
	}
	if !strings.Contains(signature.Documentation, "f does things") {
		t.Fatalf("signature documentation = %q", signature.Documentation)
	}
}

// --- symbols ----------------------------------------------------------------

func TestDocumentAndWorkspaceSymbols(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	openQueryDoc(t, h, "a.go", "package main\n\nfunc main() {}\n")

	document := mustCall[protocol.LSPSymbolsResult](t, h.svc, h.svc.DocumentSymbols, protocol.LSPDocumentSymbolsParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(document.Symbols) != 2 || document.Truncated {
		t.Fatalf("document symbols = %+v", document)
	}
	main := document.Symbols[0]
	if main.Name != "main" || main.Detail != "func main()" || main.Kind != 12 || main.ContainerName != "" {
		t.Fatalf("main symbol = %+v", main)
	}
	if main.URI != lsp.DocumentURI(path) || main.Path != path ||
		main.Range.Start != (protocol.LSPPosition{Line: 0, Character: 5}) ||
		main.Range.End != (protocol.LSPPosition{Line: 0, Character: 9}) {
		t.Fatalf("main symbol location = %+v", main)
	}
	helper := document.Symbols[1]
	if helper.Name != "helper" || helper.ContainerName != "main" ||
		helper.Range.Start != (protocol.LSPPosition{Line: 2, Character: 5}) {
		t.Fatalf("helper symbol = %+v", helper)
	}

	// Workspace symbols work against a running workspace without an open
	// document and forward the query.
	workspace := mustCall[protocol.LSPSymbolsResult](t, h.svc, h.svc.WorkspaceSymbols, protocol.LSPWorkspaceSymbolsParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: path, SpecID: "fake"},
		Query:             "Foo",
	})
	if len(workspace.Symbols) != 2 {
		t.Fatalf("workspace symbols = %+v", workspace)
	}
	if workspace.Symbols[0].Name != "Foo" || workspace.Symbols[0].ContainerName != "pkg" ||
		workspace.Symbols[1].Name != "Bar" || workspace.Symbols[1].Path != lsp.PathForURI("file:///workspace.go") {
		t.Fatalf("workspace symbol rows = %+v", workspace.Symbols)
	}
	sentQuery := decodeRequest[struct {
		Query string `json:"query"`
	}](t, h.fake.requestsOf("workspace/symbol")[0])
	if sentQuery.Query != "Foo" {
		t.Fatalf("workspace symbol query = %q", sentQuery.Query)
	}
}

// --- query sync and validation ----------------------------------------------

func TestQueryAutoSyncAndErrorMapping(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	uri := lsp.DocumentURI(path)
	v1 := "package main\n"
	v2 := "package main\n\nfunc main() {}\n"

	// A query with text opens the shadow document.
	hover := mustCall[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{
			Workspace: h.root, Path: path, SpecID: "fake", Text: strPtr(v1), Version: 1,
		},
		Position: protocol.LSPPosition{Line: 0, Character: 0},
	})
	if !hover.Found {
		t.Fatalf("hover on auto-opened doc = %+v", hover)
	}
	eventually(t, 2*time.Second, "auto-opened document", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 1 && doc.text == v1
	})

	// A later query with new text advances the shadow version first, even
	// when the reported version is stale: query text is authoritative.
	mustCall[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{
			Workspace: h.root, Path: path, SpecID: "fake", Text: strPtr(v2), Version: 0,
		},
		Position: protocol.LSPPosition{Line: 0, Character: 0},
	})
	eventually(t, 2*time.Second, "query text advanced shadow version", func() bool {
		doc, ok := h.fake.latestDoc(uri)
		return ok && doc.version == 2 && doc.text == v2
	})

	// Queries without text require an already open document.
	unopened := filepath.Join(h.root, "unopened.go")
	_, err := call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: unopened, SpecID: "fake"},
		Position:          protocol.LSPPosition{},
	})
	pe := wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "document_not_open" {
		t.Fatalf("unopened document reason = %q", reason)
	}

	// A workspace that is not open is not started by a query.
	_, err = call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{
			Workspace: h.root2, Path: filepath.Join(h.root2, "b.py"), SpecID: "fake2",
		},
		Position: protocol.LSPPosition{},
	})
	pe = wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "workspace_not_open" {
		t.Fatalf("closed workspace reason = %q", reason)
	}

	// Non-local hosts, relative paths, paths outside the workspace and
	// unknown servers are rejected before any process work happens.
	_, err = call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Host: "devbox", Workspace: h.root, Path: path, SpecID: "fake"},
	})
	wantErrorCode(t, err, protocol.CodeHostUnavailable)

	_, err = call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: "a.go", SpecID: "fake"},
	})
	wantErrorCode(t, err, protocol.CodeInvalidParams)

	_, err = call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: filepath.Join(h.root2, "b.py"), SpecID: "fake"},
	})
	wantErrorCode(t, err, protocol.CodeInvalidParams)

	_, err = call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: path, SpecID: "ghost"},
	})
	pe = wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "unknown_server" {
		t.Fatalf("unknown server reason = %q", reason)
	}

	// A closed manager answers not_found instead of panicking.
	h.mgr.Close()
	_, err = call[protocol.LSPHoverResult](t, h.svc, h.svc.Hover, protocol.LSPHoverParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	pe = wantErrorCode(t, err, protocol.CodeNotFound)
	if reason := errorReason(t, pe); reason != "workspace_closed" {
		t.Fatalf("closed manager reason = %q", reason)
	}
}

// --- truncation caps --------------------------------------------------------

func TestQueryResultCaps(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	openQueryDoc(t, h, "a.go", "package main\n")

	// Completion items are capped at 2000.
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "textDocument/completion" {
			items := make([]map[string]any, maxCompletions+5)
			for i := range items {
				items[i] = map[string]any{"label": fmt.Sprintf("item%d", i)}
			}
			return items, true
		}
		return nil, false
	})
	completions := mustCall[protocol.LSPCompletionResult](t, h.svc, h.svc.Completion, protocol.LSPCompletionParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(completions.Items) != maxCompletions || !completions.Truncated {
		t.Fatalf("completion cap = %d truncated=%v", len(completions.Items), completions.Truncated)
	}

	// Definitions and references are capped as well.
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		switch method {
		case "textDocument/definition":
			locations := make([]map[string]any, maxDefinitions+5)
			for i := range locations {
				locations[i] = map[string]any{
					"uri":   "file:///many.go",
					"range": testRange(lsp.Position{Line: i}, lsp.Position{Line: i, Character: 1}),
				}
			}
			return locations, true
		case "textDocument/references":
			locations := make([]map[string]any, maxReferences+5)
			for i := range locations {
				locations[i] = map[string]any{
					"uri":   "file:///many.go",
					"range": testRange(lsp.Position{Line: i}, lsp.Position{Line: i, Character: 1}),
				}
			}
			return locations, true
		}
		return nil, false
	})
	definitions := mustCall[protocol.LSPLocationsResult](t, h.svc, h.svc.Definition, protocol.LSPDefinitionParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(definitions.Locations) != maxDefinitions || !definitions.Truncated {
		t.Fatalf("definition cap = %d truncated=%v", len(definitions.Locations), definitions.Truncated)
	}
	references := mustCall[protocol.LSPLocationsResult](t, h.svc, h.svc.References, protocol.LSPReferencesParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(references.Locations) != maxReferences || !references.Truncated {
		t.Fatalf("reference cap = %d truncated=%v", len(references.Locations), references.Truncated)
	}

	// Workspace symbols are capped at 120.
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "workspace/symbol" {
			symbols := make([]map[string]any, maxWorkspaceSymbols+10)
			for i := range symbols {
				symbols[i] = map[string]any{
					"name": fmt.Sprintf("Sym%d", i),
					"kind": 12,
					"location": map[string]any{
						"uri":   "file:///workspace.go",
						"range": testRange(lsp.Position{Line: i}, lsp.Position{Line: i, Character: 1}),
					},
				}
			}
			return symbols, true
		}
		return nil, false
	})
	symbols := mustCall[protocol.LSPSymbolsResult](t, h.svc, h.svc.WorkspaceSymbols, protocol.LSPWorkspaceSymbolsParams{
		LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: path, SpecID: "fake"},
	})
	if len(symbols.Symbols) != maxWorkspaceSymbols || !symbols.Truncated {
		t.Fatalf("workspace symbol cap = %d truncated=%v", len(symbols.Symbols), symbols.Truncated)
	}

	// Code actions without a command-only fallback are capped at 500.
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "textDocument/codeAction" {
			actions := make([]map[string]any, maxCodeActions+5)
			for i := range actions {
				actions[i] = map[string]any{
					"title": fmt.Sprintf("Fix %d", i),
					"kind":  "quickfix",
					"edit": map[string]any{"changes": map[string]any{
						"file:///same.go": []map[string]any{{
							"range":   testRange(lsp.Position{}, lsp.Position{Character: 1}),
							"newText": "x",
						}},
					}},
				}
			}
			return actions, true
		}
		return nil, false
	})
	actions := mustCall[protocol.LSPCodeActionResult](t, h.svc, h.svc.CodeAction, protocol.LSPCodeActionParams{
		LSPDocumentParams: docQuery(h, "a.go"),
	})
	if len(actions.Actions) != maxCodeActions || !actions.Truncated {
		t.Fatalf("code action cap = %d truncated=%v", len(actions.Actions), actions.Truncated)
	}

	// Inlay hints are capped at 2000.
	h.fake.setRespond(func(method string, params json.RawMessage) (any, bool) {
		if method == "textDocument/inlayHint" {
			hints := make([]map[string]any, maxInlayHints+5)
			for i := range hints {
				hints[i] = map[string]any{
					"position": map[string]any{"line": 0, "character": 0},
					"label":    fmt.Sprintf("h%d", i),
				}
			}
			return hints, true
		}
		return nil, false
	})
	hints := mustCall[protocol.LSPInlayHintsResult](t, h.svc, h.svc.InlayHints, protocol.LSPInlayHintsParams{
		LSPDocumentParams: docQuery(h, "a.go"),
		Range: protocol.LSPRange{
			Start: protocol.LSPPosition{},
			End:   protocol.LSPPosition{Line: 0, Character: 4},
		},
	})
	if len(hints.Hints) != maxInlayHints {
		t.Fatalf("inlay hint cap = %d", len(hints.Hints))
	}
}

// --- concurrency ------------------------------------------------------------

func TestConcurrentQueries(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(h.root, "a.go")
	openQueryDoc(t, h, "a.go", "package main\n\nfunc main() {}\n")

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			raw, err := json.Marshal(protocol.LSPHoverParams{
				LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: path, SpecID: "fake"},
				Position:          protocol.LSPPosition{Line: 0, Character: 0},
			})
			if err != nil {
				errs <- err
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := h.svc.Hover(ctx, raw); err != nil {
				errs <- fmt.Errorf("hover %d: %w", index, err)
			}
		}(i)
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			raw, err := json.Marshal(protocol.LSPCompletionParams{
				LSPDocumentParams: protocol.LSPDocumentParams{Workspace: h.root, Path: path, SpecID: "fake"},
				Position:          protocol.LSPPosition{Line: 0, Character: 0},
			})
			if err != nil {
				errs <- err
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := h.svc.Completion(ctx, raw); err != nil {
				errs <- fmt.Errorf("completion %d: %w", index, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent query failed: %v", err)
	}
	if got := len(h.fake.requestsOf("textDocument/hover")); got != workers {
		t.Fatalf("hover requests = %d, want %d", got, workers)
	}
	if got := len(h.fake.requestsOf("textDocument/completion")); got != workers {
		t.Fatalf("completion requests = %d, want %d", got, workers)
	}
}
