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
	"unicode/utf8"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// lspWorkspace is one language server process indexing one root. Files in the
// same root share it, so opening a second Go file does not start gopls again.
type lspWorkspace struct {
	key                string
	host               string
	spec               *lsp.ServerSpec
	root               string
	client             *lsp.Client
	syncKind           int
	supportsInlayHints bool
	supportsResolve    bool
}

// alive reports whether the workspace's JSON-RPC client is still connected.
func (w *lspWorkspace) alive() bool {
	return w != nil && w.client != nil && w.client.Err() == nil
}

// lspRequestTimeout returns a wider timeout for SSH-hosted servers so remote
// round trips do not spuriously time out.
func lspRequestTimeout(tab *readerTab) time.Duration {
	if tab != nil && tab.lspWorkspace != nil && tab.lspWorkspace.host != "" {
		return 8 * time.Second
	}
	return 4 * time.Second
}

// lspServerMissing says no executable for a spec was found on PATH or in the
// usual install directories; its text is the install hint.
type lspServerMissing struct{ spec *lsp.ServerSpec }

func (e lspServerMissing) Error() string { return lsp.InstallHint(e.spec) }

// resetTabLSP clears a tab's attached server state so the next interaction can
// reconnect cleanly.
func (a *App) resetTabLSP(tab *readerTab) {
	if tab == nil {
		return
	}
	if tab.inlayTimer != nil {
		tab.inlayTimer.Stop()
		tab.inlayTimer = nil
	}
	tab.lspWorkspace = nil
	tab.lspOpen = false
	tab.lspURI = ""
	tab.lspVersion = 0
	tab.lspText = ""
	tab.lspHint = ""
	tab.lspDiagnostics = nil
	tab.lspRetryAt = time.Time{}
	tab.lastCompletions = nil
	tab.lastCompletionVer = 0
	if tab.state != nil {
		tab.state.SetInlays(nil)
	}
}

// dropRemoteLSPWorkspaces evicts every language server tied to host when its
// SSH tunnel drops, resetting affected tabs so they restart cleanly on demand.
func (a *App) dropRemoteLSPWorkspaces(host string) {
	if host == "" {
		return
	}
	a.lspMu.Lock()
	var dead []*lspWorkspace
	for key, ws := range a.lspSpaces {
		if ws != nil && ws.host == host {
			dead = append(dead, ws)
			delete(a.lspSpaces, key)
		}
	}
	a.lspMu.Unlock()
	for _, ws := range dead {
		a.shutdownWorkspace(ws)
	}
	for _, tab := range a.readerTabs {
		if tab == nil {
			continue
		}
		if tab.lspWorkspace != nil && tab.lspWorkspace.host == host {
			a.resetTabLSP(tab)
			continue
		}
		if p, ok := a.project(tab.projectID); ok && p.Remote == host && !tab.lspMissing {
			tab.lspHint = ""
			tab.lspRetryAt = time.Time{}
		}
	}
}

// ensureLiveLSP checks that tab has a live, open language server, evicting and
// restarting dead workspaces automatically.
func (a *App) ensureLiveLSP(tab *readerTab) bool {
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return false
	}
	if tab.lspWorkspace != nil && !tab.lspWorkspace.alive() {
		dead := tab.lspWorkspace
		a.shutdownWorkspace(dead)
		a.resetTabLSP(tab)
	}
	if tab.lspWorkspace == nil || !tab.lspOpen {
		a.ensureReaderLSP(tab)
		return tab.lspWorkspace != nil && tab.lspOpen && tab.lspWorkspace.alive()
	}
	return true
}

// ensureReaderLSP starts the tab's language server once. It runs on the UI
// thread and hands the slow part to a goroutine, which comes back through post.
func (a *App) ensureReaderLSP(tab *readerTab) {
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace != nil {
		if !tab.lspWorkspace.alive() {
			dead := tab.lspWorkspace
			a.shutdownWorkspace(dead)
			a.resetTabLSP(tab)
		} else {
			a.openLSPDocument(tab)
			return
		}
	}
	if tab.lspStarting || tab.lspURI != "" {
		return
	}
	if tab.lspHint != "" {
		if tab.lspMissing || tab.lspRetryAt.IsZero() || time.Now().Before(tab.lspRetryAt) {
			return
		}
		tab.lspHint = ""
		tab.lspRetryAt = time.Time{}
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
					tab.lspRetryAt = time.Time{}
					a.maybePromptLSPInstall(tab, missing.spec)
				} else {
					// Transient failures (SSH hiccup, remote indexing timeout)
					// become eligible to retry after a short cooldown.
					tab.lspRetryAt = time.Now().Add(5 * time.Second)
				}
				if a.readerActive == tab {
					a.lspHint = tab.lspHint
				}
				return
			}
			tab.lspMissing = false
			tab.lspRetryAt = time.Time{}
			tab.lspWorkspace = workspace
			tab.lspURI = lsp.DocumentURI(abs)
			tab.lspLanguage = lsp.LanguageIDForPath(abs)
			if tab.lspLanguage == "" {
				tab.lspLanguage = spec.LanguageID
			}
			a.bindLSP(tab.state, tab)
			a.openLSPDocument(tab)
			if tab.lspOpen {
				a.scheduleInlayHints(tab)
			}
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
		if !workspace.alive() || workspace.spec == nil || workspace.host != host {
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
	if !tab.lspWorkspace.alive() {
		dead := tab.lspWorkspace
		a.shutdownWorkspace(dead)
		a.resetTabLSP(tab)
		return
	}
	if tab.lspURI == "" || tab.lspLanguage == "" {
		return
	}
	version := int(tab.state.Buffer.Version())
	text := tab.state.Buffer.String()
	if err := tab.lspWorkspace.client.DidOpen(tab.lspURI, tab.lspLanguage, version, text); err != nil {
		tab.lspHint = t("语言服务不可用：", "Language server unavailable: ") + err.Error()
		tab.lspRetryAt = time.Now().Add(5 * time.Second)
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
	var stale *lspWorkspace
	a.lspMu.Lock()
	if workspace := a.lspSpaces[key]; workspace != nil {
		if workspace.alive() {
			a.lspMu.Unlock()
			return workspace, nil
		}
		delete(a.lspSpaces, key)
		stale = workspace
	}
	a.lspMu.Unlock()
	a.shutdownWorkspace(stale)

	startedSpec := spec
	var client *lsp.Client
	var err error
	if host != "" {
		// Ensure the SSH ControlMaster is up before spawning the remote LSP so
		// it reuses the multiplexed socket and never stalls on auth prompts.
		masterCtx, masterCancel := context.WithTimeout(context.Background(), a.remoteConnectTimeout())
		masterErr := ensureSSHMaster(masterCtx, host, a.remoteConnectTimeout())
		masterCancel()
		if masterErr != nil {
			return nil, masterErr
		}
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
	initTimeout := 20 * time.Second
	if host != "" {
		initTimeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), initTimeout)
	defer cancel()
	uri := lsp.DocumentURI(root)
	client.SetRootURI(uri)
	processID := os.Getpid()
	if host != "" {
		// The client's PID is meaningless on the server and must not be
		// watched there for parent-death.
		processID = 0
	}
	initResult, err := client.Initialize(ctx, lsp.InitializeParams{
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
					"completionItem": map[string]any{
						"snippetSupport":      true,
						"documentationFormat": []string{"markdown", "plaintext"},
						"resolveSupport": map[string]any{
							"properties": []string{"documentation", "detail", "additionalTextEdits"},
						},
					},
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
							"valueSet": []string{"quickfix", "refactor", "source.organizeImports"},
						},
					},
				},
				"references":         map[string]any{"dynamicRegistration": false},
				"rename":             map[string]any{"dynamicRegistration": false, "prepareSupport": false},
				"publishDiagnostics": map[string]any{"relatedInformation": false},
				"inlayHint":          map[string]any{"dynamicRegistration": false},
				"documentSymbol": map[string]any{
					"dynamicRegistration":               false,
					"hierarchicalDocumentSymbolSupport": true,
				},
			},
			"workspace": map[string]any{
				"workspaceFolders": true,
				"configuration":    true,
				"symbol":           map[string]any{"dynamicRegistration": false},
			},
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

	supportsResolve := initResult.Capabilities.CompletionProvider != nil &&
		initResult.Capabilities.CompletionProvider.ResolveProvider
	workspace := &lspWorkspace{
		key:                key,
		host:               host,
		spec:               startedSpec,
		root:               root,
		client:             client,
		syncKind:           initResult.Capabilities.SyncKind(),
		supportsInlayHints: initResult.Capabilities.HasInlayHints(),
		supportsResolve:    supportsResolve,
	}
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
	if existing := a.lspSpaces[key]; existing != nil && existing.alive() {
		a.lspMu.Unlock()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.Shutdown(shutdownCtx)
		cancel()
		return existing, nil
	}
	stale = a.lspSpaces[key]
	a.lspSpaces[key] = workspace
	a.lspMu.Unlock()
	a.shutdownWorkspace(stale)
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
		return
	}
	state.OnDefinition = func(offset int) {
		lspLog("cmd+click: path=%s offset=%d", tab.path, offset)
		a.readerDefinition(tab, state, offset)
	}
	if tab.external {
		state.OnCompletion = nil
		return
	}
	state.OnCompletion = func(request editor.CompletionRequest) {
		a.readerCompletion(tab, state, request)
	}
}

// computeIncrementalChange computes a single minimal LSP ContentChange from
// oldText to newText using common prefix/suffix on UTF-8 rune boundaries.
func computeIncrementalChange(oldText, newText string) (lsp.ContentChange, bool) {
	if oldText == newText {
		return lsp.ContentChange{}, false
	}
	// Common prefix aligned to UTF-8 rune boundary.
	prefix := 0
	minLen := min(len(oldText), len(newText))
	for prefix < minLen && oldText[prefix] == newText[prefix] {
		prefix++
	}
	for prefix > 0 && prefix < minLen && !utf8.RuneStart(oldText[prefix]) {
		prefix--
	}
	// Common suffix not overlapping prefix, aligned to UTF-8 rune boundary.
	oldEnd := len(oldText)
	newEnd := len(newText)
	for oldEnd > prefix && newEnd > prefix && oldText[oldEnd-1] == newText[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for oldEnd < len(oldText) && !utf8.RuneStart(oldText[oldEnd]) {
		oldEnd++
	}
	for newEnd < len(newText) && !utf8.RuneStart(newText[newEnd]) {
		newEnd++
	}
	rng := lsp.Range{
		Start: lsp.PositionAt(oldText, prefix),
		End:   lsp.PositionAt(oldText, oldEnd),
	}
	return lsp.ContentChange{
		Range: &rng,
		Text:  newText[prefix:newEnd],
	}, true
}

// syncDocument sends the text the editor holds when the server's copy is
// older. Input handlers ask for completions and signatures before the frame's
// sync runs, so they send the change themselves; syncReaderLSP then sees the
// version and stays quiet.
func (tab *readerTab) syncDocument(text string, version uint64) bool {
	if !tab.lspWorkspace.alive() || !tab.lspOpen {
		return false
	}
	if tab.lspVersion >= version {
		return true
	}
	var err error
	if tab.lspWorkspace.syncKind == 2 && tab.lspText != "" {
		if change, ok := computeIncrementalChange(tab.lspText, text); ok {
			err = tab.lspWorkspace.client.DidChangeIncremental(tab.lspURI, int(version), []lsp.ContentChange{change})
			if err != nil {
				return false
			}
			tab.lspVersion, tab.lspText = version, text
			return true
		}
	}
	err = tab.lspWorkspace.client.DidChange(tab.lspURI, int(version), text)
	if err != nil {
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
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return
	}
	if tab.lspWorkspace != nil && !tab.lspWorkspace.alive() {
		a.ensureLiveLSP(tab)
		return
	}
	if !tab.lspOpen || tab.lspWorkspace == nil {
		return
	}
	version := tab.state.Buffer.Version()
	if version == tab.lspVersion {
		return
	}
	prevText := tab.lspText
	text := tab.state.Buffer.String()
	a.maybeApplyCompletionAutoImport(tab, tab.state, prevText, text, version)
	// Refresh text/version in case auto-import updated the buffer synchronously.
	version = tab.state.Buffer.Version()
	text = tab.state.Buffer.String()
	if !tab.syncDocument(text, version) {
		return
	}
	a.scheduleInlayHints(tab)
	// Trigger signature help automatically when typing '(' or ','.
	a.maybeTriggerSignatureHelp(tab, tab.state, prevText, text)
}

// maybeApplyCompletionAutoImport checks whether the edit that just occurred
// matches an accepted completion item that carries auto-import edits (either
// inline or via completionItem/resolve).
func (a *App) maybeApplyCompletionAutoImport(tab *readerTab, state *editor.State, before, after string, version uint64) {
	if tab == nil || state == nil || len(tab.lastCompletions) == 0 || !tab.lspWorkspace.alive() {
		return
	}
	if version != tab.lastCompletionVer+1 {
		tab.lastCompletions = nil
		return
	}
	start := tab.lastCompletionAt
	items := tab.lastCompletions
	tab.lastCompletions = nil
	if start < 0 || start > len(after) {
		return
	}
	cursor := state.Cursor()
	if cursor <= start || cursor > len(after) {
		return
	}
	inserted := after[start:cursor]
	if inserted == "" {
		return
	}
	var matched *lsp.CompletionItem
	for i := range items {
		plain := lsp.CompletionText(items[i])
		if plain == inserted || items[i].Label == inserted || strings.HasPrefix(plain, inserted) {
			if len(items[i].AdditionalTextEdits) > 0 || (tab.lspWorkspace.supportsResolve && len(items[i].Data) > 0) {
				itemCopy := items[i]
				matched = &itemCopy
				break
			}
		}
	}
	if matched == nil {
		return
	}
	if len(matched.AdditionalTextEdits) > 0 {
		if next, ok := applyTextEdits(after, matched.AdditionalTextEdits); ok && next != after {
			delta := len(next) - len(after)
			replaceBufferTextKeepCaret(state, after, next, cursor+delta)
		}
		return
	}
	client := tab.lspWorkspace.client
	resolveItem := *matched
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), lspRequestTimeout(tab))
		defer cancel()
		resolved, err := client.ResolveCompletionItem(ctx, resolveItem)
		if err != nil || len(resolved.AdditionalTextEdits) == 0 {
			return
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			cur := state.Buffer.String()
			curPos := state.Cursor()
			if next, ok := applyTextEdits(cur, resolved.AdditionalTextEdits); ok && next != cur {
				delta := len(next) - len(cur)
				replaceBufferTextKeepCaret(state, cur, next, curPos+delta)
			}
		})
	}()
}

// replaceBufferTextKeepCaret replaces the buffer in one undoable edit and
// places the caret at targetCaret (clamped to buffer bounds).
func replaceBufferTextKeepCaret(state *editor.State, old, text string, targetCaret int) {
	if targetCaret < 0 {
		targetCaret = 0
	}
	if targetCaret > len(text) {
		targetCaret = len(text)
	}
	state.Buffer.Transact(func() {
		state.Buffer.Edit(editor.Edit{Start: 0, End: len(old), Text: text})
	})
	state.Select(targetCaret, targetCaret)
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
			tab.lspDiagnostics = append([]lsp.Diagnostic(nil), params.Diagnostics...)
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
	if !a.ensureLiveLSP(tab) {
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
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		items, err := client.Completion(ctx, uri, position)
		if err != nil {
			return
		}
		completions := make([]editor.Completion, 0, len(items))
		kept := make([]lsp.CompletionItem, 0, min(len(items), 2000))
		for _, item := range items {
			if item.Label == "" {
				continue
			}
			comp := editor.Completion{
				Label:         item.Label,
				Detail:        lsp.CompletionDetail(item),
				Kind:          completionKind(item.Kind),
				Insert:        lsp.CompletionText(item),
				Documentation: lsp.CompletionDocumentation(item),
				FilterText:    item.FilterText,
			}
			if raw, ok := lsp.CompletionSnippetRaw(item); ok {
				if parsed, err := editor.ParseSnippet(raw); err == nil {
					comp.Snippet = parsed
				}
			}
			completions = append(completions, comp)
			kept = append(kept, item)
			if len(completions) >= 2000 {
				break
			}
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			tab.lastCompletions = kept
			tab.lastCompletionVer = version
			tab.lastCompletionAt = start
			// The list is the more explicit offer: an inline prediction yields to it.
			a.dropCompletion(tab, state)
			state.ShowCompletions(start, completions)
		})
	}()
}

// scheduleInlayHints debounces inlay hint refreshes for the visible viewport.
func (a *App) scheduleInlayHints(tab *readerTab) {
	if tab == nil || tab.state == nil || !a.editorLSP() {
		return
	}
	if !tab.lspWorkspace.alive() || !tab.lspOpen || !tab.lspWorkspace.supportsInlayHints {
		return
	}
	if !settingsBool(a.settingsValues, true, "editor", "inlayHints") {
		tab.state.SetInlays(nil)
		return
	}
	if tab.inlayTimer != nil {
		tab.inlayTimer.Stop()
	}
	tab.inlayTimer = time.AfterFunc(300*time.Millisecond, func() {
		a.post(func() {
			tab.inlayTimer = nil
			a.readerInlayHints(tab)
		})
	})
}

// readerInlayHints fetches LSP inlay hints for the visible viewport (+/- 20 lines)
// and applies them to editor.State.SetInlays.
func (a *App) readerInlayHints(tab *readerTab) {
	if tab == nil || tab.state == nil || !a.editorLSP() || !tab.lspWorkspace.alive() || !tab.lspOpen || !tab.lspWorkspace.supportsInlayHints {
		return
	}
	state := tab.state
	text := state.Buffer.String()
	version := state.Buffer.Version()
	if !tab.syncDocument(text, version) {
		return
	}
	firstLine, lastLine := state.VisibleLines()
	startLine := max(firstLine-20, 0)
	totalLines := strings.Count(text, "\n") + 1
	endLine := min(lastLine+20, max(totalLines-1, 0))
	rng := lsp.Range{
		Start: lsp.Position{Line: startLine, Character: 0},
		End:   lsp.Position{Line: endLine + 1, Character: 0},
	}
	client, uri := tab.lspWorkspace.client, tab.lspURI
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		hints, err := client.InlayHints(ctx, uri, rng)
		if err != nil {
			return
		}
		inlays := make([]editor.Inlay, 0, len(hints))
		for _, hint := range hints {
			label := strings.TrimSpace(lsp.InlayHintLabel(hint.Label))
			if label == "" {
				continue
			}
			if hint.PaddingLeft {
				label = " " + label
			}
			if hint.PaddingRight {
				label = label + " "
			}
			off := clampOffset(lsp.OffsetAt(text, hint.Position), len(text))
			inlays = append(inlays, editor.Inlay{
				Offset:   off,
				Text:     label,
				Trailing: hint.Kind == 1, // type hints sit after the identifier
				Ellipsis: "…",
			})
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			tab.inlayVersion = version
			state.SetInlays(inlays)
		})
	}()
}

// maybeTriggerSignatureHelp opens signature help when the user types '(' or ','
// and closes it when ')' is typed.
func (a *App) maybeTriggerSignatureHelp(tab *readerTab, state *editor.State, before, after string) {
	if tab == nil || state == nil || len(after) != len(before)+1 {
		if a.sigHelpOpen && a.sigHelpTab == tab {
			a.sigHelpOpen = false
		}
		return
	}
	cursor := state.Cursor()
	if cursor <= 0 || cursor > len(after) {
		return
	}
	ch := after[cursor-1]
	switch ch {
	case '(', ',':
		a.readerSignatureHelp(tab, state, cursor)
	case ')':
		if a.sigHelpOpen && a.sigHelpTab == tab {
			a.sigHelpOpen = false
		}
	}
}

// readerSignatureHelp queries textDocument/signatureHelp and opens the floating
// parameter signature card above the caret.
func (a *App) readerSignatureHelp(tab *readerTab, state *editor.State, offset int) {
	if tab == nil || state == nil || !a.editorLSP() {
		return
	}
	if !a.ensureLiveLSP(tab) {
		return
	}
	text := state.Buffer.String()
	if offset < 0 || offset > len(text) {
		return
	}
	version := state.Buffer.Version()
	if !tab.syncDocument(text, version) {
		return
	}
	pos := lsp.PositionAt(text, offset)
	client, uri := tab.lspWorkspace.client, tab.lspURI
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		sig, err := client.SignatureHelp(ctx, uri, pos)
		if err != nil || strings.TrimSpace(sig.Label) == "" {
			a.post(func() {
				if a.sigHelpTab == tab {
					a.sigHelpOpen = false
				}
			})
			return
		}
		a.post(func() {
			if tab.state != state || state.Buffer.Version() != version {
				return
			}
			a.sigHelp = sig
			a.sigHelpTab = tab
			a.sigHelpVersion = version
			a.sigHelpOpen = true
		})
	}()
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
	if !a.ensureLiveLSP(tab) {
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
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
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
	if !a.ensureLiveLSP(tab) {
		// The click may be the first thing a newly opened file sees; start the
		// server, then say why nothing happened if it still cannot answer.
		// Remember the click: once the document opens the jump is retried.
		tab.pendingDef = offset + 1
		a.showLSPNavigationHint(tab)
		return
	}
	tab.pendingDef = 0
	text := state.Buffer.String()
	if offset < 0 || offset > len(text) {
		return
	}
	position := lsp.PositionAt(text, offset)
	client, uri := tab.lspWorkspace.client, tab.lspURI
	abs := a.readerTabAbsPath(tab)
	a.lspHint = t("正在查找定义…", "Looking for the definition…")
	version := state.Buffer.Version()
	timeout := lspRequestTimeout(tab)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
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
	if !a.ensureLiveLSP(tab) {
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
