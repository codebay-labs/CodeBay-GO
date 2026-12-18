// Package lsp speaks the Language Server Protocol over a server's stdio.
// It carries only what the editor uses: completions, hovers, definitions,
// formatting and diagnostics. A server is the user's own executable; this
// package starts it in the workspace and speaks JSON-RPC with it.
package lsp

import (
	"encoding/json"
	"fmt"
)

// Position is a place in a text as LSP counts it: a zero-based line and a
// character offset in UTF-16 code units.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range is a run of text between two positions, the end exclusive.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Location is a range in a document identified by URI.
type Location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

// LocationLink is a definition a server can send instead of a Location: the
// target's whole range and the name worth selecting in it.
type LocationLink struct {
	TargetURI            string `json:"targetUri"`
	TargetRange          Range  `json:"targetRange"`
	TargetSelectionRange Range  `json:"targetSelectionRange"`
}

// TextEdit replaces a range with new text.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// FormattingOptions are how a document is formatted: the tab width and
// whether indentation is spaces.
type FormattingOptions struct {
	TabSize      int  `json:"tabSize"`
	InsertSpaces bool `json:"insertSpaces"`
}

// MarkupContent is text a server sends with a kind, usually "markdown".
type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// MarkedString is a deprecated way a hover carries a value: either a plain
// string or a language-tagged code block.
type MarkedString struct {
	Language string
	Value    string
}

// CompletionItem is one completion a server offers. The fields the editor
// does not use (commands, commit characters, tags) are left to JSON.
type CompletionItem struct {
	Label               string          `json:"label"`
	Kind                int             `json:"kind,omitempty"`
	Tags                []int           `json:"tags,omitempty"`
	Detail              string          `json:"detail,omitempty"`
	Documentation       json.RawMessage `json:"documentation,omitempty"`
	Deprecated          bool            `json:"deprecated,omitempty"`
	Preselect           bool            `json:"preselect,omitempty"`
	SortText            string          `json:"sortText,omitempty"`
	FilterText          string          `json:"filterText,omitempty"`
	InsertText          string          `json:"insertText,omitempty"`
	InsertTextFormat    int             `json:"insertTextFormat,omitempty"`
	TextEdit            json.RawMessage `json:"textEdit,omitempty"`
	AdditionalTextEdits []TextEdit      `json:"additionalTextEdits,omitempty"`
	Data                json.RawMessage `json:"data,omitempty"`
	LabelDetails        struct {
		Detail      string `json:"detail,omitempty"`
		Description string `json:"description,omitempty"`
	} `json:"labelDetails,omitempty"`
}

// ContentChange is one incremental (Range != nil) or full-text change for
// textDocument/didChange.
type ContentChange struct {
	Range *Range `json:"range,omitempty"`
	Text  string `json:"text"`
}

// InlayHint is an inline type or parameter-name annotation returned by
// textDocument/inlayHint.
type InlayHint struct {
	Position     Position        `json:"position"`
	Label        json.RawMessage `json:"label"`
	Kind         int             `json:"kind,omitempty"`
	PaddingLeft  bool            `json:"paddingLeft,omitempty"`
	PaddingRight bool            `json:"paddingRight,omitempty"`
}

// Symbol is a flattened document or workspace symbol for outline / navigation.
type Symbol struct {
	Name          string
	Detail        string
	ContainerName string
	Kind          int
	URI           string
	Range         Range
}

// CompletionList is a completion answer with its items.
type CompletionList struct {
	IsIncomplete bool             `json:"isIncomplete"`
	Items        []CompletionItem `json:"items"`
}

// InsertReplaceEdit is a completion's text edit in the newer shape.
type InsertReplaceEdit struct {
	NewText string `json:"newText"`
	Insert  Range  `json:"insert"`
	Replace Range  `json:"replace"`
}

// Hover is what a server knows about a place in the text.
type Hover struct {
	Contents json.RawMessage `json:"contents"`
	Range    *Range          `json:"range,omitempty"`
}

// SignatureHelp is a server's answer for the call the caret is in: its
// signatures, which one applies, and which parameter is being typed.
type SignatureHelp struct {
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature,omitempty"`
	ActiveParameter *int                   `json:"activeParameter,omitempty"`
}

// SignatureInformation is one signature a server offers.
type SignatureInformation struct {
	Label           string                 `json:"label"`
	Documentation   json.RawMessage        `json:"documentation,omitempty"`
	Parameters      []ParameterInformation `json:"parameters,omitempty"`
	ActiveParameter *int                   `json:"activeParameter,omitempty"`
}

// ParameterInformation is one parameter of a signature. Its label is either
// a string or the [start, end] offsets of it in the signature's label.
type ParameterInformation struct {
	Label         json.RawMessage `json:"label"`
	Documentation json.RawMessage `json:"documentation,omitempty"`
}

// Signature is the parameter hint the editor shows: the signature, the
// parameter being typed, and the signature's documentation.
type Signature struct {
	Label         string
	Parameter     string
	Documentation string
}

// CodeAction is one fix a server offers: a workspace edit the editor applies
// itself, or a command it would have to run (which this client skips).
type CodeAction struct {
	Title string         `json:"title"`
	Kind  string         `json:"kind,omitempty"`
	Edit  *WorkspaceEdit `json:"edit,omitempty"`
}

// WorkspaceEdit is the edits a rename applies, by document URI or grouped
// in documentChanges. File operations are skipped by the caller.
type WorkspaceEdit struct {
	Changes         map[string][]TextEdit `json:"changes,omitempty"`
	DocumentChanges []TextDocumentEdit    `json:"documentChanges,omitempty"`
}

// TextDocumentEdit is one document's edits in a WorkspaceEdit.
type TextDocumentEdit struct {
	TextDocument struct {
		URI     string `json:"uri"`
		Version *int   `json:"version,omitempty"`
	} `json:"textDocument"`
	Edits []TextEdit `json:"edits"`
}

// Diagnostic is one problem a server reports.
type Diagnostic struct {
	Range    Range           `json:"range"`
	Severity int             `json:"severity,omitempty"`
	Code     json.RawMessage `json:"code,omitempty"`
	Source   string          `json:"source,omitempty"`
	Message  string          `json:"message"`
	Tags     []int           `json:"tags,omitempty"`
}

// PublishDiagnosticsParams is the notification a server sends after it has
// checked a document.
type PublishDiagnosticsParams struct {
	URI         string       `json:"uri"`
	Version     *int         `json:"version,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
}

// InitializeParams is what the client tells a server when it starts.
type InitializeParams struct {
	ProcessID          int                `json:"processId"`
	ClientInfo         ClientInfo         `json:"clientInfo"`
	RootPath           string             `json:"rootPath,omitempty"`
	RootURI            string             `json:"rootUri"`
	Capabilities       ClientCapabilities `json:"capabilities"`
	InitializationOpts map[string]any     `json:"initializationOptions,omitempty"`
	WorkspaceFolders   []WorkspaceFolder  `json:"workspaceFolders,omitempty"`
}

// ClientInfo names this client to the server.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// WorkspaceFolder is a root a server indexes.
type WorkspaceFolder struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

// ClientCapabilities says what this client understands. The map shape keeps
// optional capability fields that this package does not model out of the way.
type ClientCapabilities map[string]any

// InitializeResult is the part of a server's answer the client uses.
type InitializeResult struct {
	Capabilities ServerCapabilities `json:"capabilities"`
	ServerInfo   struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"serverInfo"`
}

// ServerCapabilities is what a server can do, as far as the editor checks.
type ServerCapabilities struct {
	PositionEncoding string `json:"positionEncoding,omitempty"`
	// OffsetEncoding is clangd's older spelling, sent as an array.
	OffsetEncoding     []string        `json:"offsetEncoding,omitempty"`
	TextDocumentSync   json.RawMessage `json:"textDocumentSync,omitempty"`
	CompletionProvider *struct {
		TriggerCharacters []string `json:"triggerCharacters"`
		ResolveProvider   bool     `json:"resolveProvider,omitempty"`
	} `json:"completionProvider,omitempty"`
	HoverProvider              json.RawMessage `json:"hoverProvider,omitempty"`
	DefinitionProvider         json.RawMessage `json:"definitionProvider,omitempty"`
	DocumentFormattingProvider json.RawMessage `json:"documentFormattingProvider,omitempty"`
	SignatureHelpProvider      json.RawMessage `json:"signatureHelpProvider,omitempty"`
	ReferencesProvider         json.RawMessage `json:"referencesProvider,omitempty"`
	RenameProvider             json.RawMessage `json:"renameProvider,omitempty"`
	InlayHintProvider          json.RawMessage `json:"inlayHintProvider,omitempty"`
	DocumentSymbolProvider     json.RawMessage `json:"documentSymbolProvider,omitempty"`
	WorkspaceSymbolProvider    json.RawMessage `json:"workspaceSymbolProvider,omitempty"`
}

// SyncKind returns the server's textDocumentSync kind: 1 (Full) or 2 (Incremental).
func (sc ServerCapabilities) SyncKind() int {
	if len(sc.TextDocumentSync) == 0 || string(sc.TextDocumentSync) == "null" {
		return 1
	}
	var kind int
	if err := json.Unmarshal(sc.TextDocumentSync, &kind); err == nil {
		return kind
	}
	var opts struct {
		Change int `json:"change"`
	}
	if err := json.Unmarshal(sc.TextDocumentSync, &opts); err == nil && opts.Change > 0 {
		return opts.Change
	}
	return 1
}

// HasInlayHints reports whether the server advertised textDocument/inlayHint.
func (sc ServerCapabilities) HasInlayHints() bool {
	if len(sc.InlayHintProvider) == 0 {
		return false
	}
	s := string(sc.InlayHintProvider)
	return s != "null" && s != "false"
}

// wireMessage is one JSON-RPC message in either direction.
type wireMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *wireError      `json:"error,omitempty"`
}

type wireError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *wireError) Error() string {
	return fmt.Sprintf("lsp: %s (code %d)", e.Message, e.Code)
}

// DocumentURI turns an absolute path into the file URI LSP uses. It is
// deliberately simple: paths with characters outside the URI set are escaped
// by url.URL.
func DocumentURI(path string) string {
	return fileURI(path)
}
