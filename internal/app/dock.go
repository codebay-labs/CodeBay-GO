package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

var dockFaces = []string{"树", "文件", "Git", "shell"}

// dockView is the right column: a face switcher and the face it shows.
func (a *App) dockView(c *ui.Context) {
	p := a.palette
	ui.Column(c).Width(dockWidth).Shrink(0).FillHeight().Background(p.Canvas).
		Padding(8).Gap(8).Children(func() {
		ui.Row(c).Gap(2).Children(func() {
			for i, name := range dockFaces {
				pill := ui.Button(c, name).FontSize(11).Grow(1).MinWidth(0).Height(controlSize)
				if i == a.dockFace {
					pill.Background(p.Chip).TextColor(p.Ink)
				}
				if pill.Clicked() {
					a.dockFace = i
				}
			}
		})
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Text(c, "先添加一个项目。").FontSize(12).TextColor(p.Muted).Padding(8)
			return
		}
		a.ensurePanels(project)
		data := a.panelsFor(project.ID)
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
			switch a.dockFace {
			case 0:
				a.worktreesFace(c, project, data)
			case 1:
				a.filesFace(c, project, data)
			case 2:
				a.gitFace(c, project, data)
			default:
				a.shellFace(c, project)
			}
		})
	})
}

func (a *App) dockHeader(c *ui.Context, title, detail string) {
	p := a.palette
	ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, title).FontSize(11).Bold().TextColor(p.Ink).Grow(1)
		if detail != "" {
			ui.Text(c, detail).FontSize(10).TextColor(p.Faint).Ellipsis("…")
		}
	})
}

func (a *App) worktreesFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	a.dockHeader(c, "工作树", branchOf(data))
	ui.Scroll(c).Grow(1).Gap(1).Children(func() {
		if data.loading {
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		seen := map[string]bool{}
		paths := []string{project.Path}
		for _, wt := range data.worktrees {
			if wt.Path != "" && wt.Path != project.Path {
				paths = append(paths, wt.Path)
			}
		}
		for _, path := range paths {
			if seen[path] {
				continue
			}
			seen[path] = true
			row := ui.Row(c).Key("wt:"+path).Height(dockRowHeight).Padding(0, 6).Gap(6).
				Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Green)
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, filepath.Base(path)).FontSize(12).TextColor(p.Ink).Ellipsis("…")
					ui.Text(c, shorten(path)).FontSize(10).TextColor(p.Faint).Ellipsis("…")
				})
			})
			if row.Clicked() {
				a.activeWorkspace = path
			}
		}
	})
}

func (a *App) filesFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	a.dockHeader(c, "项目文件", fmt.Sprintf("%d", len(data.files)))
	ui.Scroll(c).Grow(1).Gap(0).Children(func() {
		if data.loading {
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		limit := len(data.files)
		if limit > 400 {
			limit = 400
		}
		for _, path := range data.files[:limit] {
			row := ui.Row(c).Key("f:"+path).Height(dockRowHeight-4).Padding(0, 6).Gap(6).
				Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, filepath.Base(path)).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
				if dir := filepath.Dir(path); dir != "." {
					ui.Text(c, dir).FontSize(10).TextColor(p.Faint).MaxWidth(96).Ellipsis("…")
				}
			})
			if row.Clicked() {
				a.openPreview(project.ID, path)
			}
		}
	})
}

func (a *App) gitFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	a.dockHeader(c, "Git 变更", fmt.Sprintf("%d 个", len(data.changes)))
	ui.Scroll(c).Grow(1).Gap(0).Children(func() {
		if data.loading {
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		if len(data.changes) == 0 {
			ui.Text(c, "工作区干净。").FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		for i, rawChange := range data.changes {
			change := rawChange
			row := ui.Row(c).Key(fmt.Sprintf("g:%d", i)).Height(dockRowHeight-4).
				Padding(0, 6).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, markOf(change)).FontSize(10).Bold().TextColor(colorOf(p, change)).
					Width(12).TextAlign(ui.Center)
				ui.Text(c, filepath.Base(change.Path)).FontSize(12).TextColor(p.Ink).
					Grow(1).Ellipsis("…")
				if change.Added != nil || change.Removed != nil {
					ui.Text(c, counts(change)).FontSize(10).TextColor(p.Faint)
				}
			})
			if row.Clicked() {
				a.openDiff(project, change)
			}
		}
	})
	a.commitBox(c, project)
}

// commitBox is the dock's commit form: staged changes, a message, commit.
func (a *App) commitBox(c *ui.Context, project projects.Project) {
	p := a.palette
	ui.Column(c).Gap(6).Padding(6, 0).Children(func() {
		ui.Box(c).Height(1).Background(p.Separator)
		ui.TextArea(c, &a.commitDraft).Placeholder("提交信息").Height(56).FontSize(12)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if a.commitBusy {
				ui.Text(c, a.commitStatus).FontSize(10).TextColor(p.Faint).Grow(1)
			} else {
				ui.Text(c, a.commitStatus).FontSize(10).TextColor(p.Muted).Grow(1).MaxLines(2).Ellipsis("…")
			}
			if ui.Button(c, "暂存全部").FontSize(11).Clicked() {
				a.stageAll(project)
			}
			if ui.Button(c, "✨").FontSize(11).Label("用 AI 生成提交信息").Clicked() {
				a.generateCommitMessage(project)
			}
			if ui.PrimaryButton(c, "提交").FontSize(11).Clicked() {
				a.commitIndex(project, strings.TrimSpace(a.commitDraft))
			}
		})
	})
}

func (a *App) shellFace(c *ui.Context, project projects.Project) {
	p := a.palette
	a.dockHeader(c, "shell", "")
	ui.Text(c, shorten(project.Path)).FontSize(10).TextColor(p.Faint).Padding(2)
	if ui.Button(c, "在这个目录打开 shell").Clicked() {
		a.openShell(project.Path)
	}
	ui.Text(c, "shell 会在中间列开一个新标签。").FontSize(10).TextColor(p.Faint).Padding(2)
}

func branchOf(data *panelData) string {
	if data == nil || data.branch == "" {
		return ""
	}
	return "⎇ " + data.branch
}

func shorten(path string) string {
	home := homeDir()
	if strings.HasPrefix(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

func markOf(change gitread.FileChange) string {
	switch change.Kind {
	case gitread.Added:
		return "A"
	case gitread.Deleted:
		return "D"
	case gitread.Renamed:
		return "R"
	case gitread.Untracked:
		return "?"
	case gitread.Unmerged:
		return "!"
	}
	return "M"
}

func colorOf(p Palette, change gitread.FileChange) ui.Color {
	switch change.Kind {
	case gitread.Added, gitread.Untracked:
		return p.Green
	case gitread.Deleted:
		return p.Red
	case gitread.Unmerged:
		return p.Red
	}
	return p.Amber
}

func counts(change gitread.FileChange) string {
	added, removed := 0, 0
	if change.Added != nil {
		added = *change.Added
	}
	if change.Removed != nil {
		removed = *change.Removed
	}
	return fmt.Sprintf("+%d −%d", added, removed)
}
