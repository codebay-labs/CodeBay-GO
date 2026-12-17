package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/lsp"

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

// csvTable draws the head of a CSV or TSV file: rows of cells, cut at 200 rows
// and 12 columns so a huge export cannot stall a frame.
func csvTable(c *ui.Context, path, text string) {
	delimiter := ","
	if strings.HasSuffix(strings.ToLower(path), ".tsv") {
		delimiter = "\t"
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > 200 {
		lines = lines[:200]
	}
	p := Light()
	ui.List(c, nil, len(lines), func(i int) {
		ui.Row(c).Key(i).Padding(2, 14).Gap(12).Children(func() {
			ui.Text(c, fmt.Sprintf("%3d", i+1)).Font("SF Mono").FontSize(10).TextColor(p.Faint)
			cells := strings.Split(lines[i], delimiter)
			if len(cells) > 12 {
				cells = cells[:12]
			}
			for _, cell := range cells {
				ui.Text(c, cell).Font("SF Mono").FontSize(11).TextColor(p.Ink).MaxWidth(180).MaxLines(1).Ellipsis("…")
			}
		})
	}).Grow(1)
}

// readerFindState is the editor a Cmd+F searches while reading a file: the
// file's own editor, or nil when the reader shows a page, a table, or an image
// instead, where the chord belongs to the session's find.
func (a *App) readerFindState() *editor.State {
	if a.previewPath == "" || a.mode() != workspace.Code || a.preview.Binary || a.previewImage != nil {
		return nil
	}
	if isCSVPath(a.previewPath) || (isMarkdownPath(a.previewPath) && a.previewMarkdownPreview) {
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
				client, uri := tab.lspWorkspace.client, tab.lspURI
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
func (a *App) previewMarkdownBody(c *ui.Context) {
	p := a.palette
	text := a.preview.Text
	if a.reader != nil && a.readerPath == a.previewPath {
		// Unsaved edits show at once: the page follows the text being typed.
		text = a.reader.Buffer.String()
	}
	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).FillWidth().Padding(20, 28).Children(func() {
			markdown.View(c, text, &markdown.Options{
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
	theme := markdown.DefaultTheme(a.palette.Theme())
	return theme
}

// openPreviewLink sends a page's relative link to the reader, so a note's
// links open in the app rather than in a browser.
func (a *App) openPreviewLink(url string) {
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "mailto:") {
		_ = mygo.Shell.OpenExternal(url)
		return
	}
	if url == "" || strings.HasPrefix(url, "#") {
		return
	}
	base := filepath.Dir(a.previewPath)
	path := filepath.Clean(filepath.Join(base, url))
	if strings.HasPrefix(path, "..") {
		return
	}
	a.openPreview(a.activeProject, path)
}

// loadPreviewImageForMarkdown serves a page's images from the file's folder.
func (a *App) loadPreviewImageForMarkdown(url string) (ui.ImageSource, error) {
	project, ok := a.project(a.activeProject)
	if !ok {
		return nil, fmt.Errorf("%s", t("没有项目目录", "No project directory"))
	}
	path := url
	if !filepath.IsAbs(path) {
		path = filepath.Join(project.Path, filepath.Dir(a.previewPath), url)
	}
	if project.Remote != "" && !filepath.IsAbs(url) {
		// The picture lives on the server: fetch off the frame and show it
		// when it lands; markdown asks again on the next draw.
		// shortcut: the cache never invalidates -- a replaced remote picture
		// shows until the tab closes; key it by mtime if that ever bites.
		if src, ok := a.mdImages[url]; ok {
			return src, nil
		}
		if !a.mdImageBusy[url] {
			if a.mdImageBusy == nil {
				a.mdImageBusy = map[string]bool{}
			}
			a.mdImageBusy[url] = true
			rel := strings.TrimPrefix(path, project.Path+"/")
			go func() {
				data, err := a.readRemoteImage(project, rel)
				var src ui.ImageSource
				if err == nil {
					src, err = ui.DecodeImage(data)
				}
				a.post(func() {
					delete(a.mdImageBusy, url)
					if err == nil && src != nil {
						if a.mdImages == nil {
							a.mdImages = map[string]ui.ImageSource{}
						}
						a.mdImages[url] = src
					}
				})
			}()
		}
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ui.DecodeImage(data)
}

// previewAutosaveDelay is how long typing must stop before the file is saved.
const previewAutosaveDelay = 800 * time.Millisecond

func (a *App) previewFileActions(c *ui.Context) {
	a.iconButton(c, "copy", t("复制内容", "Copy content"), func() {
		text := a.preview.Text
		if a.reader != nil && a.readerPath == a.previewPath {
			text = a.reader.Buffer.String()
		}
		c.WriteClipboard(text)
		a.status = t("内容已复制。", "The content is on the clipboard.")
	})
	a.iconButton(c, "refresh", t("刷新（重新读取磁盘）", "Reload from disk"), func() {
		a.checkReaderDisk(a.readerActive, true)
	})
	if tab := a.currentReaderTab(); tab != nil && !tab.external {
		if ui.Button(c, t("复制路径", "Copy Path")).FontSize(actionFont).Height(toolButtonSize).Clicked() {
			if project, ok := a.project(tab.projectID); ok {
				a.copyEntryPath(c, project, tab.path, false)
			}
		}
		dirty := a.reader != nil && a.reader.Buffer.Version() != a.readerSaved
		if ui.Button(c, t("保存", "Save")).FontSize(actionFont).Height(toolButtonSize).Disabled(!dirty).Clicked() {
			a.savePreview()
		}
	}
}

// previewView is the reader: a file's head, with line numbers.
func (a *App) previewView(c *ui.Context) {
	p := a.palette
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
		bar := ui.Row(c).FillWidth().Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center)
		width := bar.Bounds().W
		if width <= 0 {
			width, _ = c.Size()
		}
		// Leave room for the Markdown switcher and save errors in the title row.
		inline := width >= 600 && (!isMarkdownPath(a.previewPath) || width >= 740) && a.previewSaveErr == ""
		bar.Children(func() {
			ui.Text(c, filepath.Base(a.previewPath)).FontSize(workspaceTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…").Tooltip(a.previewPath)
			if tab := a.readerActive; tab != nil && tab.external {
				ui.Text(c, t("只读", "Read-only")).FontSize(metaFont).TextColor(p.Faint)
			}
			if a.preview.Binary {
				ui.Text(c, t("二进制", "Binary")).FontSize(metaFont).TextColor(p.Faint)
			}
			if a.preview.Text != "" && !a.preview.Binary {
				// A file ending in a newline has one fewer line than newline count + 1.
				lines := a.preview.Lines
				if lines > 1 && strings.HasSuffix(a.preview.Text, "\n") {
					lines--
				}
				detail := fmt.Sprintf(t("%d 行 · %d 字节", "%d lines · %d bytes"), lines, a.preview.Bytes)
				if a.preview.Truncated {
					detail += t(" · 已截断", " · Truncated")
				}
				ui.Text(c, detail).FontSize(metaFont).TextColor(p.Muted).SingleLine().Ellipsis("…").Tooltip(detail)
				if a.previewSaveErr != "" {
					ui.Text(c, a.previewSaveErr).FontSize(metaFont).TextColor(p.Red).MaxLines(1).Ellipsis("…")
				} else if a.reader != nil && a.readerPath == a.previewPath && a.reader.Buffer.Version() != a.readerSaved {
					ui.Text(c, t("保存中…", "Saving…")).FontSize(metaFont).TextColor(p.Faint)
				}
				if isMarkdownPath(a.previewPath) {
					// A note is read as a page, and edited as its source: the toggle
					// is both, in the order the two are used.
					a.markdownModeToggle(c)
				}
				a.chromeButton(c, "list", toolButtonSize, t("换行", "Wrap"), a.readerWrap, a.toggleReaderWrap)
				a.iconButton(c, "search", t("在文件里搜索（⌘F）", "Find in file (⌘F)"), func() {
					a.previewEditor().Run(editor.Find)
				})
				if inline {
					ui.Box(c).Width(1).Height(16).Background(p.Separator)
					a.previewFileActions(c)
				}
			}
		})
		if !inline && a.preview.Text != "" && !a.preview.Binary {
			ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() { a.previewFileActions(c) })
		}
		if tab := a.readerActive; tab != nil && tab.conflict {
			// A disk change under unsaved edits: the user picks which side
			// wins; nothing is applied or written until then.
			ui.Row(c).FillWidth().Padding(6, 10).Gap(8).AlignItems(ui.Center).Background(p.Chip).Children(func() {
				ui.Text(c, t("文件已在磁盘上变更。", "The file changed on disk.")).FontSize(11).TextColor(p.Amber).Grow(1).MaxLines(1)
				if ui.Button(c, t("重载", "Reload")).FontSize(11).Clicked() {
					a.discardToDisk(tab)
				}
				if ui.Button(c, t("覆盖保存", "Overwrite")).FontSize(11).Clicked() {
					tab.modTime = tab.diskText.ModTime
					tab.conflict = false
					a.saveTab(tab, true)
				}
			})
		}
		ui.Box(c).Height(1).Background(p.Separator)
		// The usage popup opens below the caret's line, as IntelliJ's does.
		// This strip sits where the code starts and is zero high: it takes no
		// room and carries only the anchor, so the anchor's offset from the top
		// of the code is the caret line's.
		ui.Row(c).Height(0).Children(func() {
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
			a.usagesAnchor = ui.Box(c).Size(0, 0).Absolute().Top(top)
			// The line number's menu opens at the line it was pressed on, so the
			// card reads as that line's.
			a.gutterAnchor = ui.Box(c).Size(0, 0).Absolute().Top(gutterTop)
		})
		switch {
		case a.previewErr != "":
			ui.Text(c, a.previewErr).FontSize(12).TextColor(p.Red).Padding(16)
		case a.previewImage != nil:
			ui.Image(c, a.previewImage).Fit(ui.Contain).Grow(1).Padding(12)
		case isCSVPath(a.previewPath) && a.preview.Text != "":
			csvTable(c, a.previewPath, a.preview.Text)
		case isMarkdownPath(a.previewPath) && a.previewMarkdownPreview && a.preview.Text != "":
			a.previewMarkdownBody(c)
		// A new file is empty and read: the editor is where its first line
		// goes, so only a tab still waiting for its text says loading.
		case a.preview.Text == "" && (a.readerActive == nil || !a.readerActive.loaded):
			ui.Text(c, t("读取中…", "Loading…")).FontSize(12).TextColor(p.Faint).Padding(16)
		default:
			if a.preview.Binary {
				ui.Text(c, t("二进制文件，没有可预览的文本。", "Binary file; nothing to preview.")).FontSize(12).TextColor(p.Muted).Padding(16)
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
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
				if tab := a.readerActive; tab != nil {
					a.blameColumn(c, tab)
				}
				view := editor.View(c, state).Grow(1).FillHeight()
				if a.readerFocus {
					a.readerFocus = false
					view.AutoFocus()
				}
			})
		}
		a.readerStatusBar(c)
	})
}

// readerStatusHeight is the strip under the editor: the path on the left,
// and what the language server knows on the right.
const readerStatusHeight float32 = 24

// readerStatusBar draws the footer: where the file sits, then its language,
// whether its server is up, and the server's problems. Language state belongs
// together at the bottom, so a Cmd+click that does nothing points there.
func (a *App) readerStatusBar(c *ui.Context) {
	tab := a.readerActive
	if tab == nil {
		return
	}
	p := a.palette
	ui.Box(c).Height(1).Background(p.Separator)
	ui.Row(c).Height(readerStatusHeight).Padding(0, 10).Gap(10).AlignItems(ui.Center).Children(func() {
		path := ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(1).MinWidth(0)
		path.Children(func() {
			a.readerBreadcrumb(c, tab)
		})
		// The card may browse into a folder the file's own path never reaches,
		// so no piece hangs there; the path stands in for a piece that is gone,
		// and the card stays on screen instead of vanishing mid-browse.
		if a.folderOpen && !a.folderAnchor.Valid() {
			a.folderAnchor = path
		}
		ui.Box(c).Grow(1)
		if hint, warn := a.completionHint(tab); hint != "" {
			color := p.Muted
			if warn {
				color = p.Amber
			}
			ui.Text(c, hint).FontSize(10).TextColor(color).MaxWidth(420).MaxLines(1).Ellipsis("…")
		}
		a.readerLanguageStatus(c, tab)
	})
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
func (a *App) readerBreadcrumb(c *ui.Context, tab *readerTab) {
	crumbs := a.readerCrumbs(tab)
	if len(crumbs) == 0 {
		return
	}
	p := a.palette
	for i, crumb := range crumbs {
		if i > 0 {
			ui.Text(c, "›").FontSize(10).TextColor(p.Faint)
		}
		if crumb.dir != "" {
			button := ui.ButtonBase(c).Padding(1, 3).Radius(4).Cursor(ui.CursorPointer).
				Label(crumb.name).Tooltip(t("浏览 "+crumb.name, "Browse "+crumb.name))
			if button.Hovered() {
				button.Background(p.Hover)
			}
			button.Children(func() {
				ui.Text(c, crumb.name).FontSize(10).TextColor(p.Muted)
			})
			if button.Clicked() {
				root := crumb.dir
				if project, ok := a.project(tab.projectID); ok && project.Path != "" {
					root = project.Path
				}
				a.openFolderPanel(crumb.dir, root)
			}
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
		ui.Text(c, crumb.name).FontSize(10).TextColor(ink).MaxWidth(240).MaxLines(1).Ellipsis("…")
	}
}

// readerLanguageStatus draws what the language server knows: its language and
// name, whether it is up, its problems, and how to install or configure it.
func (a *App) readerLanguageStatus(c *ui.Context, tab *readerTab) {
	if tab.state == nil || !a.editorLSP() {
		return
	}
	abs := a.readerTabAbsPath(tab)
	spec := lsp.SpecForPath(abs)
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
		if language := languageDisplayName(lsp.LanguageIDForPath(abs)); language != "" {
			ui.Text(c, language).FontSize(10).TextColor(p.Muted)
		}
		if name := a.lspServerName(tab); name != "" && (tab.lspOpen || tab.lspStarting) {
			a.lspStatusChip(c, tab, name)
		}
	}
	if errors > 0 {
		ui.Text(c, "✕ "+strconv.Itoa(errors)).FontSize(10).TextColor(p.Red)
	}
	if warnings > 0 {
		ui.Text(c, "⚠ "+strconv.Itoa(warnings)).FontSize(10).TextColor(p.Amber)
	}
	if missing := a.lspInstallSpecFor(tab); missing != nil {
		// The installer runs in the background, so a busy one reports itself
		// here instead of offering a second click that would do nothing.
		if a.lspInstallBusy && a.lspInstallSpec != nil && a.lspInstallSpec.ID == missing.ID {
			ui.Text(c, t("正在后台安装…", "Installing in the background…")).FontSize(10).TextColor(p.Amber)
			return
		}
		// The missing server still has a working installer: offer it here
		// after the automatic prompt was dismissed.
		if ui.Button(c, t("安装", "Install")).FontSize(10).Padding(2, 6).
			TextColor(p.Amber).Clicked() {
			a.openActiveLSPInstall()
		}
		return
	}
	if hint == "" {
		return
	}
	ui.Text(c, hint).FontSize(10).TextColor(p.Amber).MaxWidth(320).MaxLines(1).Ellipsis("…")
	if spec == nil && ui.Button(c, t("配置", "Configure")).FontSize(10).Padding(2, 6).Clicked() {
		a.openLSPSettings()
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
func (a *App) readerTabChip(c *ui.Context, tab *readerTab) {
	p := a.palette
	active := a.readerActive == tab && a.frontKind() == "reader"
	name := filepath.Base(tab.path)
	chip := ui.Row(c).Height(26).Padding(0, 10).Gap(6).Radius(itemRadius).MinWidth(96).MaxWidth(tabMaxWidth).AlignItems(ui.Center)
	if a.readerTabReveal == tab {
		// Keep the file just chosen on screen: the strip scrolls to show it.
		chip.ScrollIntoView()
		a.readerTabReveal = nil
	}
	switch {
	case active:
		chip.Background(p.Hover)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	closed := false
	chip.Children(func() {
		ui.Image(c, FileIcon(tab.path, false, false, p.Dark)).Size(12, 12)
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(c, name).FontSize(12).TextColor(ink).Grow(1).SingleLine().Ellipsis("…").Tooltip(name)
		if tab.external {
			ui.Text(c, t("只读", "RO")).FontSize(9).TextColor(p.Faint)
		}
		if a.readerTabDirty(tab) {
			ui.Box(c).Size(6, 6).Radius(3).Background(p.Amber)
		}
		if active || chip.Hovered() {
			close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label(t("关闭文件", "Close file"))
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				ui.Box(c).Width(16).Height(16).Center().Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
					}
				})
			})
			if close.Clicked() {
				closed = true
			}
		} else {
			// Same as the session tabs: the cross keeps its room while hidden,
			// so hovering never widens a tab under the pointer.
			ui.Box(c).Width(16).Height(16).Shrink(0)
		}
	})
	if closed {
		a.closeReaderTab(tab)
		return
	}
	if chip.Clicked() && !active {
		a.activateReaderTab(tab)
		a.readerFocus = true
	}
}

// markdownModeToggle is the reader's 预览 / 源码 switch for a Markdown file: a
// note opens as its rendered page, and the source is one click away.
func (a *App) markdownModeToggle(c *ui.Context) {
	p := a.palette
	ui.Row(c).Height(toolButtonSize).Padding(1).Radius(7).Gap(1).
		Background(p.Chip).AlignItems(ui.Center).Children(func() {
		segment := func(label string, on bool, run func()) {
			button := ui.Row(c).Height(toolButtonSize-4).Padding(0, 8).Radius(6).AlignItems(ui.Center).Label(label)
			ink := p.Muted
			if on {
				button.Background(p.Surface)
				ink = p.Ink
			} else if button.Hovered() {
				button.Background(p.Hover)
			}
			button.Children(func() {
				ui.Text(c, label).FontSize(11).TextColor(ink)
			})
			if button.Clicked() && !on {
				run()
			}
		}
		segment(t("预览", "Preview"), a.previewMarkdownPreview, func() {
			a.previewMarkdownPreview = true
		})
		segment(t("源码", "Source"), !a.previewMarkdownPreview, func() {
			a.previewMarkdownPreview = false
			a.readerFocus = true
		})
	})
}

// previewToggle is one option in the reader's header: a chip when it is on.
func (a *App) previewToggle(c *ui.Context, label string, on bool, run func()) {
	p := a.palette
	button := ui.Button(c, label).FontSize(11).Padding(2, 6)
	if on {
		button.Background(p.Chip)
	}
	if button.Clicked() {
		run()
	}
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
