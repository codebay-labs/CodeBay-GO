package app

import (
	"context"
	"fmt"
	"path/filepath"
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
	project, ok := a.project(projectID)
	if !ok {
		return
	}
	dir := project.Path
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
		case a.preview.Text == "":
			ui.Text(c, "读取中…").FontSize(12).TextColor(p.Faint).Padding(16)
		default:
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
