package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/codebay-labs/codebay-go/internal/files"
)

// openPreviewAt opens a file and asks the reader to show a line, which is what
// a path click in the terminal carries.
func (a *App) openPreviewAt(projectID, path string, line int) {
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
		return a.reader
	}
	state := &editor.State{
		Buffer:   editor.NewBuffer(a.preview.Text),
		SoftWrap: a.readerWrap,
		// A file outside the project is a definition's target, not something
		// this reader can write back.
		ReadOnly: tab != nil && tab.external,
		// ⌘S saves the file; the editor must let the key through rather than
		// keeping it to itself, which is what a focused editor does by default.
		Bindings: []editor.Binding{{Mods: ui.Super, Key: ui.KeyS, Command: editor.NoCommand}},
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
	}
	a.bindLSP(state, tab)
	a.ensureReaderLSP(tab)
	return state
}

// savePreview writes the active reader tab back to its file. It runs on the
// autosave tick, on ⌘S and before a tab closes.
func (a *App) savePreview() {
	a.saveReaderTab(a.currentReaderTab())
}

// saveReaderTab writes one tab's buffer to disk, keeping a failed write on the
// header rather than losing the reason. External and binary files are never
// written, and an unchanged buffer starts no goroutine.
func (a *App) saveReaderTab(tab *readerTab) {
	if tab == nil || tab.external || tab.state == nil || tab.text.Binary {
		return
	}
	buffer := tab.state.Buffer
	version := buffer.Version()
	if version == tab.saved {
		return
	}
	text := buffer.String()
	path := tab.path
	projectID := tab.projectID
	go func() {
		dir := ""
		if p, ok := a.project(projectID); ok {
			dir = p.Path
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := files.New().Write(ctx, dir, path, text)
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
	a.savePreview()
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
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ui.DecodeImage(data)
}

// previewAutosaveDelay is how long typing must stop before the file is saved.
const previewAutosaveDelay = 800 * time.Millisecond

// previewView is the reader: a file's head, with line numbers.
func (a *App) previewView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
		if len(a.readerTabs) > 1 {
			a.readerTabStrip(c)
		}
		ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, filepath.Base(a.previewPath)).FontSize(13).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			if tab := a.readerActive; tab != nil && tab.external {
				ui.Text(c, t("只读", "Read-only")).FontSize(10).TextColor(p.Faint)
			}
			if a.preview.Binary {
				ui.Text(c, t("二进制", "Binary")).FontSize(10).TextColor(p.Faint)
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
				ui.Text(c, detail).FontSize(10).TextColor(p.Faint)
				if a.previewSaveErr != "" {
					ui.Text(c, a.previewSaveErr).FontSize(10).TextColor(p.Red).MaxLines(1).Ellipsis("…")
				} else if a.reader != nil && a.readerPath == a.previewPath && a.reader.Buffer.Version() != a.readerSaved {
					ui.Text(c, t("保存中…", "Saving…")).FontSize(10).TextColor(p.Faint)
				}
				if a.lspInstallSpecFor(a.readerActive) != nil {
					// The missing server still has a working installer: offer it
					// here after the automatic prompt was dismissed.
					if ui.Button(c, t("安装", "Install")).FontSize(10).Padding(2, 6).
						TextColor(p.Amber).Clicked() {
						a.openActiveLSPInstall()
					}
				} else if a.lspHint != "" {
					ui.Text(c, a.lspHint).FontSize(10).TextColor(p.Amber).MaxWidth(360).MaxLines(1).Ellipsis("…")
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
			}
			a.iconButton(c, "x", t("关闭", "Close"), func() {
				if a.readerActive != nil {
					a.closeReaderTab(a.readerActive)
					return
				}
				a.previewPath = ""
			})
		})
		ui.Box(c).Height(1).Background(p.Separator)
		switch {
		case a.previewErr != "":
			ui.Text(c, a.previewErr).FontSize(12).TextColor(p.Red).Padding(16)
		case a.previewImage != nil:
			ui.Image(c, a.previewImage).Fit(ui.Contain).Grow(1).Padding(12)
		case isCSVPath(a.previewPath) && a.preview.Text != "":
			csvTable(c, a.previewPath, a.preview.Text)
		case isMarkdownPath(a.previewPath) && a.previewMarkdownPreview && a.preview.Text != "":
			a.previewMarkdownBody(c)
		case a.preview.Text == "":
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
			view := editor.View(c, state).Grow(1)
			if a.readerFocus {
				a.readerFocus = false
				view = view.AutoFocus()
			}
		}
	})
}

// readerTabStrip is the row of open files above the reader's header. It only
// appears once a second file is open, so a single file keeps the old look.
func (a *App) readerTabStrip(c *ui.Context) {
	p := a.palette
	ui.Row(c).Height(32).Padding(4, 6).AlignItems(ui.Center).Children(func() {
		ui.ScrollHorizontal(c).Grow(1).Height(28).Children(func() {
			ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
				for _, tab := range a.readerTabs {
					a.readerTabChip(c, tab)
				}
			})
		})
	})
	ui.Box(c).Height(1).Background(p.Separator)
}

// readerTabChip draws one open file: its name, a dot while it is dirty, and a
// close cross. The active tab is the card's surface; the rest sit on the card.
func (a *App) readerTabChip(c *ui.Context, tab *readerTab) {
	p := a.palette
	active := a.readerActive == tab
	chip := ui.Row(c).Height(26).Padding(2, 6).Gap(4).Radius(6).MinWidth(80).MaxWidth(190).AlignItems(ui.Center)
	if active {
		chip.Background(p.Surface)
	} else if chip.Hovered() {
		chip.Background(p.Hover)
	}
	closed := false
	chip.Children(func() {
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(c, filepath.Base(tab.path)).FontSize(11).TextColor(ink).Grow(1).MaxLines(1).Ellipsis("…")
		if tab.external {
			ui.Text(c, t("只读", "RO")).FontSize(9).TextColor(p.Faint)
		}
		if a.readerTabDirty(tab) {
			ui.Box(c).Size(6, 6).Radius(3).Background(p.Amber)
		}
		closeBox := ui.Row(c).Size(16, 16).Radius(4).AlignItems(ui.Center).Justify(ui.Center)
		if closeBox.Hovered() {
			closeBox.Background(p.Hover)
		}
		closeBox.Children(func() {
			ui.Text(c, "×").FontSize(12).TextColor(p.Faint)
		})
		if closeBox.Clicked() {
			closed = true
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
