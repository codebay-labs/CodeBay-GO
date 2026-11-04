package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// worktreesFace is dock face 0: the project's own checkout and its worktrees.
func (a *App) worktreesFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	st := a.dockSt()
	ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, project.Name).FontSize(13).Bold().TextColor(p.Ink).Grow(1)
		if st.busy {
			ui.Text(c, "执行中…").FontSize(10).TextColor(p.Faint)
		} else if data.root != "" {
			if ui.Button(c, "清理").FontSize(10).Height(20).
				Label("清理失效的工作树记录").Clicked() {
				a.pruneWorktrees(project)
			}
		}
		a.iconButton(c, "plus", "新建工作树", func() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		}).MinWidth(0)
	})
	ui.Text(c, "工作区").FontSize(10).LetterSpacing(0.4).TextColor(p.Faint).Padding(8, 6, 4, 6)
	ui.Scroll(c).Grow(1).Gap(1).Children(func() {
		switch {
		case data.loading:
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
		case data.root == "":
			a.dockEmpty(c, "不是 git 仓库。", "工作树和分支需要这个目录在 git 仓库里。")
		default:
			a.worktreeGroup(c, project, data)
			if st.worktreeTreeOpen {
				a.worktreeRows(c, project, data)
			}
		}
	})
	a.dockStatusLine(c)
	if data.root != "" {
		if ui.Button(c, "＋ 新建工作树").FontSize(11).FillWidth().Clicked() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		}
	}
}

// worktreeGroup is the tree's root row: the checkout, its worktrees, and how
// many of them there are.
func (a *App) worktreeGroup(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	st := a.dockSt()
	count := len(data.worktrees)
	if count == 0 {
		count = 1
	}
	row := ui.Row(c).Key("wt-group").Height(dockRowHeight).Padding(0, 6).Gap(6).
		Radius(rowRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		arrow := "chevron-right"
		if st.worktreeTreeOpen {
			arrow = "chevron-down"
		}
		if svg := Chrome(arrow); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
		}
		if svg := Chrome("stack"); svg != nil {
			ui.Icon(c, svg).Size(14, 14).TextColor(p.Muted)
		}
		ui.Text(c, "主工作区").FontSize(12).TextColor(p.Ink)
		ui.Spacer(c)
		ui.Text(c, fmt.Sprintf("%d 个子项目", count)).FontSize(10).TextColor(p.Faint)
	})
	if row.Clicked() {
		st.worktreeTreeOpen = !st.worktreeTreeOpen
	}
}

// worktreeRows draws the project directory first, then every other worktree.
func (a *App) worktreeRows(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	branchAt := make(map[string]string, len(data.worktrees))
	for _, worktree := range data.worktrees {
		if worktree.Path != "" {
			branchAt[filepath.Clean(worktree.Path)] = worktree.Branch
		}
	}
	paths := []string{project.Path}
	for _, worktree := range data.worktrees {
		path := filepath.Clean(worktree.Path)
		if worktree.Path != "" && path != filepath.Clean(project.Path) {
			paths = append(paths, worktree.Path)
		}
	}
	selected := a.activeWorkspace
	if selected == "" {
		selected = project.Path
	}
	seen := map[string]bool{}
	for _, rawPath := range paths {
		path := filepath.Clean(rawPath)
		if seen[path] {
			continue
		}
		seen[path] = true
		current := path == filepath.Clean(selected)
		isMain := path == filepath.Clean(project.Path)
		branch := branchAt[path]

		row := ui.Row(c).Key("wt:"+path).Height(dockRowHeight).Padding(0, 6).Gap(6).
			Radius(rowRadius).AlignItems(ui.Center)
		switch {
		case current:
			row.Background(p.Selection)
		case row.Hovered():
			row.Background(p.Hover)
		}
		row.Children(func() {
			if icon := FileIcon(path, true, false, p.Dark); icon != nil {
				ui.Icon(c, icon).Size(14, 14).TextColor(p.Muted)
			}
			ui.Text(c, filepath.Base(path)).FontSize(12).TextColor(p.Ink).Grow(1).
				MaxLines(1).Ellipsis("…")
			if branch != "" {
				if svg := Chrome("git-branch"); svg != nil {
					ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
				}
				ui.Text(c, branch).FontSize(10).TextColor(p.Faint).MaxLines(1)
			}
			if current {
				ui.Text(c, "当前").FontSize(9).TextColor(p.Green)
			}
		})
		if row.Clicked() {
			a.activeWorkspace = path
		}
		if !isMain {
			row.PopoverMenu(func(m *ui.Menu) {
				if m.Item("删除工作树…").Chosen() {
					a.askRemoveWorktree(project, path)
				}
			})
		}
	}
}

// newWorktreeDialog asks for the directory name and the branch to check out.
func (a *App) newWorktreeDialog(c *ui.Context) {
	st := a.dockSt()
	if !st.worktreeOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.worktreeOpen = false
		return
	}
	root := a.panelsFor(project.ID).root
	p := a.palette
	ui.Modal(c, &st.worktreeOpen, func() {
		ui.Column(c).Width(380).Gap(10).Children(func() {
			ui.Text(c, "新建工作树").FontSize(15).Bold().TextColor(p.Ink)
			ui.Field(c, "名称", func() {
				ui.TextInput(c, &st.worktreeName).AutoFocus().Placeholder("feat-login")
			})
			ui.Field(c, "分支名", func() {
				ui.TextInput(c, &st.worktreeBranch).Placeholder("feat/login")
			})
			switch {
			case root == "":
				ui.Text(c, "先把这个项目放进 git 仓库。").FontSize(11).TextColor(p.Amber)
			case strings.TrimSpace(st.worktreeName) != "":
				ui.Text(c, availableWorktreePath(root, strings.TrimSpace(st.worktreeName))).
					FontSize(10).TextColor(p.Faint).Ellipsis("…")
			default:
				ui.Text(c, "工作树会放在仓库旁边的 .worktrees 目录。").FontSize(10).TextColor(p.Faint)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					st.worktreeOpen = false
				}
				name := strings.TrimSpace(st.worktreeName)
				branch := strings.TrimSpace(st.worktreeBranch)
				create := ui.PrimaryButton(c, "创建工作树").Disabled(name == "" || branch == "" || root == "")
				if create.Clicked() && name != "" && branch != "" && root != "" {
					st.worktreeOpen = false
					a.createWorktree(project, name, branch)
				}
			})
		})
	})
}

// createWorktree adds one worktree; the name places it, the branch checks out.
func (a *App) createWorktree(project projects.Project, name, branch string) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish("新建工作树失败：不是 git 仓库。", true)
		return
	}
	path := availableWorktreePath(root, name)
	a.dockWrite("新建工作树失败", "已新建工作树 "+name+"。", project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			_, err := writer.AddWorktree(ctx, gitwrite.AddWorktreeOptions{
				RepositoryRoot: root, Path: path, Branch: branch,
			})
			return err
		}, func() { a.activeWorkspace = path })
}

// pruneWorktrees clears git's records of worktrees whose directories are gone.
func (a *App) pruneWorktrees(project projects.Project) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish("清理失败：不是 git 仓库。", true)
		return
	}
	a.dockWrite("清理失败", "已清理失效的工作树记录。", project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			_, err := writer.PruneWorktrees(ctx, root)
			return err
		}, nil)
}

// askRemoveWorktree plans one removal and asks for confirmation. A clean
// worktree is planned safely; a dirty one is planned again with force, and the
// confirmation says what that loses.
func (a *App) askRemoveWorktree(project projects.Project, path string) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish("删除工作树失败：不是 git 仓库。", true)
		return
	}
	if !a.dockBegin("正在准备删除…") {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		var plan gitwrite.Plan
		forced := false
		if err == nil {
			plan, err = writer.PlanRemoveWorktree(ctx, root, path, false)
			if errors.Is(err, gitwrite.ErrDirtyWorktree) {
				plan, err = writer.PlanRemoveWorktree(ctx, root, path, true)
				forced = err == nil
			}
		}
		if err != nil {
			a.post(func() {
				a.dockFinish("删除工作树失败："+dockWorktreeError(err), true)
				a.refreshDock(project)
			})
			return
		}
		confirm := dockConfirm{
			open:    true,
			title:   "删除工作树？",
			action:  "确认删除",
			details: worktreeImpactLines(plan.Impact),
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    "已删除工作树。",
			failure: "删除工作树失败",
			after: func() {
				if filepath.Clean(a.activeWorkspace) == filepath.Clean(path) {
					a.activeWorkspace = project.Path
				}
			},
		}
		if forced {
			confirm.warning = "工作树有未提交的改动，删除后这些文件无法恢复。"
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = "等待确认。", false
		})
	}()
}

// worktreeImpactLines is what the removal confirmation says the plan found.
func worktreeImpactLines(impact gitwrite.Impact) []string {
	lines := []string{"路径：" + shorten(impact.WorktreePath)}
	branch := impact.WorktreeBranch
	if branch == "" {
		branch = "游离 HEAD"
	}
	lines = append(lines, "分支："+branch)
	if impact.Total() > 0 {
		lines = append(lines, fmt.Sprintf("未提交：%d 个文件（已跟踪 %d，未跟踪 %d，冲突 %d）",
			impact.Total(), impact.Tracked, impact.Untracked, impact.Conflicted))
	} else {
		lines = append(lines, "没有未提交的改动。")
	}
	if impact.RunningSessions > 0 {
		lines = append(lines, fmt.Sprintf("有 %d 个会话正在这里运行。", impact.RunningSessions))
	}
	return lines
}

// dockWorktreeError keeps git's words unless this app has a plainer sentence.
func dockWorktreeError(err error) string {
	if errors.Is(err, gitwrite.ErrMainWorktree) {
		return "主工作树不能删除。"
	}
	return err.Error()
}

// worktreePath is where a worktree called name belongs: a hidden .worktrees
// beside the repository, where project scans will not find it.
func worktreePath(root, name string) string {
	component := strings.TrimSpace(strings.ReplaceAll(name, "/", "-"))
	leaf := filepath.Base(root)
	if component != "" {
		leaf += "-" + component
	}
	return filepath.Join(filepath.Dir(root), ".worktrees", leaf)
}

// availableWorktreePath is worktreePath with a free suffix when it is taken.
func availableWorktreePath(root, name string) string {
	first := worktreePath(root, name)
	if !pathTaken(first) {
		return first
	}
	for suffix := 2; suffix <= 99; suffix++ {
		candidate := worktreePath(root, fmt.Sprintf("%s-%d", name, suffix))
		if !pathTaken(candidate) {
			return candidate
		}
	}
	return first
}

func pathTaken(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}

// dockEmpty is the face's shared empty-state block.
func (a *App) dockEmpty(c *ui.Context, title, detail string) {
	p := a.palette
	ui.Column(c).Padding(6).Gap(4).Children(func() {
		ui.Text(c, title).FontSize(11).TextColor(p.Muted)
		if detail != "" {
			ui.Text(c, detail).FontSize(10).TextColor(p.Faint)
		}
	})
}
