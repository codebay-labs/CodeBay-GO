package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// lspWorkspace is one language server process indexing one root. Files in the
// same root share it, so opening a second Go file does not start gopls again.
type lspWorkspace struct {
	key    string
	host   string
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
	if tab == nil || tab.state == nil || !a.editorLSP() {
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
	host := ""
	root := filepath.Dir(abs)
	if project, ok := a.project(tab.projectID); ok {
		host = project.Remote
		if project.Path != "" {
			if host != "" {
				// Marker probing runs on the server; the project root is the
				// workspace until a file needs a narrower server.
				root = project.Path
			} else {
				root = lsp.RootFor(spec, abs, project.Path)
			}
		}
	}
	if tab.external {
		// The read-only tab a jump opened reuses the server the project is
		// already running: one process per library directory would be absurd,
		// and a stdlib file has no module of its own to start on.
		a.attachExternalLSP(tab, spec, abs, host)
		return
	}
	tab.lspStarting = true
	tab.lspHint = ""
	go func() {
		workspace, err := a.lspWorkspaceFor(host, spec, root)
		a.post(func() {
			tab.lspStarting = false
			if !a.readerTabOpen(tab) {
				return
			}
			if !a.editorLSP() {
				// Switched off while the server was starting: keep nothing running.
				a.shutdownWorkspace(workspace)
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
			if tab.pendingDef > 0 && tab.state != nil {
				offset := tab.pendingDef - 1
				tab.pendingDef = 0
				a.readerDefinition(tab, tab.state, offset)
			}
		})
	}()
}

// lspServerName names the language server a tab uses or is starting, for the
// dot in the file's head.
func (a *App) lspServerName(tab *readerTab) string {
	if tab == nil {
		return ""
	}
	if tab.lspWorkspace != nil && tab.lspWorkspace.spec != nil {
		return tab.lspWorkspace.spec.Name
	}
	if spec := lsp.SpecForPath(a.readerTabAbsPath(tab)); spec != nil {
		return spec.Name
	}
	return ""
}

// attachExternalLSP gives a read-only tab the server already indexing its
// language. A jump into the standard library or a dependency then keeps
// navigating instead of going dead.
func (a *App) attachExternalLSP(tab *readerTab, spec *lsp.ServerSpec, abs, host string) bool {
	workspace := a.runningWorkspaceFor(spec, abs, host)
	if workspace == nil {
		return false
	}
	tab.lspWorkspace = workspace
	tab.lspURI = lsp.DocumentURI(abs)
	tab.lspLanguage = lsp.LanguageIDForPath(abs)
	if tab.lspLanguage == "" {
		tab.lspLanguage = spec.LanguageID
	}
	tab.lspHint = ""
	tab.lspMissing = false
	a.bindLSP(tab.state, tab)
	a.openLSPDocument(tab)
	return true
}

// runningWorkspaceFor finds a live server that handles the file's extension,
// preferring the one whose project holds the file: a directory of projects has
// one server each, and a file from another project should not borrow this
// project's index. Files outside every project (the standard library, a
// dependency) go to the deepest root, the same one every time.
func (a *App) runningWorkspaceFor(spec *lsp.ServerSpec, abs, host string) *lspWorkspace {
	ext := strings.ToLower(filepath.Ext(abs))
	a.lspMu.Lock()
	defer a.lspMu.Unlock()
	var best *lspWorkspace
	bestInside := false
	for _, workspace := range a.lspSpaces {
		if workspace == nil || workspace.spec == nil || workspace.host != host {
			continue
		}
		handles := false
		for _, candidate := range workspace.spec.Extensions {
			if strings.EqualFold(candidate, ext) {
				handles = true
				break
			}
		}
		if !handles {
			continue
		}
		inside := folderWithin(workspace.root, abs)
		if best == nil {
			best, bestInside = workspace, inside
			continue
		}
		// Equal roots still choose one, so the choice does not change between
		// frames as the map yields its keys in a different order.
		deeper := len(workspace.root) > len(best.root) ||
			len(workspace.root) == len(best.root) && workspace.root < best.root
		if inside && !bestInside || inside == bestInside && deeper {
			best, bestInside = workspace, inside
		}
	}
	return best
}

// showLSPNavigationHint says why a ⌘+click did not navigate, in the file
// header, instead of leaving a dead click with no explanation.
func (a *App) showLSPNavigationHint(tab *readerTab) {
	hint := ""
	switch {
	case tab.lspHint != "":
		hint = tab.lspHint
	case tab.lspStarting:
		hint = t("语言服务正在启动，请稍候再点一次。", "Starting the language server; click again in a moment.")
	case tab.lspMissing:
		hint = t("缺少语言服务，请点文件头的「安装」。", "Language server missing; use Install in the file header.")
	case tab.external:
		hint = t("只读文件没有可用的语言服务，回到原文件再跳转。", "Read-only file; jump from the original file instead.")
	case lsp.SpecForPath(a.readerTabAbsPath(tab)) == nil:
		hint = t("这个文件类型还没有语言服务支持。", "No language server supports this file type.")
	default:
		hint = t("语言服务未就绪，请稍候再点一次。", "Language server not ready; click again in a moment.")
	}
	if a.readerActive == tab {
		a.lspHint = hint
	}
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
func (a *App) lspWorkspaceFor(host string, spec *lsp.ServerSpec, root string) (*lspWorkspace, error) {
	key := host + "\x00" + spec.ID + "\x00" + root
	a.lspMu.Lock()
	if workspace := a.lspSpaces[key]; workspace != nil {
		a.lspMu.Unlock()
		return workspace, nil
	}
	a.lspMu.Unlock()

	startedSpec := spec
	var client *lsp.Client
	var err error
	if host != "" {
		// The server runs on the SSH host; the local PATH says nothing about
		// what is installed there, so a failed start must come from the server.
		executable, ok := lsp.ResolveSpec(spec)
		if !ok {
			return nil, errors.New("language server is disabled")
		}
		startedSpec = executable.Spec
		client, err = lsp.StartCommand(remoteLSPCommand(host, executable, root))
	} else {
		executable, ok := lsp.Find(spec)
		if !ok {
			return nil, lspServerMissing{spec: spec}
		}
		startedSpec = executable.Spec
		client, err = lsp.Start(executable.Command, executable.Args, root, executable.Env...)
	}
	if err != nil {
		return nil, err
	}
	client.OnDiagnostics(a.onLSPDiagnostics)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	uri := lsp.DocumentURI(root)
	client.SetRootURI(uri)
	processID := os.Getpid()
	if host != "" {
		// The client's PID is meaningless on the server and must not be
		// watched there for parent-death.
		processID = 0
	}
	_, err = client.Initialize(ctx, lsp.InitializeParams{
		ProcessID:  processID,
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
				"definition": map[string]any{"dynamicRegistration": false, "linkSupport": true},
				"formatting": map[string]any{"dynamicRegistration": false},
				"signatureHelp": map[string]any{
					"dynamicRegistration": false,
					"signatureInformation": map[string]any{
						"documentationFormat":    []string{"markdown", "plaintext"},
						"parameterInformation":   map[string]any{"labelOffsetSupport": true},
						"activeParameterSupport": true,
					},
				},
				// gopls answers Command objects (which carry no edit) unless a
				// code action literal is announced; organize imports rides on it.
				"codeAction": map[string]any{
					"dynamicRegistration": false,
					"codeActionLiteralSupport": map[string]any{
						"codeActionKind": map[string]any{
							"valueSet": []string{"quickfix", "source.organizeImports"},
						},
					},
				},
				"references":         map[string]any{"dynamicRegistration": false},
				"rename":             map[string]any{"dynamicRegistration": false, "prepareSupport": false},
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

	workspace := &lspWorkspace{key: key, host: host, spec: startedSpec, root: root, client: client}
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

// lspLog appends a line to the jump log, so a Cmd+click that does nothing
// leaves a trace to read afterwards.
func lspLog(format string, args ...any) {
	file, err := os.OpenFile(filepath.Join(os.TempDir(), "codebay-go-lsp.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintf(file, "%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
}

// bindLSP gives one editor state the hooks the editor calls for completions,
// hovers, definitions and the gutter. A disabled reader keeps only the gutter
// and the annotate hover, and a read-only tab keeps the queries, never the
// edits.
func (a *App) bindLSP(state *editor.State, tab *readerTab) {
	if state == nil {
		return
	}
	if tab == nil {
		state.OnCompletion = nil
		state.OnHover = nil
		state.OnDefinition = nil
		state.OnSignature = nil
		state.OnGutterClick = nil
		return
	}
	state.OnGutterClick = func(line int) {
		a.readerGutterPress(tab, line)
	}
	// A line with annotate details answers first, so a file with no server
	// still says who last touched it.
	state.OnHover = func(request editor.HoverRequest) {
		if a.blameHover(tab, state, request) {
			return
		}
		if a.editorLSP() {
			a.readerHover(tab, state, request)
		}
	}
	if !a.editorLSP() {
		state.OnCompletion = nil
		state.OnDefinition = nil
		state.OnSignature = nil
		return
	}
	state.OnDefinition = func(offset int) {
		lspLog("cmd+click: path=%s offset=%d", tab.path, offset)
		a.readerDefinition(tab, state, offset)
	}
	if tab.external {
		state.OnCompletion = nil
		state.OnSignature = nil
		return
	}
	state.OnCompletion = func(request editor.CompletionRequest) {
		a.readerCompletion(tab, state, request)
	}
	state.OnSignature = func(request editor.SignatureRequest) {
		a.readerSignature(tab, state, request)
	}
}

// syncDocument sends the text the editor holds when the server's copy is
// older. Input handlers ask for completions and signatures before the frame's
// sync runs, so they send the change themselves; syncReaderLSP then sees the
// version and stays quiet.
func (tab *readerTab) syncDocument(text string, version uint64) bool {
	if tab.lspWorkspace == nil || !tab.lspOpen {
		return false
	}
	if tab.lspVersion >= version {
		return true
	}
	// ponytail: the change goes out on the caller's thread, so the full text
	// of a very large file waits for the server to drain its pipe. gopls
	// reads continuously; the ceiling is one keystroke delayed on such a file.
	if err := tab.lspWorkspace.client.DidChange(tab.lspURI, int(version), text); err != nil {
		return false
	}
	tab.lspVersion, tab.lspText = version, text
	return true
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
	// The keystroke that asks for this list arrives before the frame that
	// syncs the document, so the server still holds the text before it: a dot
	// typed at the end of a line lands past the end of the server's line, and
	// the answer is an empty list. Send the change first.
	if !tab.syncDocument(text, version) {
		return
	}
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
				// A package the file does not import yet comes with the
				// import to write, as gopls offers fmt's functions in a file
				// without its import.
				Additional: completionEdits(text, item.AdditionalTextEdits),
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

// completionEdits turns the edits a completion makes besides inserting its
// word, as the import it needs, into offsets in the text the list was asked
// for: the same text the server answered about.
func completionEdits(text string, edits []lsp.TextEdit) []editor.Edit {
	out := make([]editor.Edit, 0, len(edits))
	for _, edit := range edits {
		start := clampOffset(lsp.OffsetAt(text, edit.Range.Start), len(text))
		end := clampOffset(lsp.OffsetAt(text, edit.Range.End), len(text))
		if end < start {
			end = start
		}
		out = append(out, editor.Edit{Start: start, End: end, Text: edit.NewText})
	}
	return out
}

// clampOffset keeps an offset the server sent inside the text, as a document
// that changed under it could leave it past the end.
func clampOffset(off, size int) int {
	return min(max(off, 0), size)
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
	if tab == nil || state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		// Cmd resting on a name may be the first thing a new file sees.
		a.ensureReaderLSP(tab)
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
		contents := lsp.ParseHoverMarkdown(hover.Contents)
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
	if tab == nil || state == nil || !a.editorLSP() {
		lspLog("definition: ignored, no tab or lsp off (tab=%v state=%v)", tab != nil, state != nil)
		return
	}
	lspLog("definition: path=%s offset=%d open=%v", tab.path, offset, tab.lspOpen)
	if tab.lspWorkspace == nil || !tab.lspOpen {
		// The click may be the first thing a newly opened file sees; start the
		// server, then say why nothing happened if it still cannot answer.
		// Remember the click: once the document opens the jump is retried.
		tab.pendingDef = offset + 1
		a.ensureReaderLSP(tab)
		if tab.lspWorkspace == nil || !tab.lspOpen {
			a.showLSPNavigationHint(tab)
			return
		}
		tab.pendingDef = 0
	}
	text := state.Buffer.String()
	if offset < 0 || offset > len(text) {
		return
	}
	position := lsp.PositionAt(text, offset)
	client, uri := tab.lspWorkspace.client, tab.lspURI
	abs := a.readerTabAbsPath(tab)
	a.lspHint = t("正在查找定义…", "Looking for the definition…")
	version := state.Buffer.Version()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		locations, err := client.Definition(ctx, uri, position)
		lspLog("definition: %d locations err=%v", len(locations), err)
		if err != nil {
			// Say why, rather than asking for usages of a server that cannot answer.
			a.post(func() {
				if tab.state == state && state.Buffer.Version() == version && a.readerActive == tab {
					a.lspHint = t("语言服务出错：", "Language server error: ") + err.Error()
				}
			})
			return
		}
		if len(locations) == 0 {
			// A name whose definition the server cannot give may still have
			// usages; Cmd+click on a declaration asks for those too.
			a.post(func() {
				if tab.state == state && state.Buffer.Version() == version {
					a.readerReferences(tab, state, offset, false, false)
					return
				}
				lspLog("definition: usages dropped, state changed=%v versions %d %d", tab.state != state, state.Buffer.Version(), version)
			})
			return
		}
		location := locations[0]
		target := lsp.PathForURI(location.URI)
		if target == "" {
			return
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				lspLog("definition: jump dropped, state changed=%v versions %d %d", tab.state != state, state.Buffer.Version(), version)
				return
			}
			if filepath.Clean(target) == filepath.Clean(abs) {
				start := lsp.OffsetAt(text, location.Range.Start)
				end := lsp.OffsetAt(text, location.Range.End)
				if offset >= start && offset <= end {
					// Cmd+click on the declaration itself shows where it is used,
					// as IntelliJ's Cmd+click does, including "no usages".
					a.lspHint = ""
					a.readerReferences(tab, state, offset, false, true)
					return
				}
				a.pushNavigation()
				state.Select(start, end)
				a.lspHint = t("已在本文件中定位", "Jumped within this file")
				return
			}
			a.pushNavigation()
			a.openLocation(target, location.Range.Start.Line+1)
			a.lspHint = t("已跳转到 ", "Jumped to ") + filepath.Base(target) + ":" + strconv.Itoa(location.Range.Start.Line+1)
		})
	}()
}

// readerSignature asks the tab's server for the signature of the call at the
// caret, and shows it above the call while the text is unchanged.
func (a *App) readerSignature(tab *readerTab, state *editor.State, request editor.SignatureRequest) {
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
	client, uri := tab.lspWorkspace.client, tab.lspURI
	version := request.Version
	// Same race as the completion list: the keystroke asks before the frame
	// syncs, and a server holding the older line answers for the wrong place.
	if !tab.syncDocument(text, version) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		sig, err := client.SignatureHelp(ctx, uri, position)
		if err != nil {
			return
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			if strings.TrimSpace(sig.Label) == "" {
				state.CloseSignature()
				return
			}
			lines := []string{strings.TrimSpace(sig.Label)}
			if sig.Parameter != "" {
				lines = append(lines, "", t("当前参数：", "Parameter: ")+sig.Parameter)
			}
			if doc := strings.TrimSpace(sig.Documentation); doc != "" {
				lines = append(lines, "", truncateRunes(doc, 500))
			}
			state.ShowSignature(strings.Join(lines, "\n"))
		})
	}()
}

// formatPreview asks the active file's server to format it, and applies the
// edits as one undoable change.
func (a *App) formatPreview() {
	tab := a.readerActive
	if tab == nil || tab.external || tab.state == nil {
		return
	}
	plan := a.formatPlanFor(tab)
	if !plan.usable() {
		a.status = t("这个语言没有配置格式化器", "No formatter is configured for this language")
		return
	}
	if !plan.server() {
		a.formatPreviewThroughCommand(tab, plan.command)
		return
	}
	if !a.editorLSP() {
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

// formatPreviewThroughCommand formats the active file with the outside command
// its language names, and replaces the buffer in one undoable change.
func (a *App) formatPreviewThroughCommand(tab *readerTab, command string) {
	state := tab.state
	text := state.Buffer.String()
	version := state.Buffer.Version()
	abs := a.readerTabAbsPath(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		next, err := formatThroughCommand(ctx, command, abs, text)
		a.post(func() {
			if state != tab.state || state.Buffer.Version() != version {
				return
			}
			if err != nil {
				a.status = t("格式化失败：", "Formatting failed: ") + err.Error()
				return
			}
			if next == text {
				a.status = t("文件已经是格式化好的", "The file is already formatted")
				return
			}
			replaceBufferText(state, text, next)
			a.status = t("已格式化", "Formatted")
		})
	}()
}

// stopLSP shuts every language server down when the app is really leaving.
func (a *App) stopLSP() {
	a.lspMu.Lock()
	a.lspClosed = true
	a.lspMu.Unlock()
	a.shutdownLSP()
}

// shutdownLSP stops every running server but leaves the app able to start new
// ones: switching the language service off uses this, quitting uses stopLSP.
func (a *App) shutdownLSP() {
	a.lspMu.Lock()
	spaces := a.lspSpaces
	a.lspSpaces = nil
	a.lspMu.Unlock()
	for _, workspace := range spaces {
		a.shutdownWorkspace(workspace)
	}
}

// shutdownWorkspace stops one server and forgets it.
func (a *App) shutdownWorkspace(workspace *lspWorkspace) {
	if workspace == nil {
		return
	}
	a.lspMu.Lock()
	if a.lspSpaces[workspace.key] == workspace {
		delete(a.lspSpaces, workspace.key)
	}
	a.lspMu.Unlock()
	client := workspace.client
	if client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.Shutdown(ctx)
	}()
}
