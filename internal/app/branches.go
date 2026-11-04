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
	a.dockHeader(c, "分支", fmt.Sprintf("%d 个", len(locals)))
	ui.Scroll(c).Grow(1).Gap(1).Children(func() {
		switch {
		case data.loading || (data.root != "" && panel.loading):
			ui.Text(c, "读取中…").FontSize(11).TextColor(p.Faint).Padding(6)
		case data.root == "":
			a.dockEmpty(c, "不是 git 仓库。", "分支和检出需要这个目录在 git 仓库里。")
		case panel.err != "":
			ui.Text(c, "读取分支失败。").FontSize(11).TextColor(p.Red).Padding(6)
			ui.Text(c, panel.err).FontSize(9).TextColor(p.Faint).MaxLines(3).Padding(0, 6)
		case len(locals) == 0:
			a.dockEmpty(c, "还没有分支。", "新建分支会从当前 HEAD 开始。")
		default:
			for _, branch := range locals {
				a.branchRow(c, project, branch, data)
			}
		}
	})
	a.dockStatusLine(c)
	ui.Row(c).Gap(4).Children(func() {
		disabled := data.root == ""
		if ui.Button(c, "新建分支").FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
			a.dockSt().branchName = ""
			a.dockSt().branchOpen = true
		}
		if ui.Button(c, "快进 main").FontSize(10).Grow(1).MinWidth(0).Disabled(disabled).Clicked() {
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
		if meta := branchMeta(branch, current); meta != "" {
			ui.Text(c, meta).FontSize(9).TextColor(branchMetaColor(p, branch, current))
		}
	})
	if row.Clicked() {
		a.checkoutBranch(project, branch)
	}
	row.PopoverMenu(func(m *ui.Menu) {
		if m.Item("重命名…").Chosen() {
			st := a.dockSt()
			st.renameFrom, st.renameDraft, st.renameOpen = branch.Name, branch.Name, true
		}
		item := m.Item("删除…")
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
		return "当前"
	case branch.UpstreamGone:
		return "上游已删除"
	case branch.Ahead > 0 || branch.Behind > 0:
		return driftOf(branch)
	case branch.CheckedOutAt != "":
		return "已检出"
	case branch.MergedIntoTarget:
		return "已合并"
	}
	return ""
}

func driftOf(branch gitread.Branch) string {
	var b strings.Builder
	if branch.Ahead > 0 {
		fmt.Fprintf(&b, "↑%d", branch.Ahead)
	}
	if branch.Behind > 0 {
		fmt.Fprintf(&b, "↓%d", branch.Behind)
	}
	return b.String()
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
		a.dockFinish("已经在这个分支上。", false)
		return
	}
	if branch.CheckedOutAt != "" {
		a.dockFinish(fmt.Sprintf("「%s」已在 %s 检出。", branch.Name, shorten(branch.CheckedOutAt)), true)
		return
	}
	root := data.root
	if root == "" {
		a.dockFinish("检出失败：不是 git 仓库。", true)
		return
	}
	a.dockWrite("检出失败", "已检出 "+branch.Name+"。", project,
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
			ui.Text(c, "新建分支").FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, "从当前 HEAD 创建，不切换检出。").FontSize(10).TextColor(p.Faint)
			ui.TextInput(c, &st.branchName).AutoFocus().Placeholder("feat/login").FillWidth()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					st.branchOpen = false
				}
				name := strings.TrimSpace(st.branchName)
				create := ui.PrimaryButton(c, "创建").Disabled(name == "" || root == "")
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
		a.dockFinish("新建分支失败：不是 git 仓库。", true)
		return
	}
	a.dockWrite("新建分支失败", "已新建分支 "+name+"（未检出）。", project,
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
			ui.Text(c, "重命名分支").FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, "「"+st.renameFrom+"」").FontSize(11).TextColor(p.Muted).Ellipsis("…")
			input := ui.TextInput(c, &st.renameDraft).AutoFocus().FillWidth()
			submitted := input.Submitted()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					st.renameOpen = false
				}
				name := strings.TrimSpace(st.renameDraft)
				rename := ui.PrimaryButton(c, "重命名").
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
		a.dockFinish("重命名失败：不是 git 仓库。", true)
		return
	}
	a.dockWrite("重命名失败", "已重命名为 "+to+"。", project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			return writer.RenameBranch(ctx, root, from, to)
		}, nil)
}

// askDeleteBranch plans the deletion and asks for confirmation. An unmerged
// branch is planned again with force, and the confirmation says so.
func (a *App) askDeleteBranch(project projects.Project, branch gitread.Branch) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish("删除分支失败：不是 git 仓库。", true)
		return
	}
	if branch.CheckedOutAt != "" {
		a.dockFinish("删除分支失败：它已被检出，git 不允许删除。", true)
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
			plan, err = writer.PlanDeleteBranch(ctx, root, branch.Name, false)
			if errors.Is(err, gitwrite.ErrBranchNotMerged) {
				plan, err = writer.PlanDeleteBranch(ctx, root, branch.Name, true)
				forced = err == nil
			}
		}
		if err != nil {
			a.post(func() {
				a.dockFinish("删除分支失败："+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		confirm := dockConfirm{
			open:    true,
			title:   "删除分支？",
			action:  "确认删除",
			details: branchImpactLines(branch, forced),
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    "已删除分支。",
			failure: "删除分支失败",
		}
		if forced {
			confirm.warning = "这个分支的提交还没有全部进入当前分支；强制删除后分支名不再指向它们。"
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = "等待确认。", false
		})
	}()
}

// branchImpactLines is what a deletion says it would lose.
func branchImpactLines(branch gitread.Branch, forced bool) []string {
	lines := []string{"分支：" + branch.Name}
	if forced {
		lines = append(lines, "提交还没有全部进入当前分支。")
	} else {
		lines = append(lines, "提交已全部进入当前分支。")
	}
	if subject := strings.TrimSpace(branch.Subject); subject != "" {
		lines = append(lines, "最新提交："+subject)
	}
	return lines
}

// fastForwardMain merges origin/main into the current checkout, refusing
// anything that would need a merge commit.
func (a *App) fastForwardMain(project projects.Project) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish("快进失败：不是 git 仓库。", true)
		return
	}
	a.dockWrite("快进失败", "快进完成。", project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			_, err := writer.MergeFastForward(ctx, root, "origin/main")
			return err
		}, nil)
}

func (a *App) fetchBranches(project projects.Project) {
	root := a.panelsFor(project.ID).root
	if root == "" {
		a.dockFinish("Fetch 失败：不是 git 仓库。", true)
		return
	}
	a.dockWrite("Fetch 失败", "Fetch 完成。", project,
		func(ctx context.Context, writer *gitwrite.Writer) error {
			return writer.FetchAll(ctx, root)
		}, nil)
}
