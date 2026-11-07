package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/files"
)

// openPreviewAt opens a file and asks the reader to show a line, which is what
// a path click in the terminal carries.
func (a *App) openPreviewAt(projectID, path string, line int) {
	a.previewLine = line
	a.loadPreview(projectID, path)
	a.readerFocus = true
}

// openPreview reads a project file into the reader column from its start.
func (a *App) openPreview(projectID, path string) {
	a.previewLine = 0
	a.loadPreview(projectID, path)
	a.readerFocus = true
}

func (a *App) loadPreview(projectID, path string) {
	a.previewPath = path
	// No content match yet: -1, because a zero line would highlight the first one.
	a.previewMatchLine = -1
	a.previewErr = ""
	a.preview = files.Text{}
	a.previewImage = nil
	a.reader, a.readerPath = nil, ""
	project, ok := a.project(projectID)
	if !ok {
		return
	}
	dir := project.Path
	if isImagePath(path) {
		go a.loadPreviewImage(dir, path)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		text, err := files.New().Read(ctx, dir, path)
		a.post(func() {
			if a.previewPath != path {
				return
			}
			if err != nil {
				a.previewErr = err.Error()
				return
			}
			a.preview = text
		})
	}()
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

// loadPreviewImage decodes a picture for the reader.
// ponytail: reads the whole file into memory; stream or thumbnail it if a
// user ever opens a multi-hundred-megabyte image.
func (a *App) loadPreviewImage(dir, path string) {
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		a.post(func() { a.previewErr = err.Error() })
		return
	}
	source, err := ui.DecodeImage(data)
	a.post(func() {
		if a.previewPath != path {
			return
		}
		if err != nil {
			a.previewErr = t("无法解码图片：", "Could not decode image: ") + err.Error()
			return
		}
		a.previewImage = source
	})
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

// previewEditor is the read-only editor the reader shows: syntax colors, line
// numbers, soft wrap, find and go-to-line come from the editor.
func (a *App) previewEditor() *editor.State {
	if a.reader != nil && a.readerPath == a.previewPath {
		a.reader.SoftWrap = a.readerWrap
		a.applyReaderTheme(a.reader)
		return a.reader
	}
	state := &editor.State{
		Buffer:      editor.NewBuffer(a.preview.Text),
		ReadOnly:    true,
		SoftWrap:    a.readerWrap,
		LineNumbers: editor.LineNumbersOn,
	}
	if language := editor.LanguageFor(filepath.Base(a.previewPath)); language != nil {
		state.Buffer.SetLanguage(language)
	}
	a.applyReaderTheme(state)
	a.reader, a.readerPath = state, a.previewPath
	return state
}

// previewView is the reader: a file's head, with line numbers.
func (a *App) previewView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, filepath.Base(a.previewPath)).FontSize(13).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			if a.preview.Binary {
				ui.Text(c, t("二进制", "Binary")).FontSize(10).TextColor(p.Faint)
			}
			if a.preview.Text != "" && a.preview.Binary {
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
				a.chromeButton(c, "list", toolButtonSize, t("换行", "Wrap"), a.readerWrap, func() { a.readerWrap = !a.readerWrap })
				a.iconButton(c, "search", t("在文件里搜索（⌘F）", "Find in file (⌘F)"), func() {
					a.previewEditor().Run(editor.Find)
				})
			}
			a.iconButton(c, "x", t("关闭", "Close"), func() { a.previewPath = "" })
		})
		ui.Box(c).Height(1).Background(p.Separator)
		switch {
		case a.previewErr != "":
			ui.Text(c, a.previewErr).FontSize(12).TextColor(p.Red).Padding(16)
		case a.previewImage != nil:
			ui.Image(c, a.previewImage).Fit(ui.Contain).Grow(1).Padding(12)
		case isCSVPath(a.previewPath) && a.preview.Text != "":
			csvTable(c, a.previewPath, a.preview.Text)
		case a.preview.Text == "":
			ui.Text(c, t("读取中…", "Loading…")).FontSize(12).TextColor(p.Faint).Padding(16)
		default:
			if a.preview.Binary {
				ui.Text(c, t("二进制文件，没有可预览的文本。", "Binary file; nothing to preview.")).FontSize(12).TextColor(p.Muted).Padding(16)
				return
			}
			state := a.previewEditor()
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
// own grey ground: the Swift reader's page is the card's colour.
func (a *App) applyReaderTheme(state *editor.State) {
	state.Theme = a.cardEditorTheme()
}

// cardEditorTheme is the editor painted on a card: its ground is the column's,
// and a read-only reader shows neither an active line nor a caret.
func (a *App) cardEditorTheme() *editor.Theme {
	ground := a.terminalGround()
	theme := editor.DefaultTheme(a.palette.Theme())
	theme.Background = ground
	// A zero colour means "use the default", so the card's own colour is what hides
	// them, not transparency.
	theme.ActiveLine = ground
	theme.Cursor = ground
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
