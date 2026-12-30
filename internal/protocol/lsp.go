package protocol

import "encoding/json"

// Language server states reported by lsp.status and the lsp.status event.
const (
	LSPStateStarting   = "starting"
	LSPStateRunning    = "running"
	LSPStateRestarting = "restarting"
	LSPStateStopped    = "stopped"
	LSPStateCrashed    = "crashed"
	LSPStateFailed     = "failed"
)

// Installation states reported by lsp.install / lsp.install.status and the
// lsp.install event.
const (
	LSPInstallInstalling = "installing"
	LSPInstallInstalled  = "installed"
	LSPInstallFailed     = "failed"
)

// Reasons carried by lsp.status events and error details.
const (
	LSPReasonOpen          = "open"
	LSPReasonRestart       = "restart"
	LSPReasonCrash         = "crash"
	LSPReasonClosed        = "closed"
	LSPReasonIdle          = "idle"
	LSPReasonShutdown      = "shutdown"
	LSPReasonConfigChanged = "config_changed"
	LSPReasonServerMissing = "server_missing"
)

// LSPPosition is an LSP position: zero-based line and UTF-16 code unit offset.
type LSPPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// LSPRange is a half-open range between two LSP positions.
type LSPRange struct {
	Start LSPPosition `json:"start"`
	End   LSPPosition `json:"end"`
}

// LSPTextEdit replaces a range with new text.
type LSPTextEdit struct {
	Range   LSPRange `json:"range"`
	NewText string   `json:"new_text"`
}

// LSPLocation is a file location, with the path resolved when it is local.
type LSPLocation struct {
	URI   string   `json:"uri"`
	Path  string   `json:"path,omitempty"`
	Range LSPRange `json:"range"`
}

// LSPFileEdits is one file's edits inside a workspace edit.
type LSPFileEdits struct {
	URI   string        `json:"uri"`
	Path  string        `json:"path,omitempty"`
	Edits []LSPTextEdit `json:"edits"`
}

// LSPWorkspaceEdit is a multi-file edit (rename, code action, organize imports)
// with every file's edits merged and ordered by path.
type LSPWorkspaceEdit struct {
	Files []LSPFileEdits `json:"files"`
}

// LSPFormattingOptions controls formatting. A zero TabSize means the daemon
// default (4); a nil InsertSpaces means the daemon default (true).
type LSPFormattingOptions struct {
	TabSize      int   `json:"tab_size,omitempty"`
	InsertSpaces *bool `json:"insert_spaces,omitempty"`
}

// LSPCompletionLabelDetails is the extra detail newer servers attach to an
// item.
type LSPCompletionLabelDetails struct {
	Detail      string `json:"detail,omitempty"`
	Description string `json:"description,omitempty"`
}

// LSPCompletionItem is one completion. Text is what inserting the item would
// put into the buffer (snippet syntax reduced to its first choice), Snippet is
// the raw snippet when the server sent one, and Data is opaque server state
// passed back to lsp.completion.resolve.
type LSPCompletionItem struct {
	Label               string                     `json:"label"`
	Kind                int                        `json:"kind,omitempty"`
	Tags                []int                      `json:"tags,omitempty"`
	Detail              string                     `json:"detail,omitempty"`
	Documentation       string                     `json:"documentation,omitempty"`
	Deprecated          bool                       `json:"deprecated,omitempty"`
	Preselect           bool                       `json:"preselect,omitempty"`
	SortText            string                     `json:"sort_text,omitempty"`
	FilterText          string                     `json:"filter_text,omitempty"`
	InsertText          string                     `json:"insert_text,omitempty"`
	InsertTextFormat    int                        `json:"insert_text_format,omitempty"`
	Text                string                     `json:"text"`
	Snippet             string                     `json:"snippet,omitempty"`
	TextEdit            *LSPTextEdit               `json:"text_edit,omitempty"`
	AdditionalTextEdits []LSPTextEdit              `json:"additional_text_edits,omitempty"`
	Data                json.RawMessage            `json:"data,omitempty"`
	LabelDetails        *LSPCompletionLabelDetails `json:"label_details,omitempty"`
}

// LSPDiagnostic is one problem report, with byte offsets in the shadow text so
// the editor does not have to convert UTF-16 positions against its own buffer.
type LSPDiagnostic struct {
	Range       LSPRange        `json:"range"`
	Severity    int             `json:"severity,omitempty"`
	Code        json.RawMessage `json:"code,omitempty"`
	Source      string          `json:"source,omitempty"`
	Message     string          `json:"message"`
	Tags        []int           `json:"tags,omitempty"`
	StartOffset int             `json:"start_offset"`
	EndOffset   int             `json:"end_offset"`
}

// LSPDiagnosticsSnapshot is the diagnostics cache for one document.
type LSPDiagnosticsSnapshot struct {
	URI         string          `json:"uri"`
	Path        string          `json:"path,omitempty"`
	Version     int             `json:"version"`
	Diagnostics []LSPDiagnostic `json:"diagnostics"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// LSPInlayHint is one inline hint, positioned by byte offset in the shadow
// text. Label already has the configured padding applied.
type LSPInlayHint struct {
	Offset   int    `json:"offset"`
	Label    string `json:"label"`
	Trailing bool   `json:"trailing,omitempty"`
}

// LSPSymbol is one document or workspace symbol.
type LSPSymbol struct {
	Name          string   `json:"name"`
	Detail        string   `json:"detail,omitempty"`
	ContainerName string   `json:"container_name,omitempty"`
	Kind          int      `json:"kind,omitempty"`
	URI           string   `json:"uri"`
	Path          string   `json:"path,omitempty"`
	Range         LSPRange `json:"range"`
}

// LSPCodeAction is one quick fix or refactor offered by a server.
type LSPCodeAction struct {
	Title string            `json:"title"`
	Kind  string            `json:"kind,omitempty"`
	Edit  *LSPWorkspaceEdit `json:"edit,omitempty"`
}

// LSPWorkspaceInfo describes one language server workspace owned by the
// daemon. Workspace is the project root the caller asked for; Root is the
// folder the server was rooted at (the nearest marker directory within it).
type LSPWorkspaceInfo struct {
	Host               string `json:"host,omitempty"`
	Workspace          string `json:"workspace"`
	Root               string `json:"root"`
	SpecID             string `json:"spec_id"`
	SpecName           string `json:"spec_name,omitempty"`
	State              string `json:"state"`
	SyncKind           int    `json:"sync_kind,omitempty"`
	SupportsInlayHints bool   `json:"supports_inlay_hints,omitempty"`
	SupportsResolve    bool   `json:"supports_resolve,omitempty"`
	ServerName         string `json:"server_name,omitempty"`
	ServerVersion      string `json:"server_version,omitempty"`
	OpenDocuments      int    `json:"open_documents,omitempty"`
	StartedAt          int64  `json:"started_at,omitempty"`
	LastUsedAt         int64  `json:"last_used_at,omitempty"`
}

// LSPInstallState is the latest install attempt for one server spec.
type LSPInstallState struct {
	Host       string   `json:"host,omitempty"`
	SpecID     string   `json:"spec_id"`
	SpecName   string   `json:"spec_name,omitempty"`
	State      string   `json:"state"`
	Progress   int      `json:"progress,omitempty"`
	Message    string   `json:"message,omitempty"`
	Error      string   `json:"error,omitempty"`
	Command    []string `json:"command,omitempty"`
	StartedAt  int64    `json:"started_at,omitempty"`
	FinishedAt int64    `json:"finished_at,omitempty"`
}

// LSPServerInfo describes one known language server spec.
type LSPServerInfo struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Command        string   `json:"command,omitempty"`
	Args           []string `json:"args,omitempty"`
	Extensions     []string `json:"extensions,omitempty"`
	LanguageID     string   `json:"language_id,omitempty"`
	RootMarkers    []string `json:"root_markers,omitempty"`
	Custom         bool     `json:"custom,omitempty"`
	FallbackID     string   `json:"fallback_id,omitempty"`
	Installed      bool     `json:"installed"`
	Executable     string   `json:"executable,omitempty"`
	InstallHint    string   `json:"install_hint,omitempty"`
	InstallCommand []string `json:"install_command,omitempty"`
}

// LSPLanguageSettings mirrors the lsp.languages block in settings.json. The
// formatCommand key keeps the camelCase spelling settings already uses.
type LSPLanguageSettings struct {
	Server        string   `json:"server,omitempty"`
	Command       string   `json:"command,omitempty"`
	Args          []string `json:"args,omitempty"`
	Env           []string `json:"env,omitempty"`
	Formatter     string   `json:"formatter,omitempty"`
	FormatCommand string   `json:"formatCommand,omitempty"`
}

// LSPLanguageInfo is one language group on the settings page.
type LSPLanguageInfo struct {
	Key        string              `json:"key"`
	Name       string              `json:"name"`
	Extensions []string            `json:"extensions,omitempty"`
	Candidates []string            `json:"candidates,omitempty"`
	Settings   LSPLanguageSettings `json:"settings"`
	Custom     bool                `json:"custom,omitempty"`
}

// LSPServerSetting is one custom server row in settings.json.
type LSPServerSetting struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name,omitempty"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	Extensions []string `json:"extensions"`
	LanguageID string   `json:"languageId,omitempty"`
}

// LSPServersResult is the inventory of servers, languages, workspaces and
// install attempts.
type LSPServersResult struct {
	Servers    []LSPServerInfo    `json:"servers"`
	Languages  []LSPLanguageInfo  `json:"languages"`
	Workspaces []LSPWorkspaceInfo `json:"workspaces"`
	Installs   []LSPInstallState  `json:"installs"`
}

// LSPStatusResult is the live daemon view of workspaces and installs.
type LSPStatusResult struct {
	Workspaces []LSPWorkspaceInfo `json:"workspaces"`
	Installs   []LSPInstallState  `json:"installs"`
}

// LSPStatusEvent is pushed on lsp.status whenever a workspace changes state.
type LSPStatusEvent struct {
	Host          string `json:"host,omitempty"`
	Workspace     string `json:"workspace"`
	Root          string `json:"root"`
	SpecID        string `json:"spec_id"`
	SpecName      string `json:"spec_name,omitempty"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message,omitempty"`
	Error         string `json:"error,omitempty"`
	ServerName    string `json:"server_name,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`
	At            int64  `json:"at,omitempty"`
}

// LSPDiagnosticsEvent is pushed on lsp.diagnostics when a server publishes
// diagnostics for a document.
type LSPDiagnosticsEvent struct {
	Host        string          `json:"host,omitempty"`
	Workspace   string          `json:"workspace"`
	Root        string          `json:"root,omitempty"`
	SpecID      string          `json:"spec_id,omitempty"`
	URI         string          `json:"uri"`
	Path        string          `json:"path,omitempty"`
	Version     int             `json:"version"`
	Diagnostics []LSPDiagnostic `json:"diagnostics"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// LSPInstallEvent is pushed on lsp.install while an install runs and when it
// finishes.
type LSPInstallEvent struct {
	Host     string   `json:"host,omitempty"`
	SpecID   string   `json:"spec_id"`
	SpecName string   `json:"spec_name,omitempty"`
	State    string   `json:"state"`
	Progress int      `json:"progress,omitempty"`
	Message  string   `json:"message,omitempty"`
	Error    string   `json:"error,omitempty"`
	Command  []string `json:"command,omitempty"`
	At       int64    `json:"at,omitempty"`
}

// LSPWorkspaceOpenParams asks the daemon to ensure a language server workspace
// for a project root. Path, when set, selects the server by file extension and
// resolves the server root; SpecID pins a server explicitly.
type LSPWorkspaceOpenParams struct {
	Host      string `json:"host,omitempty"`
	Workspace string `json:"workspace"`
	Path      string `json:"path,omitempty"`
	SpecID    string `json:"spec_id,omitempty"`
}

// LSPWorkspaceFilter selects workspaces for restart/close. Empty fields match
// everything.
type LSPWorkspaceFilter struct {
	Host      string `json:"host,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Root      string `json:"root,omitempty"`
	SpecID    string `json:"spec_id,omitempty"`
}

// LSPWorkspaceListResult lists workspaces known to the daemon.
type LSPWorkspaceListResult struct {
	Workspaces []LSPWorkspaceInfo `json:"workspaces"`
}

// LSPWorkspaceRestartResult reports how many workspaces restarted.
type LSPWorkspaceRestartResult struct {
	Restarted  int                `json:"restarted"`
	Workspaces []LSPWorkspaceInfo `json:"workspaces"`
}

// LSPWorkspaceCloseResult reports how many workspaces stopped.
type LSPWorkspaceCloseResult struct {
	Closed int `json:"closed"`
}

// LSPShutdownResult reports how many workspaces were shut down.
type LSPShutdownResult struct {
	Closed int `json:"closed"`
}

// LSPDocumentOpenParams opens a document in the daemon's shadow table and on
// its language server. Re-opening a document with the same text reattaches and
// answers the daemon's current version.
type LSPDocumentOpenParams struct {
	Host       string `json:"host,omitempty"`
	Workspace  string `json:"workspace"`
	Path       string `json:"path"`
	SpecID     string `json:"spec_id,omitempty"`
	LanguageID string `json:"language_id,omitempty"`
	Version    int    `json:"version,omitempty"`
	Text       string `json:"text"`
}

// LSPDocumentOpenResult is the workspace and version a document opened at,
// plus any cached diagnostics ready to replay.
type LSPDocumentOpenResult struct {
	Workspace   LSPWorkspaceInfo        `json:"workspace"`
	URI         string                  `json:"uri"`
	Path        string                  `json:"path"`
	Version     int                     `json:"version"`
	Diagnostics *LSPDiagnosticsSnapshot `json:"diagnostics,omitempty"`
}

// LSPDocumentChangeParams sends a new document version to the server.
type LSPDocumentChangeParams struct {
	Host      string `json:"host,omitempty"`
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	SpecID    string `json:"spec_id,omitempty"`
	Version   int    `json:"version"`
	Text      string `json:"text"`
}

// LSPDocumentChangeResult reports the version the daemon settled on.
type LSPDocumentChangeResult struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
	Applied bool   `json:"applied"`
	Path    string `json:"path,omitempty"`
}

// LSPDocumentSyncParams force-resynchronizes a document with a full text
// replacement, whatever the server's incremental sync preference.
type LSPDocumentSyncParams struct {
	Host      string `json:"host,omitempty"`
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	SpecID    string `json:"spec_id,omitempty"`
	Version   int    `json:"version"`
	Text      string `json:"text"`
}

// LSPDocumentRef identifies one open document without sending text.
type LSPDocumentRef struct {
	Host      string `json:"host,omitempty"`
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	SpecID    string `json:"spec_id,omitempty"`
}

// LSPDocumentCloseResult reports whether a document was open.
type LSPDocumentCloseResult struct {
	URI    string `json:"uri"`
	Closed bool   `json:"closed"`
}

// LSPDocumentSaveResult reports whether the server was told about a save.
type LSPDocumentSaveResult struct {
	URI   string `json:"uri"`
	Saved bool   `json:"saved"`
}

// LSPDiagnosticsGetParams asks for the cached diagnostics of one path.
type LSPDiagnosticsGetParams struct {
	Host      string `json:"host,omitempty"`
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
	SpecID    string `json:"spec_id,omitempty"`
}

// LSPDocumentParams is the target every editor query shares. Text and Version
// are optional: when Text is sent the daemon synchronizes the shadow document
// (opening it first when needed) before running the query, so a keystroke that
// races a completion cannot leave the server on stale text.
type LSPDocumentParams struct {
	Host      string  `json:"host,omitempty"`
	Workspace string  `json:"workspace"`
	Path      string  `json:"path"`
	SpecID    string  `json:"spec_id,omitempty"`
	Text      *string `json:"text,omitempty"`
	Version   int     `json:"version,omitempty"`
}

// LSPCompletionParams asks for completions at a position.
type LSPCompletionParams struct {
	LSPDocumentParams
	Position LSPPosition `json:"position"`
}

// LSPCompletionResult is the completion list, capped for the wire.
type LSPCompletionResult struct {
	Items     []LSPCompletionItem `json:"items"`
	Truncated bool                `json:"truncated,omitempty"`
}

// LSPCompletionResolveParams asks a server to resolve an item's lazy fields
// (additionalTextEdits, documentation, detail).
type LSPCompletionResolveParams struct {
	Host      string            `json:"host,omitempty"`
	Workspace string            `json:"workspace"`
	Path      string            `json:"path"`
	SpecID    string            `json:"spec_id,omitempty"`
	Item      LSPCompletionItem `json:"item"`
}

// LSPCompletionResolveResult is the resolved item.
type LSPCompletionResolveResult struct {
	Item LSPCompletionItem `json:"item"`
}

// LSPHoverParams asks for hover content at a position.
type LSPHoverParams struct {
	LSPDocumentParams
	Position LSPPosition `json:"position"`
}

// LSPHoverResult is hover markdown text. Found is false when the server had
// nothing to say.
type LSPHoverResult struct {
	Contents string    `json:"contents,omitempty"`
	Range    *LSPRange `json:"range,omitempty"`
	Found    bool      `json:"found"`
}

// LSPDefinitionParams asks for the definition of the symbol at a position.
type LSPDefinitionParams struct {
	LSPDocumentParams
	Position LSPPosition `json:"position"`
}

// LSPLocationsResult is a list of locations (definition, references).
type LSPLocationsResult struct {
	Locations []LSPLocation `json:"locations"`
	Truncated bool          `json:"truncated,omitempty"`
}

// LSPReferencesParams asks for usages of the symbol at a position.
type LSPReferencesParams struct {
	LSPDocumentParams
	Position           LSPPosition `json:"position"`
	IncludeDeclaration bool        `json:"include_declaration,omitempty"`
}

// LSPRenameParams asks for a rename workspace edit.
type LSPRenameParams struct {
	LSPDocumentParams
	Position LSPPosition `json:"position"`
	NewName  string      `json:"new_name"`
}

// LSPRenameResult is the rename edit; the caller previews and applies it.
type LSPRenameResult struct {
	Edit LSPWorkspaceEdit `json:"edit"`
}

// LSPFormatParams asks for formatting edits. With Range set it formats that
// range; otherwise the whole document.
type LSPFormatParams struct {
	LSPDocumentParams
	Range   *LSPRange             `json:"range,omitempty"`
	Options *LSPFormattingOptions `json:"options,omitempty"`
}

// LSPFormatResult is the formatting edits, already in reverse-application
// order (highest range first) so a caller can apply them in one pass.
type LSPFormatResult struct {
	Edits []LSPTextEdit `json:"edits"`
}

// LSPCodeActionParams asks for code actions over a range. Only restricts the
// kinds, e.g. ["quickfix","refactor"] or ["source.organizeImports"].
type LSPCodeActionParams struct {
	LSPDocumentParams
	Range       LSPRange        `json:"range"`
	Only        []string        `json:"only,omitempty"`
	Diagnostics []LSPDiagnostic `json:"diagnostics,omitempty"`
}

// LSPCodeActionResult is the offered actions.
type LSPCodeActionResult struct {
	Actions   []LSPCodeAction `json:"actions"`
	Truncated bool            `json:"truncated,omitempty"`
}

// LSPInlayHintsParams asks for inlay hints over a range.
type LSPInlayHintsParams struct {
	LSPDocumentParams
	Range LSPRange `json:"range"`
}

// LSPInlayHintsResult is the inlay hints.
type LSPInlayHintsResult struct {
	Hints []LSPInlayHint `json:"hints"`
}

// LSPSignatureHelpParams asks for the active signature at a position.
type LSPSignatureHelpParams struct {
	LSPDocumentParams
	Position LSPPosition `json:"position"`
}

// LSPSignatureHelpResult is the active signature and parameter.
type LSPSignatureHelpResult struct {
	Label         string `json:"label,omitempty"`
	Parameter     string `json:"parameter,omitempty"`
	Documentation string `json:"documentation,omitempty"`
	Found         bool   `json:"found"`
}

// LSPDocumentSymbolsParams asks for the symbols of one document.
type LSPDocumentSymbolsParams struct {
	LSPDocumentParams
}

// LSPWorkspaceSymbolsParams asks for workspace symbols.
type LSPWorkspaceSymbolsParams struct {
	LSPDocumentParams
	Query string `json:"query"`
}

// LSPSymbolsResult is the symbol list, capped for the wire.
type LSPSymbolsResult struct {
	Symbols   []LSPSymbol `json:"symbols"`
	Truncated bool        `json:"truncated,omitempty"`
}

// LSPStatusParams filters status by host.
type LSPStatusParams struct {
	Host string `json:"host,omitempty"`
}

// LSPInstallParams starts installing the executable for one server spec.
type LSPInstallParams struct {
	Host   string `json:"host,omitempty"`
	SpecID string `json:"spec_id"`
}

// LSPInstallParamsResult is the install state right after the attempt starts.
type LSPInstallParamsResult struct {
	Install LSPInstallState `json:"install"`
}

// LSPInstallStatusParams filters install states.
type LSPInstallStatusParams struct {
	Host   string `json:"host,omitempty"`
	SpecID string `json:"spec_id,omitempty"`
}

// LSPInstallStatusResult lists known install attempts.
type LSPInstallStatusResult struct {
	Installs []LSPInstallState `json:"installs"`
}

// LSPReloadParams asks the daemon to re-read LSP settings from disk.
type LSPReloadParams struct {
	Host string `json:"host,omitempty"`
}

// LSPReloadResult reports the workspaces left after reconciling settings.
type LSPReloadResult struct {
	Workspaces []LSPWorkspaceInfo `json:"workspaces"`
}

// LSPConfigSetParams replaces the custom servers and per-language settings.
type LSPConfigSetParams struct {
	Host      string                         `json:"host,omitempty"`
	Servers   []LSPServerSetting             `json:"servers"`
	Languages map[string]LSPLanguageSettings `json:"languages"`
}
