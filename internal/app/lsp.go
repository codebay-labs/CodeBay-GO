package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// lspWorkspace is one language server process indexing one root. Files in the
// same root share it, so opening a second Go file does not start gopls again.
type lspWorkspace struct {
	key    string
	spec   *lsp.ServerSpec
	root   string
	client *lsp.Client
}

// lspServerMissing says no executable for a spec was found on PATH or in the
// usual install directories; its text is the install hint.
type lspServerMissing struct{ spec *lsp.ServerSpec }

func (e lspServerMissing) Error() string { return lsp.InstallHint(e.spec) }

// ensureReaderLSP starts the tab's language server once. It runs on the UI
// thread and hands the slow part to a goroutine, which comes back through post.
func (a *App) ensureReaderLSP(tab *readerTab) {
	if tab == nil || tab.external || tab.state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace != nil {
		a.openLSPDocument(tab)
		return
	}
	if tab.lspStarting || tab.lspHint != "" || tab.lspURI != "" {
		return
	}
	if tab.text.Binary {
		return
	}
	abs := a.readerTabAbsPath(tab)
	if abs == "" || !filepath.IsAbs(abs) {
		return
	}
	spec := lsp.SpecForPath(abs)
	if spec == nil {
		return
	}
	root := filepath.Dir(abs)
	if project, ok := a.project(tab.projectID); ok && project.Path != "" {
		root = lsp.RootFor(spec, abs, project.Path)
	}
	tab.lspStarting = true
	tab.lspHint = ""
	go func() {
		workspace, err := a.lspWorkspaceFor(spec, root)
		a.post(func() {
			tab.lspStarting = false
			if !a.readerTabOpen(tab) {
				return
			}
			if err != nil {
				tab.lspHint = t("语言服务不可用：", "Language server unavailable: ") + err.Error()
				tab.lspMissing = false
				if missing, ok := err.(lspServerMissing); ok {
					tab.lspMissing = true
					a.maybePromptLSPInstall(tab, missing.spec)
				}
				if a.readerActive == tab {
					a.lspHint = tab.lspHint
				}
				return
			}
			tab.lspMissing = false
			tab.lspWorkspace = workspace
			tab.lspURI = lsp.DocumentURI(abs)
			tab.lspLanguage = lsp.LanguageIDForPath(abs)
			if tab.lspLanguage == "" {
				tab.lspLanguage = spec.LanguageID
			}
			a.bindLSP(tab.state, tab)
			a.openLSPDocument(tab)
		})
	}()
}

// openLSPDocument tells a ready workspace about the tab's document. It waits
// for the editor state, so diagnostics published right after didOpen land on a
// buffer that exists.
func (a *App) openLSPDocument(tab *readerTab) {
	if tab == nil || tab.state == nil || tab.lspWorkspace == nil || tab.lspOpen || tab.lspHint != "" {
		return
	}
	if tab.lspURI == "" || tab.lspLanguage == "" {
		return
	}
	version := int(tab.state.Buffer.Version())
	text := tab.state.Buffer.String()
	if err := tab.lspWorkspace.client.DidOpen(tab.lspURI, tab.lspLanguage, version, text); err != nil {
		tab.lspHint = t("语言服务不可用：", "Language server unavailable: ") + err.Error()
		if a.readerActive == tab {
			a.lspHint = tab.lspHint
		}
		return
	}
	tab.lspOpen = true
	tab.lspVersion = uint64(version)
	tab.lspText = text
	tab.lspHint = ""
	tab.lspMissing = false
	if a.readerActive == tab {
		a.lspHint = ""
	}
}

// lspWorkspaceFor returns the running workspace for a spec and root, starting
// it the first time. The handshake runs outside lspMu so a slow server does not
// block another file's completions.
func (a *App) lspWorkspaceFor(spec *lsp.ServerSpec, root string) (*lspWorkspace, error) {
	key := spec.ID + "\x00" + root
	a.lspMu.Lock()
	if workspace := a.lspSpaces[key]; workspace != nil {
		a.lspMu.Unlock()
		return workspace, nil
	}
	a.lspMu.Unlock()

	executable, ok := lsp.Find(spec)
	if !ok {
		return nil, lspServerMissing{spec: spec}
	}
	client, err := lsp.Start(executable.Command, executable.Args, root)
	if err != nil {
		return nil, err
	}
	client.OnDiagnostics(a.onLSPDiagnostics)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uri := lsp.DocumentURI(root)
	client.SetRootURI(uri)
	_, err = client.Initialize(ctx, lsp.InitializeParams{
		ProcessID:  os.Getpid(),
		ClientInfo: lsp.ClientInfo{Name: "CodeBay", Version: Name},
		RootPath:   root,
		RootURI:    uri,
		WorkspaceFolders: []lsp.WorkspaceFolder{{
			URI:  uri,
			Name: filepath.Base(root),
		}},
		Capabilities: lsp.ClientCapabilities{
			"textDocument": map[string]any{
				"synchronization": map[string]any{"didSave": true},
				"completion": map[string]any{
					"dynamicRegistration": false,
					"snippetSupport":      false,
					"documentationFormat": []string{"markdown", "plaintext"},
				},
				"hover": map[string]any{
					"dynamicRegistration": false,
					"contentFormat":       []string{"markdown", "plaintext"},
				},
				"definition":         map[string]any{"dynamicRegistration": false, "linkSupport": true},
				"formatting":         map[string]any{"dynamicRegistration": false},
				"publishDiagnostics": map[string]any{"relatedInformation": false},
			},
			"workspace": map[string]any{"workspaceFolders": true, "configuration": true},
		},
	})
	if err == nil {
		err = client.Initialized()
	}
	if err != nil {
		stderr := strings.TrimSpace(client.Stderr())
		_ = client.Close()
		if stderr != "" {
			return nil, errLanguageServer(err, stderr)
		}
		return nil, err
	}

	workspace := &lspWorkspace{key: key, spec: executable.Spec, root: root, client: client}
	a.lspMu.Lock()
	if a.lspClosed {
		a.lspMu.Unlock()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.Shutdown(shutdownCtx)
		cancel()
		return nil, errors.New("language server stopped")
	}
	if a.lspSpaces == nil {
		a.lspSpaces = map[string]*lspWorkspace{}
	}
	if existing := a.lspSpaces[key]; existing != nil {
		a.lspMu.Unlock()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.Shutdown(shutdownCtx)
		cancel()
		return existing, nil
	}
	a.lspSpaces[key] = workspace
	a.lspMu.Unlock()
	return workspace, nil
}

// errLanguageServer keeps a server's stderr with its startup failure: the
// reason gopls or clangd refused to run is usually the first line there.
func errLanguageServer(err error, stderr string) error {
	return &lspStartError{err: err, stderr: stderr}
}

type lspStartError struct {
	err    error
	stderr string
}

func (e *lspStartError) Error() string { return e.err.Error() + ": " + e.stderr }
func (e *lspStartError) Unwrap() error { return e.err }

// bindLSP gives one editor state the hooks the editor calls for completions,
// hovers and definitions. A read-only or disabled reader clears them.
func (a *App) bindLSP(state *editor.State, tab *readerTab) {
	if state == nil {
		return
	}
	if tab == nil || tab.external || !a.editorLSP() {
		state.OnCompletion = nil
		state.OnHover = nil
		state.OnDefinition = nil
		return
	}
	state.OnCompletion = func(request editor.CompletionRequest) {
		a.readerCompletion(tab, state, request)
	}
	state.OnHover = func(request editor.HoverRequest) {
		a.readerHover(tab, state, request)
	}
	state.OnDefinition = func(offset int) {
		a.readerDefinition(tab, state, offset)
	}
}

// syncReaderLSP sends the editor's newest text to the tab's server. It runs on
// every reader frame; the buffer's version is the guard that keeps a quiet
// file from sending anything.
func (a *App) syncReaderLSP() {
	tab := a.readerActive
	if tab == nil || tab.state == nil || !tab.lspOpen || tab.lspWorkspace == nil || !a.editorLSP() {
		return
	}
	version := tab.state.Buffer.Version()
	if version == tab.lspVersion {
		return
	}
	text := tab.state.Buffer.String()
	tab.lspVersion = version
	tab.lspText = text
	client, uri := tab.lspWorkspace.client, tab.lspURI
	// The buffer's version is the document version too: typing can advance it
	// by more than one between frames, and diagnostics quote the version they
	// were computed for.
	go func() { _ = client.DidChange(uri, int(version), text) }()
}

// onLSPDiagnostics receives a server's problems on the client's read goroutine
// and applies them on the UI thread.
func (a *App) onLSPDiagnostics(params lsp.PublishDiagnosticsParams) {
	a.post(func() {
		for _, tab := range a.readerTabs {
			if tab.lspURI != params.URI || tab.state == nil {
				continue
			}
			// Offsets belong to the text the server saw, not to whatever the
			// editor holds now; SetDiagnostics remaps them across later edits.
			if params.Version != nil && uint64(*params.Version) != tab.lspVersion {
				continue
			}
			text := tab.lspText
			if text == "" {
				text = tab.state.Buffer.String()
			}
			diagnostics := make([]editor.Diagnostic, 0, len(params.Diagnostics))
			for _, diagnostic := range params.Diagnostics {
				start := lsp.OffsetAt(text, diagnostic.Range.Start)
				end := lsp.OffsetAt(text, diagnostic.Range.End)
				if start < 0 {
					start = 0
				}
				if end > len(text) {
					end = len(text)
				}
				if start > end {
					start, end = end, start
				}
				severity := editor.SeverityError
				switch diagnostic.Severity {
				case 2:
					severity = editor.SeverityWarning
				case 3:
					severity = editor.SeverityInfo
				case 4:
					severity = editor.SeverityHint
				}
				diagnostics = append(diagnostics, editor.Diagnostic{
					Start:    start,
					End:      end,
					Severity: severity,
					Message:  diagnostic.Message,
					Source:   diagnostic.Source,
				})
			}
			tab.state.SetDiagnostics(tab.lspVersion, diagnostics)
		}
	})
}

// readerCompletion asks the tab's server for completions at the caret. A
// response is shown only while the same buffer version is still in the editor:
// a server slower than the typist must not open a list for stale text.
func (a *App) readerCompletion(tab *readerTab, state *editor.State, request editor.CompletionRequest) {
	if tab == nil || state == nil || tab.external || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		return
	}
	text := state.Buffer.String()
	if request.Offset < 0 || request.Offset > len(text) {
		return
	}
	position := lsp.PositionAt(text, request.Offset)
	start := request.Offset - len(request.Prefix)
	if start < 0 {
		start = 0
	}
	client, uri := tab.lspWorkspace.client, tab.lspURI
	version := request.Version
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		items, err := client.Completion(ctx, uri, position)
		if err != nil {
			return
		}
		completions := make([]editor.Completion, 0, len(items))
		for _, item := range items {
			if item.Label == "" {
				continue
			}
			completions = append(completions, editor.Completion{
				Label:         item.Label,
				Detail:        lsp.CompletionDetail(item),
				Kind:          completionKind(item.Kind),
				Insert:        lsp.CompletionText(item),
				Documentation: lsp.CompletionDocumentation(item),
				FilterText:    item.FilterText,
			})
			if len(completions) >= 2000 {
				break
			}
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			state.ShowCompletions(start, completions)
		})
	}()
}

// completionKind maps the protocol's completion kinds to the editor's icons.
func completionKind(kind int) editor.CompletionKind {
	switch kind {
	case 2:
		return editor.CompletionMethod
	case 3:
		return editor.CompletionFunction
	case 4:
		return editor.CompletionFunction
	case 5:
		return editor.CompletionField
	case 6:
		return editor.CompletionVariable
	case 7, 22:
		return editor.CompletionType
	case 8:
		return editor.CompletionType
	case 9:
		return editor.CompletionModule
	case 10:
		return editor.CompletionField
	case 13:
		return editor.CompletionSnippet
	case 14:
		return editor.CompletionKeyword
	case 20:
		return editor.CompletionField
	case 21:
		return editor.CompletionConstant
	case 25:
		return editor.CompletionType
	}
	return editor.CompletionText
}

// readerHover asks the tab's server what the word under the pointer is.
func (a *App) readerHover(tab *readerTab, state *editor.State, request editor.HoverRequest) {
	if tab == nil || state == nil || tab.external || !a.editorLSP() || tab.lspWorkspace == nil || !tab.lspOpen {
		return
	}
	text := state.Buffer.String()
	if request.Offset < 0 || request.Offset > len(text) {
		return
	}
	position := lsp.PositionAt(text, request.Offset)
	start, end := wordRangeAt(text, request.Offset)
	if start == end {
		return
	}
	client, uri := tab.lspWorkspace.client, tab.lspURI
	version := request.Version
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		hover, err := client.Hover(ctx, uri, position)
		if err != nil {
			return
		}
		contents := lsp.ParseHover(hover.Contents)
		if strings.TrimSpace(contents) == "" {
			return
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			state.ShowHover(start, end, contents, nil)
		})
	}()
}

// wordRangeAt expands offset to the identifier around it, the range a hover
// underlines.
func wordRangeAt(text string, offset int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	word := func(b byte) bool {
		return b == '_' || b == '$' || b >= 0x80 ||
			(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
	}
	start, end := offset, offset
	for start > 0 && word(text[start-1]) {
		start--
	}
	for end < len(text) && word(text[end]) {
		end++
	}
	return start, end
}

// readerDefinition jumps to where the name at offset is defined. A target in
// this file is selected in place; a target in another file goes through the
// reader, which opens project files for editing and everything else read only.
func (a *App) readerDefinition(tab *readerTab, state *editor.State, offset int) {
	if tab == nil || state == nil || tab.external || !a.editorLSP() || tab.lspWorkspace == nil || !tab.lspOpen {
		return
	}
	text := state.Buffer.String()
	if offset < 0 || offset > len(text) {
		return
	}
	position := lsp.PositionAt(text, offset)
	client, uri := tab.lspWorkspace.client, tab.lspURI
	abs := a.readerTabAbsPath(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		locations, err := client.Definition(ctx, uri, position)
		if err != nil || len(locations) == 0 {
			return
		}
		location := locations[0]
		target := lsp.PathForURI(location.URI)
		if target == "" {
			return
		}
		a.post(func() {
			if tab.state != state {
				return
			}
			if filepath.Clean(target) == filepath.Clean(abs) {
				start := lsp.OffsetAt(text, location.Range.Start)
				end := lsp.OffsetAt(text, location.Range.End)
				state.Select(start, end)
				return
			}
			a.openLocation(target, location.Range.Start.Line+1)
		})
	}()
}

// formatPreview asks the active file's server to format it, and applies the
// edits as one undoable change.
func (a *App) formatPreview() {
	tab := a.readerActive
	if tab == nil || tab.external || tab.state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		return
	}
	state := tab.state
	text := state.Buffer.String()
	version := state.Buffer.Version()
	client, uri := tab.lspWorkspace.client, tab.lspURI
	tabSize := a.editorTabSize()
	if tabSize <= 0 {
		tabSize = 4
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		edits, err := client.Formatting(ctx, uri, lsp.FormattingOptions{
			TabSize:      tabSize,
			InsertSpaces: true,
		})
		if err != nil {
			return
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version || len(edits) == 0 {
				return
			}
			buffer := state.Buffer
			buffer.Transact(func() {
				for index := len(edits) - 1; index >= 0; index-- {
					edit := edits[index]
					start := lsp.OffsetAt(text, edit.Range.Start)
					end := lsp.OffsetAt(text, edit.Range.End)
					if start < 0 || end > len(text) || start > end {
						continue
					}
					buffer.Edit(editor.Edit{Start: start, End: end, Text: edit.NewText})
				}
			})
		})
	}()
}

// stopLSP shuts every language server down when the app is really leaving.
func (a *App) stopLSP() {
	a.lspMu.Lock()
	spaces := a.lspSpaces
	a.lspSpaces = nil
	a.lspClosed = true
	a.lspMu.Unlock()
	for _, workspace := range spaces {
		client := workspace.client
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = client.Shutdown(ctx)
		}()
	}
}
