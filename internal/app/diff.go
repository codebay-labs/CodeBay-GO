package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// openDiff loads one change's patch into the reader column.
func (a *App) openDiff(project projects.Project, change gitread.FileChange) {
	a.previewPath = ""
	a.diff = nil
	a.diffTitle = change.Path
	a.diffErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, err := gitread.New()
		if err != nil {
			a.post(func() { a.diffErr = err.Error() })
			return
		}
		patch, err := reader.FilePatch(ctx, project.Path, change)
		a.post(func() {
			if a.diffTitle != change.Path {
				return
			}
			if err != nil {
				a.diffErr = err.Error()
				return
			}
			a.diff = &patch
		})
	}()
}

// diffView draws the patch: one row per line, colored by kind.
func (a *App) diffView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, a.diffTitle).FontSize(13).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			if a.diff != nil {
				ui.Text(c, fmt.Sprintf("+%d −%d", a.diff.AddedLines(), a.diff.RemovedLines())).
					FontSize(10).TextColor(p.Faint)
			}
			if ui.Button(c, "关闭").FontSize(11).Clicked() {
				a.diff = nil
				a.diffTitle = ""
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		switch {
		case a.diffErr != "":
			ui.Text(c, a.diffErr).FontSize(12).TextColor(p.Red).Padding(16)
		case a.diff == nil:
			ui.Text(c, "读取补丁…").FontSize(12).TextColor(p.Faint).Padding(16)
		case a.diff.Binary:
			ui.Text(c, "二进制文件，无文本差异。").FontSize(12).TextColor(p.Muted).Padding(16)
		case a.diff.HasNoTextualChanges():
			ui.Text(c, "没有文本差异。").FontSize(12).TextColor(p.Muted).Padding(16)
		default:
			rows := diffRows(a.diff)
			ui.List(c, nil, len(rows), func(i int) {
				row := rows[i]
				line := ui.Row(c).Key(i).Padding(0, 14).Gap(8).AlignItems(ui.Center)
				if row.background.A != 0 {
					line.Background(row.background)
				}
				line.Children(func() {
					ui.Text(c, row.gutter).Font("SF Mono").FontSize(10).TextColor(p.Faint).Width(40)
					ui.Text(c, row.text).Font("SF Mono").FontSize(12).TextColor(row.color).
						MaxLines(1).Ellipsis("…").Grow(1)
				})
			}).Grow(1)
		}
	})
}

type diffRow struct {
	gutter     string
	text       string
	color      ui.Color
	background ui.Color
}

func diffRows(patch *gitdiff.Patch) []diffRow {
	p := Light()
	rows := make([]diffRow, 0, 128)
	for _, hunk := range patch.Hunks {
		rows = append(rows, diffRow{gutter: "", text: hunk.Header, color: p.Faint})
		for _, line := range hunk.Lines {
			row := diffRow{text: line.Text}
			switch line.Kind {
			case gitdiff.Added:
				row.color = p.Green
				row.background = hexaAlpha(p.Green, 0.10)
			case gitdiff.Removed:
				row.color = p.Red
				row.background = hexaAlpha(p.Red, 0.10)
			default:
				row.color = p.Ink
			}
			rows = append(rows, row)
		}
	}
	if patch.Truncated {
		rows = append(rows, diffRow{text: "…（补丁已截断）", color: p.Faint})
	}
	return rows
}

func hexaAlpha(c ui.Color, alpha float32) ui.Color {
	return ui.RGBA(c.R, c.G, c.B, alpha)
}

var _ = strings.TrimSpace
