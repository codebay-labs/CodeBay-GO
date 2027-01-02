package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// openPreviewAt opens a file and asks the reader to show a line, which is what
// a path click in the terminal carries.
func (a *App) openPreviewAt(projectID, path string, line int) {
	// Choosing a file is a move to the code workspace; the terminal and the
	// patch keep their state in the other modes.
	if a.mode() != workspace.Code {
		a.jumpToMode(workspace.Code, "")
	}
	tab := a.openReaderTab(projectID, path, false)
	tab.line = line
	a.previewLine = line
	a.readerFocus = true
}

// openPreview reads a project file into the reader column from its start.
func (a *App) openPreview(projectID, path string) {
	a.openPreviewAt(projectID, path, 0)
}

// loadPreview opens a project file in the reader's tabs, keeping one that is
// already open (and its unsaved text).
func (a *App) loadPreview(projectID, path string) {
	if a.mode() != workspace.Code {
		a.jumpToMode(workspace.Code, "")
	}
	a.openReaderTab(projectID, path, false)
}

// isImagePath reports whether the reader can draw the file instead of reading
// it as text.
func isImagePath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return true
	}
	return false
}

// isCSVPath reports whether the reader shows the file as a table.
func isCSVPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".csv", ".tsv":
		return true
	}
	return false
}

func isDocumentPreviewPath(path string) bool {
	return isMarkdownPath(path) || isCSVPath(path)
}

// csvTable draws the head of a CSV or TSV file: rows of cells, cut at 200 rows
// and 12 columns so a huge export cannot stall a frame.
func csvTable(path, text string) {
	delimiter := ","
	if strings.HasSuffix(strings.ToLower(path), ".tsv") {
		delimiter = "\t"
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > 200 {
		lines = lines[:200]
	}
	p := Light()
	listUI(nil, len(lines), func(i int) {
		ui.Row().Key(i).Style(s.Padding(2, 14), s.Gap(12)).Children(func() {
			ui.Textf("%3d", i+1).Style(s.Font("SF Mono"), s.FontSize(10), s.TextColor(p.Faint))
			cells := strings.Split(lines[i], delimiter)
			if len(cells) > 12 {
				cells = cells[:12]
			}
			for _, cell := range cells {
				ui.Text(cell).Style(s.Font("SF Mono"), s.FontSize(11), s.TextColor(p.Ink), s.MaxWidth(180), s.MaxLines(1), s.Ellipsis("…"))
			}
		})
	}).Style(s.Grow(1))
}

// readerFindState is the editor a Cmd+F searches while reading a file: the
// file's own editor, or nil when the reader shows a page, a table, or an image
// instead, where the chord belongs to the session's find.
func (a *App) readerFindState() *editor.State {
	if a.previewPath == "" || a.mode() != workspace.Code || a.preview.Binary || a.previewImage != nil {
		return nil
	}
	if isDocumentPreviewPath(a.previewPath) && a.previewMarkdownPreview {
		return nil
	}
	tab := a.readerActive
	if tab == nil || tab.state == nil {
		return nil
	}
	return tab.state
}

// previewEditor is the editor the reader shows: syntax colors, line numbers,
// soft wrap, find and go-to-line come from the editor, and typing edits the
// file, which autosaves a moment after the last keystroke.
func (a *App) previewEditor() *editor.State {
	// The stored choice seeds the header toggle, and follows it when the
	// settings page changes it while a file is open.
	a.syncReaderWrap()
	tab := a.currentReaderTab()
	if a.reader != nil && a.readerPath == a.previewPath {
		if tab != nil {
			tab.state = a.reader
		}
		a.reader.SoftWrap = a.readerWrap
		a.applyEditorOptions(a.reader)
		if tab != nil && tab.external {
			a.reader.Theme = a.readOnlyEditorTheme()
		} else {
			a.applyReaderTheme(a.reader)
		}
		a.bindLSP(a.reader, tab)
		a.bindCompletion(a.reader, tab)
		if tab != nil {
			// A tab restored after the server stopped, or a read-only tab that
			// can share the project's server, attaches on the next frame.
			a.ensureReaderLSP(tab)
			a.ensureDiffBase(tab)
			a.reader.ContextMenu = func(m *ui.Menu) { a.editorMenu(m, tab) }
		}
		return a.reader
	}
	state := &editor.State{
		Buffer:   editor.NewBuffer(a.preview.Text),
		SoftWrap: a.readerWrap,
		// A file outside the project is a definition's target, not something
		// this reader can write back.
		ReadOnly: tab != nil && tab.external,
		// IDEA's editing chords, and ⌘S let through to the app's save.
		Bindings: ideaEditorBindings(),
	}
	a.applyEditorOptions(state)
	if language := editor.LanguageFor(filepath.Base(a.previewPath)); language != nil {
		state.Buffer.SetLanguage(language)
	}
	if tab != nil && tab.external {
		state.Theme = a.readOnlyEditorTheme()
	} else {
		a.applyReaderTheme(state)
	}
	a.reader, a.readerPath = state, a.previewPath
	a.readerSaved = state.Buffer.Version()
	a.readerDirtyAt = time.Time{}
	a.previewSaveErr = ""
	if tab != nil {
		tab.state = state
		tab.saved = a.readerSaved
		tab.dirtyAt = time.Time{}
		tab.saveErr = ""
		// The baseline may have been read before this state existed.
		state.DiffBase = tab.diffBase
		state.ContextMenu = func(m *ui.Menu) { a.editorMenu(m, tab) }
		a.ensureDiffBase(tab)
	}
	a.bindLSP(state, tab)
	a.bindCompletion(state, tab)
	a.ensureReaderLSP(tab)
	return state
}

// savePreview writes the active reader tab back to its file. It runs on ⌘S and
// before a tab closes.
func (a *App) savePreview() {
	a.saveReaderTab(a.currentReaderTab())
}

// saveReaderTab writes one tab's buffer to disk and may format it first.
func (a *App) saveReaderTab(tab *readerTab) {
	a.saveTab(tab, true)
}

// saveTab writes one tab's buffer to disk, keeping a failed write on the header
// rather than losing the reason. External and binary files are never written,
// and an unchanged buffer starts no goroutine. fixes asks the language server
// to organize the imports and format the text first; the autosave tick leaves
// them alone, so a pause in typing does not move code under the caret.
func (a *App) saveTab(tab *readerTab, fixes bool) {
	if a.readerTabDirty(tab) {
		tab.transient = false
	}
	if tab == nil || tab.external || tab.state == nil || tab.text.Binary {
		return
	}
	// A change waiting on the banner owns the next write: the user picks
	// reload or overwrite there, autosave must not keep knocking.
	if tab.conflict {
		return
	}
	buffer := tab.state.Buffer
	version := buffer.Version()
	if version == tab.saved {
		return
	}
	text := buffer.String()
	if fixes && a.saveFixesText(tab) {
		// The server answers ranges in the text it holds: hand it this one
		// before asking, so its edits land on the text about to be written.
		tab.syncDocument(text, version)
		a.fixThenSave(tab, text, version)
		return
	}
	a.writeTab(tab, text, version)
}

// writeTab writes text to the tab's file and records the version it carried.
func (a *App) writeTab(tab *readerTab, text string, version uint64) {
	buffer := tab.state.Buffer
	path := tab.path
	projectID := tab.projectID
	modTime := tab.modTime
	go func() {
		dir := ""
		if p, ok := a.project(projectID); ok {
			dir = p.Path
		}
		if p, ok := a.project(projectID); ok && p.Remote != "" {
			if _, err := a.ensureRemoteBackend(p.Remote); err != nil {
				a.post(func() { tab.saveErr = err.Error() })
				return
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		svc := a.filesFor(projectID)
		// The disk moved since this buffer was read: writing would clobber
		// whoever wrote it. Banner the change and keep the edits.
		if modTime != 0 {
			if info, serr := svc.Stat(ctx, dir, path); serr == nil && info.ModTime != modTime {
				disk, rerr := svc.Read(ctx, dir, path)
				a.post(func() {
					if rerr == nil {
						tab.diskText = disk
					}
					tab.conflict = true
					tab.saveErr = t("磁盘上的文件已变更，未覆盖。", "The file changed on disk; not overwritten.")
					if a.readerActive == tab {
						a.previewSaveErr = tab.saveErr
					}
				})
				return
			}
		}
		err := svc.Write(ctx, dir, path, text)
		newMod := int64(0)
		if err == nil {
			if info, serr := svc.Stat(ctx, dir, path); serr == nil {
				newMod = info.ModTime
			}
		}
		a.post(func() {
			if err != nil {
				tab.saveErr = t("保存失败：", "Could not save: ") + err.Error()
				if a.readerActive == tab {
					a.previewSaveErr = tab.saveErr
				}
				return
			}
			tab.saveErr = ""
			tab.saved = version
			if newMod != 0 {
				tab.modTime = newMod
			}
			if p, ok := a.project(projectID); ok && p.Remote != "" {
				a.remoteCache.Put("file", projectID+":"+path, text)
			}
			// MarkSaved pins the version this write carried; a newer buffer is
			// left dirty so the next autosave tick picks it up.
			if buffer.Version() == version {
				buffer.MarkSaved()
			}
			if a.readerActive == tab {
				a.previewSaveErr = ""
				a.readerSaved = version
				a.readerDirtyAt = time.Time{}
			}
			if tab.lspOpen && tab.lspWorkspace != nil {
				client, uri := tab.languageClient(), tab.lspURI
				go func() { _ = client.DidSave(uri) }()
			}
			if a.blame != nil && a.blame.tab == tab {
				// The annotate view of a file just written is out of date: read
				// it again from the new working tree.
				a.startBlame(tab)
			}
		})
	}()
}

// autosavePreview saves the reader once typing has stopped: the editor has no
// save hook of its own, so the tick compares buffer versions, and holds the
// write for a timer to keep a fast typist from writing on every keystroke.
func (a *App) autosavePreview() {
	if !a.editorAutosave() || a.reader == nil || a.previewPath == "" || a.preview.Binary {
		return
	}
	if a.readerActive != nil && a.readerActive.external {
		return
	}
	if a.reader.Buffer.Version() == a.readerSaved {
		a.readerDirtyAt = time.Time{}
		return
	}
	now := time.Now()
	if a.readerDirtyAt.IsZero() {
		a.readerDirtyAt = now
		return
	}
	if now.Sub(a.readerDirtyAt) < previewAutosaveDelay {
		return
	}
	a.saveTab(a.currentReaderTab(), false)
}

// isMarkdownPath reports whether the reader can render the file as a page.
func isMarkdownPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown", ".mdown", ".mkd":
		return true
	}
	return false
}

// previewMarkdownBody draws the file as a page, as the Swift reader shows
// Markdown: the rendered form is what a note is read for, the source a toggle
// away.
func (a *App) previewMarkdownBody() {
	p := a.palette
	text := a.preview.Text
	if a.reader != nil && a.readerPath == a.previewPath {
		// Unsaved edits show at once: the page follows the text being typed.
		text = a.reader.Buffer.String()
	}
	ui.ScrollView().TrackScroll(a.scrollState("preview-markdown:" + a.previewPath)).Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(960), s.AlignSelf(s.Center), s.Padding(24, 26)).Children(func() {
			markdown.View(text, &markdown.Options{
				Theme:     a.markdownTheme(),
				OnLink:    a.openPreviewLink,
				LoadImage: a.loadPreviewImageForMarkdown,
			})
		})
	})
	_ = p
}

// markdownTheme paints a page on the card, as the reader's text is.
func (a *App) markdownTheme() *markdown.Theme {
	theme := conversationMarkdownTheme(a.palette)
	theme.FontSize = 14
	theme.LineHeight = 1.65
	theme.StrongWeight = 550
	theme.InlineCodeSize = .88
	for i, size := range [...]float32{22, 18, 16, 15, 14, 14} {
		theme.Headings[i].Size = size / theme.FontSize
		theme.Headings[i].Weight = 550
	}
	return theme
}

// openPreviewLink sends a page's relative link to the reader, so a note's
// links open in the app rather than in a browser.
func (a *App) openPreviewLink(url string) bool {
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
		_ = mygo.Shell.OpenExternal(url)
		return true
	}
	if url == "" || strings.HasPrefix(url, "#") {
		return true
	}
	base := filepath.Dir(a.previewPath)
	path := filepath.Clean(filepath.Join(base, url))
	if strings.HasPrefix(path, "..") {
		return true
	}
	a.openPreview(a.activeProject, path)
	return true

}

// loadPreviewImageForMarkdown serves a page's images from the file's folder.
func (a *App) loadPreviewImageForMarkdown(url string) (ui.ImageSource, error) {
	project, ok := a.project(a.activeProject)
	if !ok {
		return nil, fmt.Errorf("%s", t("没有项目目录", "No project directory"))
	}
	path := url
	external := filepath.IsAbs(url)
	rel := ""
	if !external {
		path = filepath.Join(project.Path, filepath.Dir(a.previewPath), url)
		relative, err := filepath.Rel(project.Path, path)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%s", t("图片不在项目内。", "The image is outside the project."))
		}
		rel = filepath.ToSlash(relative)
	}
	// The picture is read off the frame and shown when it lands; markdown asks
	// again on the next draw. shortcut: the cache never invalidates -- a
	// replaced picture shows until the tab closes; key it by mtime if that
	// ever bites.
	if err, ok := a.mdImageErr[url]; ok {
		return nil, err
	}
	if src, ok := a.mdImages[url]; ok {
		return src, nil
	}
	if !a.mdImageBusy[url] {
		if a.mdImageBusy == nil {
			a.mdImageBusy = map[string]bool{}
		}
		a.mdImageBusy[url] = true
		go func() {
			var data []byte
			var err error
			if external {
				data, err = a.readExternalFileBytes(context.Background(), path)
			} else {
				data, err = a.readProjectImage(project, rel)
			}
			var src ui.ImageSource
			if err == nil {
				src, err = ui.DecodeImage(data)
			}
			a.post(func() {
				delete(a.mdImageBusy, url)
				if err != nil {
					if a.mdImageErr == nil {
						a.mdImageErr = map[string]error{}
					}
					a.mdImageErr[url] = err
					return
				}
				if a.mdImages == nil {
					a.mdImages = map[string]ui.ImageSource{}
				}
				a.mdImages[url] = src
			})
		}()
	}
	return nil, nil
}

// previewAutosaveDelay is how long typing must stop before the file is saved.
const previewAutosaveDelay = 800 * time.Millisecond

func (a *App) previewFileActions() {
	c := ui.Current()
	copyLabel := t("复制内容", "Copy content")
	a.iconButton("copy", copyLabel, func() {
		text := a.preview.Text
		if a.reader != nil && a.readerPath == a.previewPath {
			text = a.reader.Buffer.String()
		}
		c.WriteClipboard(text)
		a.status = t("内容已复制。", "The content is on the clipboard.")
	}).Tooltip(copyLabel)
	tab := a.currentReaderTab()
	if tab != nil && !tab.external {
		pathLabel := t("复制路径", "Copy Path")
		a.iconButton("link", pathLabel, func() {
			if project, ok := a.project(tab.projectID); ok {
				a.copyEntryPath(project, tab.path, false)
			}
		}).Tooltip(pathLabel)
	}
	reload := t("刷新（重新读取磁盘）", "Reload from disk")
	a.iconButton("refresh", reload, func() { a.checkReaderDisk(a.readerActive, true) }).Tooltip(reload)
	if tab != nil && !tab.external {
		watchUI(a.previewDirty, func(dirty bool) {
			save := a.iconButton("save", t("保存", "Save"), a.savePreview).Tooltip(t("保存（⌘S）", "Save (⌘S)")).Disabled(!dirty)
			if !dirty {
				save.Style(ui.LiveOpacity(0.55))
			}
		})
	}
}

func (a *App) previewDirty() bool {
	return a.reader != nil && a.readerPath == a.previewPath && a.reader.Buffer.Version() != a.readerSaved
}

// previewView is the reader: a file's head, with line numbers. The editor is
// created only after the async read lands, so the reader must rebuild on that
// transition without remounting on every edit.
func (a *App) previewView() {
	type readerKey struct {
		tab                    *readerTab
		path, err              string
		loaded, loading, image bool
		binary, textEmpty      bool
		markdown               bool
	}
	read := func() readerKey {
		tab := a.readerActive
		loaded, loading := false, false
		if tab != nil {
			loaded, loading = tab.loaded, tab.loading
		}
		return readerKey{tab, a.previewPath, a.previewErr, loaded, loading, a.previewImage != nil, a.preview.Binary, a.preview.Text == "", a.previewMarkdownPreview}
	}
	watchUI(read, func(readerKey) { a.previewViewBody() })
}

func (a *App) previewViewBody() {
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		a.previewHeaderBar()
		a.readerConflictBanner()
		a.previewFooterAfterConflict()
	})
}

// The tab already names the file. Keep the metadata flexible so the tools
// stay in one row as the conversation pane is resized.
func (a *App) previewHeaderBar() {
	p := a.palette
	bar := ui.Row().Style(s.Width(s.Fill), s.Height(38), s.NoShrink(true), s.Padding(0, 10), s.Gap(5), s.Align(s.Center))
	bar.Children(func() {
		tab := a.currentReaderTab()
		text := !a.preview.Binary && a.previewImage == nil && a.previewErr == "" && (a.preview.Text != "" || tab != nil && tab.loaded)
		type fileStatus struct {
			lines, bytes                               int
			truncated, endsWithNewline, dirty, compact bool
			err                                        string
		}
		watchUI(func() fileStatus {
			width := bar.Bounds().W
			compact := width < 350 || isMarkdownPath(a.previewPath) && width < 470
			return fileStatus{a.preview.Lines, a.preview.Bytes, a.preview.Truncated, strings.HasSuffix(a.preview.Text, "\n"), a.previewDirty(), compact, a.previewSaveErr}
		}, func(state fileStatus) {
			var details []string
			if tab != nil && tab.external {
				details = append(details, t("只读", "Read-only"))
			}
			if a.preview.Binary {
				details = append(details, t("二进制", "Binary"))
			}
			if state.truncated {
				details = append(details, t("已截断", "Truncated"))
			}
			if text {
				lines := state.lines
				if lines > 1 && state.endsWithNewline {
					lines--
				}
				details = append(details, fmt.Sprintf(t("%d 行", "%d lines"), lines))
			}
			detail := strings.Join(details, " · ")
			if detail == "" {
				detail = filepath.Base(a.previewPath)
			}
			label, ink := a.activeProjectName()+" › "+strings.ReplaceAll(filepath.ToSlash(a.previewPath), "/", " › "), p.Muted
			if text {
				detail += fmt.Sprintf(t(" · %d 字节", " · %d bytes"), state.bytes)

			}
			if state.err != "" {
				label, ink = state.err, p.Red
				detail = state.err + "\n" + detail
			} else if state.dirty {
				label = t("保存中…", "Saving…") + " · " + label
			}
			ui.Text(label).Style(s.FontSize(metaFont), s.TextColor(ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(a.previewPath + "\n" + detail)
		})
		watchUI(func() bool { return bar.Bounds().W < 420 }, func(compact bool) {
			if text && isDocumentPreviewPath(a.previewPath) {
				if compact {
					label := t("预览", "Preview")
					if a.previewMarkdownPreview {
						label = t("源码", "Source")
					}
					a.headerButton("code", label, false, func() {
						a.previewMarkdownPreview = !a.previewMarkdownPreview
						a.readerFocus = !a.previewMarkdownPreview
					})
				} else {
					a.markdownModeToggle()
				}
			}
			a.desktopFileActions(tab, text)
			if tab != nil && !tab.external && text {
				a.desktopFileTool("git-branch", "Diff", compact, false, func() { a.openReaderDiff(tab) })
				watchUI(a.previewDirty, func(dirty bool) {
					a.desktopFileTool("save", t("保存", "Save"), compact, !dirty, a.savePreview).Tooltip(t("保存（⌘S）", "Save (⌘S)"))
				})
			}
		})
	})
}

// openReaderDiff queries only the repository that owns this file.
func (a *App) openReaderDiff(tab *readerTab) {
	if tab == nil || tab.external {
		return
	}
	pr, ok := a.project(tab.projectID)
	if !ok {
		return
	}
	full := filepath.Join(pr.Path, tab.path)
	if filepath.IsAbs(tab.path) {
		full = tab.path
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gitReadTimeout)
		defer cancel()
		status, err := a.gitForProject(pr).ReadStatus(ctx, filepath.Dir(full))
		root := status.RepositoryRoot
		if root == "" {
			root = pr.Path
		}
		rel, relErr := filepath.Rel(root, full)
		var found *protocol.GitFileChange
		if err == nil && relErr == nil {
			for _, change := range status.Changes {
				if filepath.Clean(change.Path) == filepath.Clean(rel) {
					ch := change
					found = &ch
					if ch.Area == protocol.GitAreaUnstaged {
						break
					}
				}
			}
		}
		a.post(func() {
			if a.mode() != workspace.Code || a.currentReaderTab() != tab {
				return
			}
			if found == nil {
				toast := ui.Toast{Title: t("该文件没有 Git 变更", "No Git changes for this file"), Timeout: 3 * time.Second}
				if err != nil {
					toast.Title = t("读取 Git 变更失败", "Could not read Git changes")
					toast.Description = err.Error()
					toast.Type = "error"
				}
				a.notifyToast(toast)
				return
			}
			repo := pr
			repo.Path = root
			a.jumpToMode(workspace.Git, "")
			a.ensureWorkbench()
			a.openWBPreviewDiff(repo, *found)
		})
	}()
}

func (a *App) desktopFileTool(icon, label string, compact, disabled bool, run func()) ui.Element {
	p := a.palette
	if compact {
		return a.headerButton(icon, label, false, run).Disabled(disabled)
	}
	ink := p.Muted
	if disabled {
		ink = p.Faint
	}
	row := ui.ButtonBase().Style(s.Height(28), s.Padding(0, 7), s.Gap(6), s.Radius(5), s.Align(s.Center), s.NoShrink(true), s.Hover(s.Background(p.Hover))).Label(label).Disabled(disabled)
	row.Children(func() {
		ui.Icon(Chrome(icon)).Style(s.Width(14), s.Height(14), s.TextColor(ink))
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(400), s.TextColor(ink))
	})
	row.OnClick(run)
	return row
}

func (a *App) desktopFileActions(tab *readerTab, text bool) {
	if tab == nil {
		return
	}
	actions := []desktopAction{}
	if text {
		actions = append(actions,
			desktopAction{icon: "wrap", label: t("换行", "Wrap"), checked: a.readerWrap, run: a.toggleReaderWrap},
			desktopAction{icon: "search", label: t("在文件里搜索（⌘F）", "Find in file (⌘F)"), run: func() {
				if a.previewMarkdownPreview && isDocumentPreviewPath(a.previewPath) {
					a.previewMarkdownPreview = false
					a.readerFocus = true
				}
				a.previewEditor().Run(editor.Find)
			}},
			desktopAction{icon: "copy", label: t("复制内容", "Copy content"), run: func() {
				text := a.preview.Text
				if a.reader != nil && a.readerPath == a.previewPath {
					text = a.reader.Buffer.String()
				}
				ui.Current().WriteClipboard(text)
			}},
			desktopAction{icon: "bot", label: t("引用到 Agent（⌘L）", "Quote in Agent (⌘L)"), run: func() { a.quoteEditor(tab) }},
		)
	}
	actions = append(actions, desktopAction{icon: "link", label: t("复制路径", "Copy Path"), run: func() { ui.Current().WriteClipboard(a.readerTabAbsPath(tab)) }})
	if !tab.external {
		if pr, ok := a.project(tab.projectID); ok {
			if pr.Remote == "" {
				actions = append(actions, desktopAction{icon: "folder-open", label: t("在访达中显示", "Reveal in Finder"), run: func() { a.revealEntry(pr, tab.path) }})
			}
			actions = append(actions, desktopAction{icon: "arrow-up", label: t("用其他应用打开", "Open in another app"), run: func() { a.openEntryExternal(pr, tab.path) }}, desktopAction{icon: "arrow-down", label: t("下载 / 另存为…", "Download / Save as…"), run: func() { a.downloadEntry(pr, tab.path) }})
			if !text {
				actions = append(actions, desktopAction{icon: "git-branch", label: "Diff", run: func() { a.openReaderDiff(tab) }})
			}
		}
	}
	actions = append(actions, desktopAction{icon: "refresh", label: t("刷新（重新读取磁盘）", "Reload from disk"), run: func() { a.checkReaderDisk(tab, true) }})
	menu := a.headerButton("ellipsis", t("文件操作", "File actions"), false, nil)
	a.desktopActionSheet(menu, t("文件操作", "File actions"), func() []desktopAction { return actions })
}

func (a *App) readerConflictBanner() {
	watchUI(func() string {
		tab := a.readerActive
		if tab == nil {
			return ""
		}
		return fmt.Sprintf("%p|%t|%d|%s", tab, tab.conflict, tab.diskText.ModTime, tab.saveErr)
	}, func(string) {
		p := a.palette
		if tab := a.readerActive; tab != nil && tab.conflict {
			// A disk change under unsaved edits: the user picks which side
			// wins; nothing is applied or written until then.
			ui.Row().Style(s.Width(s.Fill), s.Padding(6, 10), s.Gap(8), s.Align(s.Center), s.Background(p.Chip)).Children(func() {
				ui.Text(t("文件已在磁盘上变更。", "The file changed on disk.")).Style(s.FontSize(11), s.TextColor(p.Amber), s.Grow(1), s.MaxLines(1))
				ui.Button(t("重载", "Reload")).Style(s.FontSize(11)).OnClick(func() {
					a.discardToDisk(tab)
				})
				ui.Button(t("覆盖保存", "Overwrite")).Style(s.FontSize(11)).OnClick(func() {
					tab.modTime = tab.diskText.ModTime
					tab.conflict = false
					a.saveTab(tab, true)
				})
			})
		}
	})
}

func (a *App) previewFooterAfterConflict() {
	p := a.palette
	_ = p
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		// The usage popup opens below the caret's line, as IntelliJ's does.
		// This strip sits where the code starts and is zero high: it takes no
		// room and carries only the anchor, so the anchor's offset from the top
		// of the code is the caret line's.
		ui.Row().Style(s.Height(0)).Children(func() {
			top := float32(0)
			gutterTop := float32(0)
			if tab := a.readerActive; tab != nil && tab.state != nil {
				top = float32(tab.state.LineTop(tab.state.CursorPos().Line+1)) - float32(tab.state.ScrollY())
				if top < 0 {
					top = 0
				}
				if a.gutterMenuOpen && a.gutterMenuTab == tab {
					gutterTop = float32(tab.state.LineTop(a.gutterMenuLine)) - float32(tab.state.ScrollY())
					if gutterTop < 0 {
						gutterTop = 0
					}
				}
			}
			a.usagesAnchor = ui.Box().Style(s.Width(0), s.Height(0), s.Position(s.Absolute), s.Top(top))
			// The line number's menu opens at the line it was pressed on, so the
			// card reads as that line's.
			a.gutterAnchor = ui.Box().Style(s.Width(0), s.Height(0), s.Position(s.Absolute), s.Top(gutterTop))
		})
		switch {
		case a.previewErr != "":
			ui.Text(a.previewErr).Style(s.FontSize(12), s.TextColor(p.Red), s.Padding(16))
		case a.previewImage != nil:
			ui.Image(func() ui.ImageSource { return a.previewImage }).Fit(ui.Contain).Style(s.Grow(1), s.Padding(12))
		case isCSVPath(a.previewPath) && a.previewMarkdownPreview && (a.preview.Text != "" || a.reader != nil):
			text := a.preview.Text
			if a.reader != nil && a.readerPath == a.previewPath {
				text = a.reader.Buffer.String()
			}
			ui.ScrollView().TrackScroll(a.scrollState("preview-csv:"+a.previewPath)).Style(s.Grow(1), s.Padding(14)).Children(func() { csvTable(a.previewPath, text) })
		case isMarkdownPath(a.previewPath) && a.previewMarkdownPreview && a.preview.Text != "":
			a.previewMarkdownBody()
		// A new file is empty and read: the editor is where its first line
		// goes, so only a tab still waiting for its text says loading.
		case a.preview.Text == "" && (a.readerActive == nil || !a.readerActive.loaded):
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(12), s.TextColor(p.Faint), s.Padding(16))
		default:
			if a.preview.Binary {
				ui.Text(t("二进制文件，没有可预览的文本。", "Binary file; nothing to preview.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(16))
				return
			}
			state := a.previewEditor()
			a.syncReaderLSP()
			if a.previewLine == 0 && a.previewFind != "" {
				if line, ok := firstMatchLine(a.preview.Text, a.previewFind); ok {
					state.GoTo(editor.Pos{Line: line})
					a.previewMatchLine = line
				}
				a.previewFind = ""
			}
			if a.previewLine > 0 {
				line := a.previewLine - 1
				if last := a.preview.Lines - 1; line > last {
					line = last
				}
				if line < 0 {
					line = 0
				}
				state.GoTo(editor.Pos{Line: line})
				a.previewLine = 0
			}
			a.applyReaderHighlight(state)
			a.completionFrame(state)
			// The annotate gutter sits left of the line numbers, as IntelliJ
			// draws it, and the editor keeps the rest of the column.
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Stretch)).Children(func() {
				if tab := a.readerActive; tab != nil {
					a.blameColumn(tab)
				}
				view := editor.View(state).Style(s.Grow(1), s.Height(s.Fill))
				if a.readerFocus {
					a.readerFocus = false
					view.AutoFocus()
				}
			})
		}
	})
}

// readerStatusItems draws the reader footer inline: where the file sits, then
// its completion hint and language server status. The workspace footer bar
// owns the row, separator and height.
func (a *App) readerStatusItems(tab *readerTab) {
	if tab == nil {
		return
	}
	p := a.palette
	path := ui.Row().Style(s.Gap(4), s.Align(s.Center), s.Shrink(1), s.MinWidth(0))
	path.Children(func() {
		a.readerBreadcrumb(tab)
	})
	// The card may browse into a folder the file's own path never reaches,
	// so no piece hangs there; the path stands in for a piece that is gone,
	// and the card stays on screen instead of vanishing mid-browse.
	if a.folderOpen && !a.folderAnchor.Valid() {
		a.folderAnchor = path
	}
	ui.Box().Style(s.Grow(1), s.MinWidth(0))
	if hint, warn := a.completionHint(tab); hint != "" {
		color := p.Muted
		if warn {
			color = p.Amber
		}
		ui.Text(hint).Style(s.FontSize(10), s.TextColor(color), s.MaxWidth(420), s.MaxLines(1), s.Ellipsis("…"))
	}
	a.readerLanguageStatus(tab)
}

// readerCrumb is one piece of the footer's path: a folder that opens its
// files in place, or a name that only reads.
type readerCrumb struct {
	name string
	// dir is the folder's absolute path, empty for a piece with nothing to open.
	dir string
}

// readerCrumbLimit is how many pieces the footer shows before the folders in
// the middle fold away, as IntelliJ's breadcrumb does.
const readerCrumbLimit = 6

// readerCrumbs splits the open file into footer pieces: the project's name,
// its folders, and the file. A file outside the project shows its own path,
// shortened, with nothing to open.
func (a *App) readerCrumbs(tab *readerTab) []readerCrumb {
	abs := a.readerTabAbsPath(tab)
	if abs == "" {
		return nil
	}
	project, hasProject := a.project(tab.projectID)
	inside := false
	rel := ""
	if hasProject && project.Path != "" && !tab.external {
		if r, err := filepath.Rel(project.Path, abs); err == nil &&
			r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r) {
			rel = filepath.ToSlash(r)
			inside = true
		}
	}
	var crumbs []readerCrumb
	var segments []string
	dir := ""
	if inside {
		crumb := readerCrumb{name: project.Name}
		if tab.projectID == a.activeProject {
			crumb.dir = project.Path
		}
		crumbs = append(crumbs, crumb)
		segments = strings.Split(rel, "/")
		dir = project.Path
	} else {
		segments = strings.Split(strings.TrimPrefix(filepath.ToSlash(shorten(abs)), "/"), "/")
	}
	for i, name := range segments {
		if i < len(segments)-1 {
			dir = filepath.Join(dir, name)
		}
		crumb := readerCrumb{name: name}
		// A folder opens under itself, so its card may go below it but not
		// above the project. Only the open project's files can be browsed: the
		// tabs a card opens come from there.
		if inside && i < len(segments)-1 && tab.projectID == a.activeProject {
			crumb.dir = dir
		}
		crumbs = append(crumbs, crumb)
	}
	if len(crumbs) > readerCrumbLimit {
		head := append([]readerCrumb(nil), crumbs[:2]...)
		tail := append([]readerCrumb{{name: "…"}}, crumbs[len(crumbs)-3:]...)
		crumbs = append(head, tail...)
	}
	return crumbs
}

// readerBreadcrumb draws the footer's path, where each folder opens a card of
// the files under it, as IntelliJ's breadcrumb does.
func (a *App) readerBreadcrumb(tab *readerTab) {
	crumbs := a.readerCrumbs(tab)
	if len(crumbs) == 0 {
		return
	}
	p := a.palette
	a.folderAnchors = map[string]ui.Element{}
	for i, crumb := range crumbs {
		if i > 0 {
			ui.Text("›").Style(s.FontSize(10), s.TextColor(p.Faint))
		}
		if crumb.dir != "" {
			button := ui.ButtonBase().Style(s.Padding(1, 3), s.Radius(4), s.Cursor(s.CursorPointer)).
				Label(crumb.name).Tooltip(t("浏览 "+crumb.name, "Browse "+crumb.name))
			button.Style(s.Hover(s.Background(p.Hover)))
			button.Children(func() {
				ui.Text(crumb.name).Style(s.FontSize(10), s.TextColor(p.Muted))
			})
			button.OnClick(func() {
				root := crumb.dir
				if project, ok := a.project(tab.projectID); ok && project.Path != "" {
					root = project.Path
				}
				a.openFolderPanel(crumb.dir, root)
			})
			a.folderAnchors[crumb.dir] = button
			// The card hangs under this piece, so the piece a frame builds is
			// the card's anchor: the one pressed is a frame older.
			if a.folderOpen && a.folderDir == crumb.dir {
				a.folderAnchor = button
			}
			continue
		}
		ink := p.Faint
		if i == len(crumbs)-1 {
			ink = p.Muted
		}
		ui.Text(crumb.name).Style(s.FontSize(10), s.TextColor(ink), s.MaxWidth(240), s.MaxLines(1), s.Ellipsis("…"))
	}
	a.setFolderAnchor(a.folderDir)
}

// readerLanguageStatus draws what the language server knows: its language and
// name, whether it is up, its problems, and how to install or configure it.
func (a *App) readerLanguageStatus(tab *readerTab) {
	watchUI(func() string {
		if tab == nil {
			return ""
		}
		errCount, warnCount := 0, 0
		if tab.state != nil {
			for _, d := range tab.state.Diagnostics() {
				switch d.Severity {
				case editor.SeverityError:
					errCount++
				case editor.SeverityWarning:
					warnCount++
				}
			}
		}
		specID := ""
		if sp := a.lspInstallSpecFor(tab); sp != nil {
			specID = sp.ID
		}
		return fmt.Sprintf("%p|%t|%t|%s|%s|%t|%t|%d|%d|%s|%t|%s", tab, tab.state != nil, a.editorLSP(), tab.lspURI, a.lspHint, tab.lspOpen, tab.lspStarting, errCount, warnCount, a.lspServerName(tab), a.lspInstallBusy, specID)
	}, func(string) { a.readerLanguageStatusView(tab) })
}

func (a *App) readerLanguageStatusView(tab *readerTab) {
	if tab.state == nil || !a.editorLSP() {
		return
	}
	abs := a.readerTabAbsPath(tab)
	spec, languageID := readerLanguage(abs)
	hint := a.lspHint
	if spec == nil && hint == "" {
		return
	}
	errors, warnings := 0, 0
	for _, diagnostic := range tab.state.Diagnostics() {
		switch diagnostic.Severity {
		case editor.SeverityError:
			errors++
		case editor.SeverityWarning:
			warnings++
		}
	}
	p := a.palette
	if spec != nil {
		if language := languageDisplayName(languageID); language != "" {
			ui.Text(language).Style(s.FontSize(10), s.TextColor(p.Muted))
		}
		if name := a.lspServerName(tab); name != "" && (tab.lspOpen || tab.lspStarting) {
			a.lspStatusChip(tab, name)
		}
	}
	if errors > 0 {
		ui.Text("✕ "+strconv.Itoa(errors)).Style(s.FontSize(10), s.TextColor(p.Red))
	}
	if warnings > 0 {
		ui.Text("⚠ "+strconv.Itoa(warnings)).Style(s.FontSize(10), s.TextColor(p.Amber))
	}
	if missing := a.lspInstallSpecFor(tab); missing != nil {
		// The installer runs in the background, so a busy one reports itself
		// here instead of offering a second click that would do nothing.
		if a.lspInstallBusy && a.lspInstallSpec != nil && a.lspInstallSpec.ID == missing.ID {
			ui.Text(t("正在后台安装…", "Installing in the background…")).Style(s.FontSize(10), s.TextColor(p.Amber))
			return
		}
		// The missing server still has a working installer: offer it here
		// after the automatic prompt was dismissed.
		ui.Button(t("安装", "Install")).Style(s.FontSize(10), s.Padding(2, 6), s.TextColor(p.Amber)).OnClick(func() {
			a.openActiveLSPInstall()
		})
		return
	}
	if hint == "" {
		return
	}
	ui.Text(hint).Style(s.FontSize(10), s.TextColor(p.Amber), s.MaxWidth(320), s.MaxLines(1), s.Ellipsis("…"))
	if spec == nil {
		ui.Button(t("配置", "Configure")).Style(s.FontSize(10), s.Padding(2, 6)).OnClick(func() {
			a.openLSPSettings()
		})
	}
}

// languageDisplayName turns a language id into the name people know.
func languageDisplayName(id string) string {
	switch id {
	case "go":
		return "Go"
	case "typescript", "typescriptreact":
		return "TypeScript"
	case "javascript", "javascriptreact":
		return "JavaScript"
	case "python":
		return "Python"
	case "rust":
		return "Rust"
	case "c":
		return "C"
	case "cpp":
		return "C++"
	case "objective-c":
		return "Objective-C"
	case "objective-cpp":
		return "Objective-C++"
	}
	return id
}

// readerTabChip draws one open file as a session tab: its type mark and name,
// a dot while it is dirty, and a close cross on the tab in use and the one
// under the pointer.
func (a *App) readerTabChip(tab *readerTab) {
	p := a.palette
	active := a.readerActive == tab && a.frontKind() == "reader"
	name := a.readerTabDisplayName(tab)
	chip := ui.Row().Style(s.Height(41), s.MinWidth(96), s.MaxWidth(220), s.Padding(0, 10), s.Gap(7), s.Align(s.Center), s.Hover(s.Background(p.Hover)))
	if active {
		chip.Style(s.Background(p.Drawer))
	}
	if a.readerTabReveal == tab {
		// Keep the file just chosen on screen: the strip scrolls to show it.
		chip.ScrollIntoView(ui.ScrollIntoViewOptions{})
		a.readerTabReveal = nil
	}
	hovered := ui.NewSignal(false)
	chip.Children(func() {
		if active {
			ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.Height(2), s.Background(p.Brand))
		}

		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(name).Style(s.Italic(tab.transient), s.FontSize(12), s.TextColor(ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(a.readerTabTooltip(tab))
		if tab.external {
			ui.Text(t("只读", "RO")).Style(s.FontSize(9), s.TextColor(p.Faint))
		}
		if a.readerTabDirty(tab) {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Amber))
		}
		chip.OnHover(hovered.Set)
		ui.Show(func() bool { return active || hovered.Get() }, func() {
			close := ui.Row().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true)).Label(t("关闭文件", "Close file"))
			close.Style(s.Hover(s.Background(p.Hover)))
			close.Children(func() {
				ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
					}
				})
			})
			close.OnClick(func() {
				a.closeReaderTab(tab)
			})
		}, func() {
			// Same as the session tabs: the cross keeps its room while hidden,
			// so hovering never widens a tab under the pointer.
			ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
		})
	})

	chip.OnPointer(func(e ui.PointerEvent) {
		if e.Kind == ui.PointerPress && e.Button == 0 && e.Clicks == 2 {
			tab.transient = false
		}
	})
	chip.OnClick(func() {
		if !active {
			a.activateReaderTab(tab)
			a.readerFocus = true
		}
	})
}

// markdownModeToggle is the reader's 预览 / 源码 switch for a Markdown file: a
// note opens as its rendered page, and the source is one click away.
func (a *App) markdownModeToggle() {
	p := a.palette
	ui.Row().Style(s.Height(28), s.Gap(2), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		for _, choice := range []struct {
			label   string
			preview bool
		}{{t("预览", "Preview"), true}, {t("源码", "Source"), false}} {
			choice := choice
			on := a.previewMarkdownPreview == choice.preview
			ink := p.Muted
			if on {
				ink = p.Brand
			}
			btn := ui.ButtonBase().Style(s.Height(28), s.Padding(0, 7), s.Align(s.Center), s.Justify(s.Center), s.Radius(5), s.Hover(s.Background(p.Hover))).Label(choice.label)
			btn.Children(func() {
				ui.Text(choice.label).Style(s.FontSize(12), s.TextColor(ink))
				if on {
					ui.Box().Style(s.Position(s.Absolute), s.Bottom(0), s.Left(5), s.Right(5), s.Height(2), s.Background(p.Brand))
				}
			})
			btn.OnClick(func() {
				a.previewMarkdownPreview = choice.preview
				if !choice.preview {
					a.readerFocus = true
				}
			})
		}
	})
}

// previewToggle is one option in the reader's header: a chip when it is on.
func (a *App) previewToggle(label string, on bool, run func()) {
	p := a.palette
	button := ui.Button(label).Style(s.FontSize(11), s.Padding(2, 6))
	if on {
		button.Style(s.Background(p.Chip))
	}
	button.OnClick(func() {
		run()
	})
}

// firstMatchLine is the zero-based line that first holds needle, ignoring case.
func firstMatchLine(text, needle string) (int, bool) {
	lowered := strings.ToLower(needle)
	if lowered == "" {
		return 0, false
	}
	for index, line := range strings.Split(text, "\n") {
		if strings.Contains(strings.ToLower(line), lowered) {
			return index, true
		}
	}
	return 0, false
}

// applyReaderTheme paints the reader on the card rather than on the editor's
// own grey ground: the Swift reader's page is the card's colour. The reader is
// editable, so it keeps a caret that shows where typing lands.
func (a *App) applyReaderTheme(state *editor.State) {
	state.Theme = a.cardEditorTheme()
}

// cardEditorTheme is the editor painted on a card: its ground is the column's.
// An editable editor keeps the theme's caret, so the place typing lands is
// visible; a read-only one shows neither a caret nor an active line.
func (a *App) cardEditorTheme() *editor.Theme {
	ground := a.terminalGround()
	theme := editor.DefaultTheme(a.palette.Theme())
	theme.Background = ground
	theme.ActiveLine = ground
	if a.palette.Dark {
		theme.Text = hex(0xE8E8E6)
		theme.LineNumber = hex(0xA5A5A1)
		for kind, color := range map[editor.TokenKind]uint32{editor.TokenKeyword: 0xE9A6D4, editor.TokenType: 0x91D0BD, editor.TokenFunction: 0x91D0BD, editor.TokenProperty: 0xA9C9E9, editor.TokenNumber: 0xA9C9E9, editor.TokenString: 0xE6B884, editor.TokenOperator: 0xE8E8E6, editor.TokenComment: 0x969A95} {
			theme.Tokens[kind].Color = hex(color)
		}
		theme.Added = hex(0x6DA88E)
		theme.Deleted = hex(0xB76F71)
	}
	if theme.Cursor == ground {
		// A theme whose caret is the ground would hide it on a card.
		theme.Cursor = a.palette.Ink
	}
	return theme
}

// readOnlyEditorTheme is cardEditorTheme for text nobody edits, where a caret
// would only mark a spot the user cannot type at.
func (a *App) readOnlyEditorTheme() *editor.Theme {
	theme := a.cardEditorTheme()
	theme.ActiveLine = theme.Background
	theme.Cursor = theme.Background
	return theme
}

// applyReaderHighlight marks the line a content-match landed on.
func (a *App) applyReaderHighlight(state *editor.State) {
	if a.previewMatchLine < 0 {
		state.LineBackgrounds = nil
		return
	}
	state.LineBackgrounds = []editor.LineBackground{{
		First: a.previewMatchLine,
		Last:  a.previewMatchLine,
		Color: a.palette.Amber.Alpha(0.16),
	}}
}
