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

// openPreview reads a project file into the reader column.
func (a *App) openPreview(projectID, path string) {
	a.previewPath = path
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
			a.previewErr = "无法解码图片：" + err.Error()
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

// previewEditor is the read-only editor the reader shows: syntax colors and
// line numbers come from the editor rather than a hand-built list.
func (a *App) previewEditor() *editor.State {
	if a.reader != nil && a.readerPath == a.previewPath {
		return a.reader
	}
	state := &editor.State{Buffer: editor.NewBuffer(a.preview.Text), ReadOnly: true}
	if language := editor.LanguageFor(filepath.Base(a.previewPath)); language != nil {
		state.Buffer.SetLanguage(language)
	}
	a.reader, a.readerPath = state, a.previewPath
	return state
}

// previewView is the reader: a file's head, with line numbers.
func (a *App) previewView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, filepath.Base(a.previewPath)).FontSize(13).Bold().TextColor(p.Ink).Grow(1).Ellipsis("…")
			if a.preview.Binary {
				ui.Text(c, "二进制").FontSize(10).TextColor(p.Faint)
			}
			if ui.Button(c, "关闭").FontSize(11).Clicked() {
				a.previewPath = ""
			}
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
			ui.Text(c, "读取中…").FontSize(12).TextColor(p.Faint).Padding(16)
		default:
			if a.preview.Binary {
				ui.Text(c, "二进制文件，没有可预览的文本。").FontSize(12).TextColor(p.Muted).Padding(16)
				return
			}
			editor.View(c, a.previewEditor()).Grow(1).ReadOnly(true)
			ui.Row(c).Height(26).Padding(0, 14).AlignItems(ui.Center).Children(func() {
				detail := fmt.Sprintf("%d 行 · %d 字节", a.preview.Lines, a.preview.Bytes)
				if a.preview.Truncated {
					detail += " · 已截断"
				}
				ui.Text(c, detail).FontSize(10).TextColor(p.Faint)
			})
		}
	})
}
