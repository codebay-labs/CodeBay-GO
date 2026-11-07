package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// branchPanel is one project's branch table, read off the main thread so a
// frame never waits on git.
type branchPanel struct {
	loading  bool
	loaded   bool
	branches []gitread.Branch
	err      string
}

// ensureBranches returns the cached table, starting its one read when cold.
func (a *App) ensureBranches(project projects.Project, root string) *branchPanel {
	st := a.dockSt()
	if st.branches == nil {
		st.branches = map[string]*branchPanel{}
	}
	panel, ok := st.branches[project.ID]
	if !ok {
		panel = &branchPanel{}
		st.branches[project.ID] = panel
	}
	if panel.loading || panel.loaded || root == "" {
		return panel
	}
	panel.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		result := &branchPanel{loaded: true}
		reader, err := gitread.New()
		if err != nil {
			result.err = err.Error()
		} else if list, err := reader.Branches(ctx, root, "HEAD"); err == nil {
			result.branches = list
		} else if list, retry := reader.Branches(ctx, root, ""); retry == nil {
			// A repository with no commit yet has no HEAD to measure "merged" on.
			result.branches = list
		} else {
			result.err = err.Error()
		}
		a.post(func() {
			// A write may have dropped this entry while the read ran; its answer
			// is for a table that no longer exists.
			if current, ok := a.dockSt().branches[project.ID]; ok && current == panel {
				a.dockSt().branches[project.ID] = result
			}
		})
	}()
	return panel
}

// branchesFace is dock face 4: every local branch, with the one checked out
// here marked.
func (a *App) branchesFace(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	panel := a.ensureBranches(project, data.root)
	locals := localBranches(panel.branches)
	a.dockHeader(c, t("分支", "Branches"), fmt.Sprintf(t("%d 个", "%d"), len(locals)))
	ui.Scroll(c).Grow(1).Gap(1).Children(func() {
		switch {
		case data.loading || (data.root != "" && panel.loading):
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
		case data.root == "":
			a.dockEmpty(c, t("不是 git 仓库。", "Not a git repository."), t("分支和检出需要这个目录在 git 仓库里。", "Branches and checkouts need this directory to be a git repository."))
		case panel.err != "":
			ui.Text(c, t("读取分支失败。", "Could not read the branches.")).FontSize(11).TextColor(p.Red).Padding(6)
			ui.Text(c, panel.err).FontSize(9).TextColor(p.Faint).MaxLines(3).Padding(0, 6)
		case len(locals) == 0:
			a.dockEmpty(c, t("还没有分支。", "No branches yet."), t("新建分支会从当前 HEAD 开始。", "A new branch starts at the current HEAD."))
		default:
			for _, branch := range locals {
				a.branchRow(c, project, branch, data)
			}
		}
	})
	a.dockStatusLine(c)
	ui.Row(c).Gap(4).Children(func() {
		disabled := data.root == ""
		if ui.Button(c, t("新建分支", "New Branch")).FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
			a.dockSt().branchName = ""
			a.dockSt().branchOpen = true
		}
		if ui.Button(c, t("快进 main", "Fast-forward main")).FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
			a.fastForwardMain(project)
		}
		if ui.Button(c, "Fetch").FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
			a.fetchBranches(project)
		}
	})
}

func (a *App) branchRow(c *ui.Context, project projects.Project, branch gitread.Branch, data *panelData) {
	p := a.palette
	current := branch.Name == data.branch
	row := ui.Row(c).Key("br:"+project.ID+":"+branch.Name).Height(dockRowHeight-4).
		Padding(0, 6).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
	switch {
	case current:
		row.Background(p.Selection)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		dot := ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Faint)
		if current {
			dot.Background(p.Green)
		}
		ui.Text(c, branch.Name).FontSize(12).TextColor(p.Ink).Grow(1).Ellipsis("…")
		if !current && (branch.Ahead > 0 || branch.Behind > 0) {
			a.branchDrift(c, branch)
		} else if meta := branchMeta(branch, current); meta != "" {
			ui.Text(c, meta).FontSize(9).TextColor(branchMetaColor(p, branch, current))
		}
	})
	if row.Clicked() {
		a.checkoutBranch(project, branch)
	}
	row.PopoverMenu(func(m *ui.Menu) {
		if m.Item(t("重命名…", "Rename…")).Chosen() {
			st := a.dockSt()
			st.renameFrom, st.renameDraft, st.renameOpen = branch.Name, branch.Name, true
		}
		item := m.Item(t("删除…", "Delete…"))
		if current || branch.CheckedOutAt != "" {
			item.Disabled(true)
		}
		if item.Chosen() {
			a.askDeleteBranch(project, branch)
		}
	})
}

// localBranches drops the remote-tracking rows: only a local branch can be
// checked out here.
func localBranches(list []gitread.Branch) []gitread.Branch {
	locals := make([]gitread.Branch, 0, len(list))
	for _, branch := range list {
		if !branch.Remote {
			locals = append(locals, branch)
		}
	}
	return locals
}

// branchMeta is a row's trailing fact, one thing at a time: where it is checked
// out, how far it drifted, or whether its work already landed.
func branchMeta(branch gitread.Branch, current bool) string {
	switch {
	case current:
		return t("当前", "Current")
	case branch.UpstreamGone:
		return t("上游已删除", "Upstream gone")
	case branch.CheckedOutAt != "":
		return t("已检出", "Checked out")
	case branch.MergedIntoTarget:
		return t("已合并", "Merged")
	}
	return ""
}

func branchMetaColor(p Palette, branch gitread.Branch, current bool) ui.Color {
	switch {
	case current:
		return p.Green
	case branch.UpstreamGone:
		return p.Amber
	}
	return p.Faint
}

// checkoutBranch switches the project's checkout to branch.
func (a *App) checkoutBranch(project projects.Project, branch gitread.Branch) {
	data := a.panelsFor(project.ID)
	if branch.Name == data.branch {
		a.dockFinish(t("已经在这个分支上。", "Already on this branch."), false)
		return
	}
	if branch.CheckedOutAt != "" {
		a.dockFinish(fmt.Sprintf(t("「%s」已在 %s 检出。", "“%s” is already checked out at %s."), branch.Name, shorten(branch.CheckedOutAt)), true)
		return
	}
	root := data.root
	if root == "" {
		a.dockFinish(t("检出失败：不是 git 仓库。", "Checkout failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("检出失败", "Checkout failed"), t("已检出 ", "Checked out ")+branch.Name+t("。", "."), project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			return writer.Checkout(ctx, root, branch.Name, nil)
		}, nil)
}

// newBranchDialog asks for a branch name; git creates it at HEAD, not checked out.
func (a *App) newBranchDialog(c *ui.Context) {
	st := a.dockSt()
	if !st.branchOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.branchOpen = false
		return
	}
	root := a.panelsFor(project.ID).root
	p := a.palette
	ui.Modal(c, &st.branchOpen, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, t("新建分支", "New Branch")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("从当前 HEAD 创建，不切换检出。", "Created at the current HEAD, without checking it out.")).FontSize(10).TextColor(p.Faint)
			ui.TextInput(c, &st.branchName).AutoFocus().Placeholder("feat/login").FillWidth()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.branchOpen = false
				}
				name := strings.TrimSpace(st.branchName)
				create := ui.PrimaryButton(c, t("创建", "Create")).Disabled(name == "" || root == "")
				if create.Clicked() && name != "" && root != "" {
					st.branchOpen = false
					a.createBranch(project, name)
				}
			})
		})
	})
}

func (a *App) createBranch(project projects.Project, name string) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish(t("新建分支失败：不是 git 仓库。", "Could not create the branch: not a git repository."), true)
		return
	}
	a.dockWrite(t("新建分支失败", "Could not create the branch"), t("已新建分支 ", "Created ")+name+t("（未检出）。", " (not checked out)."), project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			return writer.CreateBranch(ctx, root, name, "")
		}, nil)
}

// renameBranchDialog asks for a new name; git moves whichever checkout holds
// the branch with it.
func (a *App) renameBranchDialog(c *ui.Context) {
	st := a.dockSt()
	if !st.renameOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.renameOpen = false
		return
	}
	root := a.panelsFor(project.ID).root
	p := a.palette
	ui.Modal(c, &st.renameOpen, func() {
		ui.Column(c).Width(380).Gap(10).Children(func() {
			ui.Text(c, t("重命名分支", "Rename Branch")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, "「"+st.renameFrom+"」").FontSize(11).TextColor(p.Muted).Ellipsis("…")
			input := ui.TextInput(c, &st.renameDraft).AutoFocus().FillWidth()
			submitted := input.Submitted()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.renameOpen = false
				}
				name := strings.TrimSpace(st.renameDraft)
				rename := ui.PrimaryButton(c, t("重命名", "Rename")).
					Disabled(name == "" || name == st.renameFrom || root == "")
				if (rename.Clicked() || submitted) && name != "" && name != st.renameFrom && root != "" {
					from := st.renameFrom
					st.renameOpen = false
					a.renameBranch(project, from, name)
				}
			})
		})
	})
}

func (a *App) renameBranch(project projects.Project, from, to string) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish(t("重命名失败：不是 git 仓库。", "Rename failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("重命名失败", "Rename failed"), t("已重命名为 ", "Renamed to ")+to+t("。", "."), project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			return writer.RenameBranch(ctx, root, from, to)
		}, nil)
}

// askDeleteBranch plans the deletion and asks for confirmation. An unmerged
// branch is planned again with force, and the confirmation says so.
func (a *App) askDeleteBranch(project projects.Project, branch gitread.Branch) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish(t("删除分支失败：不是 git 仓库。", "Could not delete the branch: not a git repository."), true)
		return
	}
	if branch.CheckedOutAt != "" {
		a.dockFinish(t("删除分支失败：它已被检出，git 不允许删除。", "Could not delete the branch: it is checked out, and git refuses."), true)
		return
	}
	if !a.dockBegin(t("正在准备删除…", "Preparing the delete…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		var plan gitwrite.Plan
		forced := false
		if err == nil {
			plan, err = writer.PlanDeleteBranch(ctx, root, branch.Name, false)
			if errors.Is(err, gitwrite.ErrBranchNotMerged) {
				plan, err = writer.PlanDeleteBranch(ctx, root, branch.Name, true)
				forced = err == nil
			}
		}
		if err != nil {
			a.post(func() {
				a.dockFinish(t("删除分支失败：", "Could not delete the branch: ")+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		confirm := dockConfirm{
			open:    true,
			title:   t("删除分支？", "Delete the branch?"),
			action:  t("确认删除", "Delete"),
			details: branchImpactLines(branch, forced),
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    t("已删除分支。", "Branch deleted."),
			failure: t("删除分支失败", "Could not delete the branch"),
		}
		if forced {
			confirm.warning = t("这个分支的提交还没有全部进入当前分支；强制删除后分支名不再指向它们。", "This branch has commits that are not in the current branch; once force-deleted, the branch name no longer points at them.")
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = t("等待确认。", "Waiting for confirmation."), false
		})
	}()
}

// branchImpactLines is what a deletion says it would lose.
func branchImpactLines(branch gitread.Branch, forced bool) []string {
	lines := []string{t("分支：", "Branch: ") + branch.Name}
	if forced {
		lines = append(lines, t("提交还没有全部进入当前分支。", "Not every commit is in the current branch yet."))
	} else {
		lines = append(lines, t("提交已全部进入当前分支。", "Every commit is already in the current branch."))
	}
	if subject := strings.TrimSpace(branch.Subject); subject != "" {
		lines = append(lines, t("最新提交：", "Latest commit: ")+subject)
	}
	return lines
}

// fastForwardMain merges origin/main into the current checkout, refusing
// anything that would need a merge commit.
func (a *App) fastForwardMain(project projects.Project) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish(t("快进失败：不是 git 仓库。", "Fast-forward failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("快进失败", "Fast-forward failed"), t("快进完成。", "Fast-forwarded."), project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			_, err := writer.MergeFastForward(ctx, root, "origin/main")
			return err
		}, nil)
}

func (a *App) fetchBranches(project projects.Project) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish(t("Fetch 失败：不是 git 仓库。", "Fetch failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("Fetch 失败", "Fetch failed"), t("Fetch 完成。", "Fetched."), project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			return writer.FetchAll(ctx, root)
		}, nil)
}

// branchesDialog is the branch panel as a sheet, opened from a checkout's menu,
// which is how the Swift app reaches it.
func (a *App) branchesDialog(c *ui.Context) {
	st := a.dockSt()
	if !st.branchesOpen {
		return
	}
	p := a.palette
	ui.Modal(c, &st.branchesOpen, func() {
		dialog := ui.Column(c).Width(branchDialogWidth).Height(branchDialogHeight).
			Padding(16).Gap(10).Radius(panelRadius).Background(p.Surface).Border(1, p.Hairline)
		dialog.Children(func() {
			project, ok := a.project(a.activeProject)
			if !ok {
				ui.Text(c, t("先添加一个项目。", "Add a project first.")).FontSize(12).TextColor(p.Muted)
				return
			}
			a.ensurePanels(project)
			data := a.panelsFor(project.ID)
			panel := a.ensureBranches(project, data.root)
			locals := localBranches(panel.branches)
			ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, t("分支", "Branches")).FontSize(14).Bold().TextColor(p.Ink).Grow(1)
				ui.Text(c, fmt.Sprintf(t("%d 个", "%d"), len(locals))).FontSize(11).TextColor(p.Faint)
			})
			ui.Scroll(c).Grow(1).Gap(1).Children(func() {
				switch {
				case data.loading || (data.root != "" && panel.loading):
					ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
				case data.root == "":
					a.dockEmpty(c, t("不是 git 仓库。", "Not a git repository."),
						t("分支和检出需要这个目录在 git 仓库里。", "Branches and checkouts need this directory to be a git repository."))
				case panel.err != "":
					ui.Text(c, t("读取分支失败。", "Could not read the branches.")).FontSize(11).TextColor(p.Red).Padding(6)
				case len(locals) == 0:
					a.dockEmpty(c, t("还没有分支。", "No branches yet."), t("新建分支会从当前 HEAD 开始。", "A new branch starts at the current HEAD."))
				default:
					for _, branch := range locals {
						a.branchRow(c, project, branch, data)
					}
				}
			})
			ui.Row(c).Gap(4).Children(func() {
				disabled := data.root == ""
				if ui.Button(c, t("新建分支", "New Branch")).FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
					st.branchName = ""
					st.branchOpen = true
				}
				if ui.Button(c, t("快进 main", "Fast-forward main")).FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
					a.fastForwardMain(project)
				}
				if ui.Button(c, "Fetch").FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
					a.fetchBranches(project)
				}
				if ui.Button(c, t("关闭", "Close")).FontSize(10).Clicked() {
					st.branchesOpen = false
				}
			})
		})
	})
}

const (
	branchDialogWidth  float32 = 520
	branchDialogHeight float32 = 460
)

// branchDrift draws how far a branch drifted from its upstream: the arrows are
// glyphs the app owns, not characters a font might draw differently.
func (a *App) branchDrift(c *ui.Context, branch gitread.Branch) {
	p := a.palette
	colour := branchMetaColor(p, branch, false)
	ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
		if branch.Ahead > 0 {
			if svg := Chrome("arrow-up"); svg != nil {
				ui.Icon(c, svg).Size(9, 9).TextColor(colour)
			}
			ui.Text(c, fmt.Sprintf("%d", branch.Ahead)).FontSize(9).TextColor(colour)
		}
		if branch.Behind > 0 {
			if svg := Chrome("arrow-down"); svg != nil {
				ui.Icon(c, svg).Size(9, 9).TextColor(colour)
			}
			ui.Text(c, fmt.Sprintf("%d", branch.Behind)).FontSize(9).TextColor(colour)
		}
	})
}
