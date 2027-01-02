package app

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// readerTab is one file open in the reading column. The App's preview fields
// mirror the active tab, so the reader's drawing code stays single-file: a
// switch stashes those fields here and restores the next tab's.
type readerTab struct {
	transient bool
	projectID string
	path      string
	// external is a file outside the project, opened from a definition and
	// read only: the file browser cannot write it.
	external bool

	text    files.Text
	errText string
	image   ui.ImageSource
	state   *editor.State
	saved   uint64
	dirtyAt time.Time

	// diffBase is the file as HEAD has it, which the editor marks its changes
	// against; diffBaseAsked keeps one read per tab until a git write clears it.
	diffBase      *editor.Buffer
	diffBaseAsked bool

	line            int
	find            string
	matchLine       int
	markdownPreview bool
	saveErr         string
	focus           bool

	loading bool
	loaded  bool

	// modTime is the disk mtime the shown text was read at: a stat that differs
	// means the file changed under the buffer. diskText/conflict hold a change
	// that arrived while the buffer was dirty -- a banner offers it, never a
	// silent overwrite of the edits.
	modTime  int64
	diskText files.Text
	conflict bool

	// LSP state: the workspace this file was opened in, the document URI the
	// server knows it by, and the buffer version of the last synced change.
	lspDoc           *rpcDocument
	lspAttempt       uint64
	lspDaemonVersion int
	lspWorkspace     *lspWorkspace
	lspURI           string
	lspLanguage      string
	lspStarting      bool
	lspOpen          bool
	lspVersion       uint64
	lspText          string
	lspHint          string
	lspDiagnostics   []lsp.Diagnostic
	// lspRetryAt delays automatic retry after a transient failure (such as an
	// SSH drop) so a broken connection does not spin on every frame, while
	// still recovering automatically once the connection comes back.
	lspRetryAt time.Time
	// lspMissing says the server is not installed, so the header can offer the
	// one-click installer instead of only showing a command to type.
	lspMissing bool
	// pendingDef is offset+1 of a Cmd-click made before the server was ready;
	// it is retried once the document opens so that click still jumps.
	pendingDef int

	// lastCompletions keeps the raw LSP items from the most recent completion
	// response so accepting an item can apply its additionalTextEdits (e.g.
	// auto-import) in the same edit flow.
	lastCompletions   []lsp.CompletionItem
	lastCompletionVer uint64
	lastCompletionAt  int

	// inlayTimer debounces textDocument/inlayHint queries for this tab.
	inlayTimer   *time.Timer
	inlayVersion uint64

	// completion is this tab's code-completion state: the request in flight,
	// the edit history and the suggestion waiting for Tab.
	completion *completionTab
}

// currentReaderTab returns the tab the preview fields belong to, adopting the
// manually set fields as a tab when a caller (or a test) started one directly.
func (a *App) currentReaderTab() *readerTab {
	if a.readerActive != nil {
		return a.readerActive
	}
	if a.previewPath == "" {
		return nil
	}
	tab := &readerTab{
		projectID:       a.activeProject,
		path:            a.previewPath,
		text:            a.preview,
		errText:         a.previewErr,
		image:           a.previewImage,
		state:           a.reader,
		saved:           a.readerSaved,
		dirtyAt:         a.readerDirtyAt,
		matchLine:       a.previewMatchLine,
		markdownPreview: a.previewMarkdownPreview,
		saveErr:         a.previewSaveErr,
		focus:           a.readerFocus,
		loaded:          true,
	}
	a.readerTabs = append(a.readerTabs, tab)
	a.readerActive = tab
	return tab
}

// findReaderTab returns the open tab for a file, or nil.
func (a *App) findReaderTab(projectID, path string, external bool) *readerTab {
	for _, tab := range a.readerTabs {
		if tab.path == path && tab.external == external && (external || tab.projectID == projectID) {
			return tab
		}
	}
	return nil
}

// openReaderTab makes a file the active tab, reusing the tab that already has
// it (and its unsaved edits), and starts reading it the first time.
func (a *App) openReaderTab(projectID, path string, external bool) *readerTab {
	tab := a.findReaderTab(projectID, path, external)
	if tab == nil {
		tab = &readerTab{
			projectID:       projectID,
			path:            path,
			external:        external,
			markdownPreview: isDocumentPreviewPath(path),
		}
		a.readerTabs = append(a.readerTabs, tab)
	}
	a.activateReaderTab(tab)
	if !tab.loaded && !tab.loading {
		a.loadReaderTab(tab)
	}
	return tab
}

// activateReaderTab restores a tab into the preview fields, after saving the
// fields of the tab that was showing.
func (a *App) activateReaderTab(tab *readerTab) {
	if tab == nil {
		return
	}
	if a.centerChat() {
		firstFile := a.readerActive == nil
		a.restoreEditor()
		// Opening the first file enters the focused editor. Explicit Agent
		// actions and the toolbar toggle still reveal the existing session.
		if firstFile {
			a.editorCollapsed = true
		}
	}
	if a.readerActive == tab {
		return
	}
	a.stashActiveReader()
	a.readerActive = tab
	a.readerTabReveal = tab
	a.readerEmpty = false
	a.previewPath = tab.path
	a.preview = tab.text
	a.previewErr = tab.errText
	a.previewImage = tab.image
	a.reader = tab.state
	if tab.state != nil {
		a.readerPath = tab.path
	} else {
		a.readerPath = ""
	}
	a.previewLine = 0
	a.previewFind = ""
	a.previewMatchLine = tab.matchLine
	a.previewMarkdownPreview = tab.markdownPreview
	a.previewSaveErr = tab.saveErr
	a.readerSaved = tab.saved
	a.readerDirtyAt = tab.dirtyAt
	a.readerFocus = tab.focus
	tab.focus = false
	a.lspHint = tab.lspHint
	if spec := a.lspInstallSpecFor(tab); spec != nil {
		a.maybePromptLSPInstall(tab, spec)
	}
	// Coming back to a tab is the moment an external edit matters.
	a.checkReaderDisk(tab, false)
}

// stashActiveReader copies the live preview fields back into the active tab:
// switching tabs, opening a diff or leaving the reader must not lose edits.
func (a *App) stashActiveReader() {
	tab := a.readerActive
	if tab == nil {
		return
	}
	if tab.path == a.previewPath {
		tab.text = a.preview
		tab.errText = a.previewErr
		tab.image = a.previewImage
	}
	tab.state = a.reader
	tab.saved = a.readerSaved
	tab.dirtyAt = a.readerDirtyAt
	tab.matchLine = a.previewMatchLine
	tab.markdownPreview = a.previewMarkdownPreview
	tab.saveErr = a.previewSaveErr
	tab.focus = a.readerFocus
	tab.lspHint = a.lspHint
}

// deactivateReader hides the reading column but keeps its tabs, so opening a
// diff, or coming back to a file, does not forget them.
func (a *App) deactivateReader() {
	a.stashActiveReader()
	a.readerActive = nil
	a.readerEmpty = false
	a.clearReaderMirror()
}

// clearReaderMirror forgets the active file without touching the tabs.
func (a *App) clearReaderMirror() {
	a.previewPath = ""
	a.preview = files.Text{}
	a.previewErr = ""
	a.previewImage = nil
	a.reader = nil
	a.readerPath = ""
	a.previewLine = 0
	a.previewFind = ""
	a.previewMatchLine = -1
	a.previewMarkdownPreview = false
	a.previewSaveErr = ""
	a.readerSaved = 0
	a.readerDirtyAt = time.Time{}
	a.readerFocus = false
}

// closeReaderTab closes one tab, saving a dirty buffer first. Closing the
// active tab shows its neighbour, or leaves the reading column when it was the
// last one.
func (a *App) closeReaderTab(tab *readerTab) {
	if tab == nil {
		return
	}
	a.saveReaderTab(tab)
	a.closeLSPDocument(tab)
	index := -1
	for i, candidate := range a.readerTabs {
		if candidate == tab {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	a.readerTabs = append(a.readerTabs[:index], a.readerTabs[index+1:]...)
	// A closed file's annotate view and its gutter card go with it.
	if a.blame != nil && a.blame.tab == tab {
		a.blame = nil
	}
	if a.gutterMenuTab == tab {
		a.gutterMenuOpen = false
		a.gutterMenuTab = nil
	}
	if a.readerActive != tab {
		return
	}
	a.readerActive = nil
	a.clearReaderMirror()
	if len(a.readerTabs) == 0 {
		a.editorExpanded = false
		a.editorHistory = false
		a.editorCollapsed = false
		a.readerEmpty = true
		return
	}
	if index >= len(a.readerTabs) {
		index = len(a.readerTabs) - 1
	}
	a.activateReaderTab(a.readerTabs[index])
	a.readerFocus = true
}

// closeFrontTab closes the active tab inside the current Activity Rail group.
// In Agent mode, an expanded Inspector collapses back to the side dock first.
func (a *App) closeFrontTab() {
	switch a.mode() {
	case workspace.Agent:
		if tab := a.activeExpandedInspectorTab(); tab != nil {
			tab.agentInspectorExpanded = false
			return
		}
		if a.activeTab != "" {
			a.closeTab(a.activeTab)
		}
	case workspace.Code:
		if a.centerChat() {
			if session := a.runs.Get(a.activeTab); session != nil && session.Term() == nil && session.ProjectID == a.activeProject {
				a.requestClose(session)
			}
			return
		}
		if tab := a.readerActive; tab != nil {
			a.closeReaderTab(tab)
		}
	case workspace.Git:
		switch a.frontKind() {
		case "diff":
			if a.diffActive != nil {
				a.closeDiffTab(a.diffActive)
			}
		case "commit":
			if a.commitActive != nil {
				a.closeCommitTab(a.commitActive)
			}
		case "branch":
			if a.branchActive != nil {
				a.closeBranchTab(a.branchActive)
			}
		case "workbench":
			a.closeWorkbenchTab()
		}
	}
}

// closeAllReaderTabs closes every open file, as leaving the reader does.
func (a *App) closeAllReaderTabs() {
	tabs := append([]*readerTab(nil), a.readerTabs...)
	for _, tab := range tabs {
		a.closeReaderTab(tab)
	}
	a.readerTabs = nil
	a.readerActive = nil
	a.readerEmpty = false
	a.clearReaderMirror()
}

// loadReaderTab reads one tab's text, image or error in the background, and
// applies it only if the tab is still open.
func (a *App) loadReaderTab(tab *readerTab) {
	if tab == nil || tab.loading {
		return
	}
	tab.loading = true
	if tab.external {
		go a.loadExternalReader(tab)
		return
	}
	project, ok := a.project(tab.projectID)
	if !ok {
		tab.loading = false
		tab.loaded = true
		return
	}
	dir := project.Path
	if isImagePath(tab.path) {
		go a.loadReaderImage(tab, dir)
		return
	}
	path := tab.path
	hydrate := project.Remote != "" && !tab.loaded
	// Stale-while-revalidate: the cached text shows at once, the read below
	// replaces it with the server's current content.
	if project.Remote != "" && !tab.loaded {
		if raw, ok := a.remoteCache.Peek("file", project.ID+":"+path); ok {
			tab.text = files.Text{Path: path, Text: raw, Bytes: len(raw), Lines: strings.Count(raw, "\n") + 1}
			tab.loaded = true
		}
	}
	go func() {
		if hydrate {
			if raw, ok := a.remoteCache.Get("file", project.ID+":"+path); ok {
				text := files.Text{Path: path, Text: raw, Bytes: len(raw), Lines: strings.Count(raw, "\n") + 1}
				a.post(func() {
					if a.readerTabOpen(tab) && tab.loading && !tab.loaded {
						tab.text = text
						tab.loaded = true
						if a.readerActive == tab {
							a.preview = text
						}
					}
				})
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		text, err := a.filesFor(project.ID).Read(ctx, dir, path)
		a.post(func() {
			tab.loading = false
			tab.loaded = true
			if !a.readerTabOpen(tab) {
				return
			}
			if err != nil {
				tab.errText = err.Error()
			} else {
				if project.Remote != "" && !text.Binary {
					a.remoteCache.Put("file", project.ID+":"+path, text.Text)
				}
				a.applyReaderText(tab, text)
			}
			if a.readerActive == tab {
				a.preview = tab.text
				a.previewErr = tab.errText
				a.previewImage = nil
				a.ensureReaderLSP(tab)
			}
		})
	}()
}

// loadExternalReader reads a file outside the project. It is never written:
// the reader shows it with ReadOnly set.
func (a *App) loadExternalReader(tab *readerTab) {
	path := tab.path
	if isImagePath(path) {
		go a.loadReaderImage(tab, "")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		text, err := a.readExternalText(ctx, path)
		a.post(func() {
			tab.loading = false
			tab.loaded = true
			if !a.readerTabOpen(tab) {
				return
			}
			if err != nil {
				tab.errText = err.Error()
			} else {
				tab.text = text
				tab.errText = ""
			}
			if a.readerActive == tab {
				a.preview = tab.text
				a.previewErr = tab.errText
				a.previewImage = nil
			}
		})
	}()
}

// loadReaderImage decodes a tab's picture; dir is the project root, empty for
// an external file whose path is already absolute.
func (a *App) loadReaderImage(tab *readerTab, dir string) {
	path := tab.path
	if dir != "" {
		path = filepath.Join(dir, path)
	}
	var data []byte
	var err error
	if dir != "" && !tab.external {
		if p, ok := a.project(tab.projectID); ok {
			data, err = a.readProjectImage(p, tab.path)
		} else {
			err = errProjectUnavailable
		}
	} else {
		data, err = a.readExternalFileBytes(context.Background(), path)
	}
	if err != nil {
		a.post(func() {
			tab.loading = false
			tab.loaded = true
			tab.errText = err.Error()
			if a.readerActive == tab {
				a.previewErr = tab.errText
			}
		})
		return
	}
	source, err := ui.DecodeImage(data)
	a.post(func() {
		tab.loading = false
		tab.loaded = true
		if !a.readerTabOpen(tab) {
			return
		}
		if err != nil {
			tab.errText = t("无法解码图片：", "Could not decode image: ") + err.Error()
		} else {
			tab.image = source
		}
		if a.readerActive == tab {
			a.previewImage = tab.image
			a.previewErr = tab.errText
		}
	})
}

// readProjectImage fetches a project picture's bytes over the daemon: the
// base64 read is the same payload an ACP image block rides. Local and remote
// projects share the path so neither falls back to this machine's disk.
func (a *App) readProjectImage(p projects.Project, rel string) ([]byte, error) {
	return a.readProjectImageAt(p, p.Path, rel)
}

// readProjectImageAt is readProjectImage rooted at directory instead of the
// project root, for Agent tabs whose workspace can be a subdirectory or
// worktree of the project.
func (a *App) readProjectImageAt(p projects.Project, directory, rel string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b64, err := a.filesForProject(p).ReadBase64(ctx, directory, rel)
	if err == nil {
		return base64.StdEncoding.DecodeString(b64)
	}
	if !isPayloadTooLarge(err) {
		return nil, err
	}
	// A full-resolution answer would overflow one frame: ask the daemon for its
	// bounded preview rendering of the same picture instead of touching disk.
	var preview files.Preview
	params := map[string]any{"host": p.Remote, "roots": []string{directory}, "path": rel}
	if perr := a.daemonCall(ctx, protocol.MethodFilesPreview, params, &preview); perr != nil {
		return nil, mapFilesError(perr)
	}
	if preview.Kind != "image" || preview.Data == "" {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(preview.Data)
}

// readerTabOpen reports whether tab is still in the strip.
func (a *App) readerTabOpen(tab *readerTab) bool {
	for _, candidate := range a.readerTabs {
		if candidate == tab {
			return true
		}
	}
	return false
}

// applyReaderText is the single place a fresh disk read reaches a tab: a clean
// buffer takes it (Buffer.Reset keeps caret, scroll and folds, as VS Code
// reloads), a dirty one only gets the conflict banner -- edits are never
// overwritten by a reload.
func (a *App) applyReaderText(tab *readerTab, text files.Text) {
	if text.Text == tab.text.Text && text.ModTime == tab.modTime {
		return
	}
	if tab.state != nil && tab.state.Buffer.Version() != tab.saved {
		tab.diskText, tab.conflict = text, true
		return
	}
	tab.text, tab.errText, tab.modTime, tab.conflict = text, "", text.ModTime, false
	if tab.state != nil {
		tab.state.Buffer.Reset(text.Text)
		tab.saved = tab.state.Buffer.Version()
		tab.syncDocument(text.Text, tab.saved)
	}
	if a.readerActive == tab {
		a.preview = tab.text
		a.previewErr = tab.errText
		a.previewImage = nil
		a.ensureReaderLSP(tab)
	}
}

// discardToDisk is the banner's explicit "reload": the only path that drops
// unsaved edits, and only because the user asked for the disk's text.
func (a *App) discardToDisk(tab *readerTab) {
	text := tab.diskText
	tab.text, tab.errText, tab.modTime, tab.conflict = text, "", text.ModTime, false
	if tab.state != nil {
		tab.state.Buffer.Reset(text.Text)
		tab.saved = tab.state.Buffer.Version()
		tab.syncDocument(text.Text, tab.saved)
	}
	if a.readerActive == tab {
		a.preview = tab.text
		a.previewErr = tab.errText
		a.previewImage = nil
		a.ensureReaderLSP(tab)
	}
}

// checkReaderDisk stats the tab's file and reloads only when it changed, so
// the focus and activate triggers cost one stat, not a read per open file.
// shortcut: no realtime watch -- focus, activate, agent.changes and the manual
// refresh are the four triggers; add fsnotify if second-level notice is needed.
func (a *App) checkReaderDisk(tab *readerTab, force bool) {
	if tab == nil || tab.external || tab.loading || !tab.loaded || tab.text.Binary {
		return
	}
	modTime := tab.modTime
	if modTime == 0 && !force {
		return // an older daemon reports no mtime: nothing to compare
	}
	project, ok := a.project(tab.projectID)
	if !ok {
		return
	}
	path := tab.path
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		svc := a.filesForProject(project)
		info, err := svc.Stat(ctx, project.Path, path)
		if err != nil {
			return // gone or unreadable: the next open reports it
		}
		if !force && info.ModTime == modTime {
			return
		}
		text, err := svc.Read(ctx, project.Path, path)
		if err != nil {
			return
		}
		a.post(func() {
			if a.readerTabOpen(tab) {
				a.applyReaderText(tab, text)
			}
		})
	}()
}

// readerTabDirty reports whether a tab holds edits not written to disk.
func (a *App) readerTabDirty(tab *readerTab) bool {
	return tab != nil && !tab.external && tab.state != nil && tab.state.Buffer.Version() != tab.saved
}

// Use the same useful path labels in the editor and its open-file list.
func (a *App) readerTabDisplayName(tab *readerTab) string {
	base := filepath.Base(tab.path)
	for _, other := range a.readerTabs {
		if other != tab && filepath.Base(other.path) == base {
			dir := filepath.Dir(tab.path)
			if dir == "." {
				dir = t("项目根目录", "Project root")
			}
			if pr, ok := a.project(tab.projectID); ok && other.projectID != tab.projectID {
				dir = pr.Name + " / " + dir
			}
			return base + " · " + dir
		}
	}
	return base
}
func (a *App) readerTabTooltip(tab *readerTab) string {
	path := a.readerTabAbsPath(tab)
	if path == "" {
		path = tab.path
	}
	if pr, ok := a.project(tab.projectID); ok && pr.Remote != "" && !tab.external {
		return pr.Remote + " · " + path
	}
	return path
}

// readerTabAbsPath is the absolute path of a tab's file.
func (a *App) readerTabAbsPath(tab *readerTab) string {
	if tab == nil {
		return ""
	}
	if tab.external || filepath.IsAbs(tab.path) {
		return filepath.Clean(tab.path)
	}
	if project, ok := a.project(tab.projectID); ok {
		return filepath.Join(project.Path, filepath.FromSlash(tab.path))
	}
	return ""
}

// openLocation opens a definition's target: a project file reuses the reader's
// project path and editing, while a file outside the project opens read only.
func (a *App) openLocation(path string, line int) {
	if path == "" {
		return
	}
	abs := path
	if !filepath.IsAbs(abs) {
		if project, ok := a.project(a.activeProject); ok {
			abs = filepath.Join(project.Path, filepath.FromSlash(path))
		}
	}
	if project, ok := a.project(a.activeProject); ok {
		if rel, err := filepath.Rel(project.Path, abs); err == nil && rel != ".." &&
			!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			a.openPreviewAt(a.activeProject, filepath.ToSlash(rel), line)
			return
		}
	}
	a.openExternalPreview(abs, line)
}

// openExternalPreview shows a file outside the project, read only.
func (a *App) openExternalPreview(path string, line int) {
	tab := a.openReaderTab(a.activeProject, path, true)
	tab.line = line
	a.previewLine = line
	a.readerFocus = true
}

// closeLSPDocument tells the tab's server the document is gone; the server
// itself stays up for the workspace's other files.
func (a *App) closeLSPDocument(tab *readerTab) {
	if tab == nil || !tab.lspOpen || tab.lspWorkspace == nil {
		return
	}
	client, uri := tab.languageClient(), tab.lspURI
	tab.lspOpen = false
	go func() { _ = client.DidClose(uri) }()
}
