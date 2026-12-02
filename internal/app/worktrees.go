package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
		ui.Text(c, project.Name).FontSize(13).TextColor(p.Muted).Grow(1)
		if st.busy {
			ui.Text(c, t("执行中…", "Working…")).FontSize(10).TextColor(p.Faint)
		}
		a.iconButton(c, "plus", t("新建工作树", "New Worktree"), func() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		}).MinWidth(0)
	})
	ui.Text(c, t("工作区", "Workspace")).FontSize(10).LetterSpacing(0.4).TextColor(p.Faint).Padding(8, 6, 4, 6)
	ui.Scroll(c).Grow(1).Gap(1).Children(func() {
		switch {
		case data.loading:
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
		case data.root == "" && len(data.repos) == 0:
			a.dockEmpty(c, t("不是 git 仓库。", "Not a git repository."),
				t("工作树和分支需要这个目录在 git 仓库里。",
					"Worktrees and branches need this folder to be a git repository."))
		default:
			a.worktreeRows(c, project, data)
		}
	})
	a.dockStatusLine(c)
	if data.root != "" {
		a.addButton(c, t("新建工作树", "New Worktree"), 24, true, func() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		})
	}
	// A group needs sub-projects, not a repository of its own: the folder is a
	// scope, and every member is checked out inside it.
	if len(a.worktreeGroupChildren(project)) > 0 {
		if ui.Button(c, t("新建工作树组…", "New Worktree Group…")).FontSize(11).FillWidth().Clicked() {
			a.openWorktreeGroupDialog(project)
		}
	}
	a.newWorktreeGroupDialog(c)
	a.removeWorktreeGroupDialog(c)
}

// worktreeRows draws the project directory, then the worktrees of the project,
// with the checkouts that share a group directory folded under one row.
func (a *App) worktreeRows(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	st := a.dockSt()
	branchAt := make(map[string]string, len(data.worktrees))
	for _, worktree := range data.worktrees {
		if worktree.Path != "" {
			branchAt[filepath.Clean(worktree.Path)] = worktree.Branch
		}
	}
	selected := filepath.Clean(a.activeWorkspace)
	if selected == "" || selected == "." {
		selected = filepath.Clean(project.Path)
	}
	root := filepath.Clean(project.Path)
	// The repository root is the main workspace row already; listing it again
	// would show the same checkout twice.
	repoRoot := filepath.Clean(data.root)

	// Group membership is the directory a checkout lives in, as the original
	// reads it: two or more checkouts under one directory are one group.
	grouped := map[string][]string{}
	singles := []string{}
	seen := map[string]bool{}
	for _, worktree := range data.worktrees {
		if worktree.Path == "" {
			continue
		}
		path := filepath.Clean(worktree.Path)
		if path == root || (repoRoot != "" && path == repoRoot) || seen[path] {
			continue
		}
		seen[path] = true
		if parent := filepath.Dir(path); parent != filepath.Dir(root) {
			grouped[parent] = append(grouped[parent], path)
		} else {
			singles = append(singles, path)
		}
	}
	for parent, paths := range grouped {
		if len(paths) < 2 {
			singles = append(singles, paths...)
			delete(grouped, parent)
		}
	}
	sort.Slice(singles, func(i, j int) bool { return singles[i] < singles[j] })

	// A group is one branch checked out in several repositories. Checkouts that
	// merely share a folder are flat rows, which is how the Swift app lists them.
	for parent, paths := range grouped {
		fold := len(paths) > 1 && branchAt[paths[0]] != ""
		for _, path := range paths {
			if branchAt[path] != branchAt[paths[0]] {
				fold = false
				break
			}
		}
		if fold {
			continue
		}
		singles = append(singles, paths...)
		delete(grouped, parent)
	}
	sort.Strings(singles)

	parents := make([]string, 0, len(grouped))
	for parent := range grouped {
		parents = append(parents, parent)
	}
	sort.Strings(parents)

	a.worktreeRow(c, project, root, branchAt[root], selected, true)
	for _, path := range singles {
		a.worktreeRow(c, project, path, branchAt[path], selected, false)
	}
	for _, parent := range parents {
		paths := grouped[parent]
		sort.Strings(paths)
		name := filepath.Base(parent)
		opened := st.worktreeGroups[parent]
		row := ui.Row(c).Key("wtg:"+parent).Height(dockRowHeight).Padding(0, 6).Gap(6).
			Radius(rowRadius).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			arrow := "chevron-right"
			if opened {
				arrow = "chevron-down"
			}
			if svg := Chrome(arrow); svg != nil {
				ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
			}
			if svg := Chrome("stack"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
			}
			ui.Text(c, name).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			ui.Text(c, fmt.Sprintf(t("%d 个仓库", "%d repositories"), len(paths))).FontSize(10).TextColor(p.Faint)
		})
		if row.Clicked() {
			if st.worktreeGroups == nil {
				st.worktreeGroups = map[string]bool{}
			}
			st.worktreeGroups[parent] = !opened
		}
		row.PopoverMenu(func(m *ui.Menu) {
			if m.Item(t("移除工作树组…", "Remove Worktree Group…")).Chosen() {
				a.askRemoveWorktreeGroup(project, parent, paths)
			}
		})
		if opened {
			for _, path := range paths {
				a.worktreeRow(c, project, path, branchAt[path], selected, false)
			}
		}
	}
}

// worktreeRow is one checkout: its folder, name, branch and whether the session
// would start there.
func (a *App) worktreeRow(c *ui.Context, project projects.Project, path, branch, selected string, isMain bool) {
	p := a.palette
	current := path == selected
	row := ui.Row(c).Key("wt:"+path).Height(dockRowHeight).Padding(0, 6).Gap(6).
		Radius(rowRadius).AlignItems(ui.Center)
	switch {
	case current:
		row.Background(p.SelectedRow)
	case row.Hovered():
		row.Background(p.Hover)
	}
	name := filepath.Base(path)
	row.Children(func() {
		if isMain {
			if svg := Chrome("folder"); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(p.Muted)
			}
			ui.Text(c, t("主工作区", "Main Workspace")).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1)
			return
		}
		// A checkout reads as its branch first, then the folder that holds it.
		if branch != "" {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
			}
			ui.Text(c, branch).FontSize(12).TextColor(p.Ink).MaxLines(1)
		}
		ui.Text(c, name).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
	})
	if row.Clicked() {
		a.activeWorkspace = path
	}
	if !isMain {
		row.PopoverMenu(func(m *ui.Menu) {
			if m.Item(t("删除工作树…", "Delete Worktree…")).Chosen() {
				a.askRemoveWorktree(project, path)
			}
			if m.Item(t("分支…", "Branches…")).Chosen() {
				a.dockSt().branchesOpen = true
			}
		})
	}
}

// gitWorkspaceHeader is the Git rail's workspace block: the checkout in front
// as a plain title (folder, name, more actions), its two actions as light
// buttons, and the branch it is on with its change count. No plate behind the
// title -- it is a heading, not a selected row. Other checkouts list below only
// when there is more than one, so a lone main workspace stays quiet.
func (a *App) gitWorkspaceHeader(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	st := a.dockSt()
	selected := filepath.Clean(a.activeWorkspace)
	if selected == "" || selected == "." {
		selected = filepath.Clean(project.Path)
	}
	isMain := selected == filepath.Clean(project.Path)
	branch := data.branch
	for _, worktree := range data.worktrees {
		if worktree.Path != "" && filepath.Clean(worktree.Path) == selected {
			branch = worktree.Branch
		}
	}
	name := t("主工作区", "Main Workspace")
	if !isMain {
		name = filepath.Base(selected)
	}
	changes := 0
	if a.workbench != nil {
		for _, repo := range a.workbench.repos {
			if filepath.Clean(repo.project.Path) == selected {
				changes = len(repo.changes)
			}
		}
	}
	pill := ""
	if changes > 0 {
		pill = fmt.Sprintf(t("%d 变更", "%d changes"), changes)
	}
	a.railTitleRow(c, t("Git 工作台", "Git workbench"), pill, p.Amber, func() {
		a.headerButton(c, "folder-plus", t("新建工作树", "New Worktree"), false, func() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		})
		a.headerButton(c, "refresh", t("刷新", "Refresh"), false, a.refreshWorkbench)
		if !isMain {
			more := a.headerButton(c, "ellipsis", t("工作区操作", "Workspace actions"), false, nil)
			more.PopoverMenu(func(m *ui.Menu) {
				if m.Item(t("删除工作树…", "Delete Worktree…")).Chosen() {
					a.askRemoveWorktree(project, selected)
				}
				if m.Item(t("分支…", "Branches…")).Chosen() {
					st.branchesOpen = true
				}
			})
		}
	})
	a.railSearchWell(c, t("搜索变更文件…", "Search changed files…"), &a.gitSearch, nil, func() {
		ui.Text(c, "HEAD").Font(homeMonoFont).FontSize(10).TextColor(p.Green)
	})
	ui.Row(c).Padding(2, railGutter).Children(func() {
		// Tier 3: the checkout in front as a neutral capsule -- workspace name,
		// then the branch in mono -- the change count already rides the pill above.
		ui.Row(c).Height(24).FillWidth().MinWidth(0).Padding(0, 8).Gap(6).Radius(6).AlignItems(ui.Center).
			Background(p.Chip).Children(func() {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(p.Green)
			ui.Text(c, name).FontSize(11).TextColor(p.Muted).Shrink(0).MaxLines(1)
			ui.Text(c, "·").FontSize(11).TextColor(p.Faint)
			if branch != "" {
				ui.Text(c, branch).Font(homeMonoFont).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			} else {
				ui.Text(c, t("无分支", "No branch")).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(1)
			}
		})
	})
	// Workspace first, then the checkout under it: the repo picker sits right
	// below the workspace capsule, in the same capsule language.
	if a.workbench != nil && len(a.workbench.repos) > 0 {
		onlySelf := len(a.workbench.repos) == 1 &&
			filepath.Clean(a.workbench.repos[0].project.Path) == filepath.Clean(project.Path)
		if !onlySelf {
			a.wbRepoPicker(c)
		}
	}
	if len(data.worktrees) > 1 {
		ui.Scroll(c).MaxHeight(88).Shrink(0).Padding(2, 4).Children(func() {
			a.worktreeRows(c, project, data)
		})
	}
}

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
			ui.Text(c, t("新建工作树", "New Worktree")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Field(c, t("名称", "Name"), func() {
				ui.TextInput(c, &st.worktreeName).AutoFocus().Placeholder("feat-login")
			})
			ui.Field(c, t("分支名", "Branch name"), func() {
				ui.TextInput(c, &st.worktreeBranch).Placeholder("feat/login")
			})
			switch {
			case root == "":
				ui.Text(c, t("先把这个项目放进 git 仓库。",
					"Put this project inside a git repository first.")).FontSize(11).TextColor(p.Amber)
			case strings.TrimSpace(st.worktreeName) != "":
				ui.Text(c, availableWorktreePath(root, strings.TrimSpace(st.worktreeName))).
					FontSize(10).TextColor(p.Faint).Ellipsis("…")
			default:
				ui.Text(c, t("工作树会放在仓库旁边的 .worktrees 目录。",
					"Worktrees go in the .worktrees folder beside the repository.")).FontSize(10).TextColor(p.Faint)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.worktreeOpen = false
				}
				name := strings.TrimSpace(st.worktreeName)
				branch := strings.TrimSpace(st.worktreeBranch)
				create := ui.PrimaryButton(c, t("创建工作树", "Create Worktree")).
					Disabled(name == "" || branch == "" || root == "")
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
		a.dockFinish(t("新建工作树失败：不是 git 仓库。",
			"Could not create the worktree: not a git repository."), true)
		return
	}
	path := availableWorktreePath(root, name)
	a.dockWrite(t("新建工作树失败", "Could not create the worktree"),
		fmt.Sprintf(t("已新建工作树 %s。", "Created worktree %s."), name), project,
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
		a.dockFinish(t("清理失败：不是 git 仓库。", "Could not prune: not a git repository."), true)
		return
	}
	a.dockWrite(t("清理失败", "Could not prune"),
		t("已清理失效的工作树记录。", "Pruned records of worktrees that are gone."), project,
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
		a.dockFinish(t("删除工作树失败：不是 git 仓库。",
			"Could not delete the worktree: not a git repository."), true)
		return
	}
	if !a.dockBegin(t("正在准备删除…", "Preparing the removal…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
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
				a.dockFinish(t("删除工作树失败：", "Could not delete the worktree: ")+dockWorktreeError(err), true)
				a.refreshDock(project)
			})
			return
		}
		confirm := dockConfirm{
			open:    true,
			title:   t("删除工作树？", "Delete the worktree?"),
			action:  t("确认删除", "Delete"),
			details: worktreeImpactLines(plan.Impact),
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    t("已删除工作树。", "Worktree deleted."),
			failure: t("删除工作树失败", "Could not delete the worktree"),
			after: func() {
				if filepath.Clean(a.activeWorkspace) == filepath.Clean(path) {
					a.activeWorkspace = project.Path
				}
			},
		}
		if forced {
			confirm.warning = t("工作树有未提交的改动，删除后这些文件无法恢复。",
				"The worktree has uncommitted changes; deleting it cannot be undone.")
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = t("等待确认。", "Waiting for confirmation."), false
		})
	}()
}

// worktreeImpactLines is what the removal confirmation says the plan found.
func worktreeImpactLines(impact gitwrite.Impact) []string {
	lines := []string{t("路径：", "Path: ") + shorten(impact.WorktreePath)}
	branch := impact.WorktreeBranch
	if branch == "" {
		branch = t("游离 HEAD", "detached HEAD")
	}
	lines = append(lines, t("分支：", "Branch: ")+branch)
	if impact.Total() > 0 {
		lines = append(lines, fmt.Sprintf(
			t("未提交：%d 个文件（已跟踪 %d，未跟踪 %d，冲突 %d）",
				"%d uncommitted files (tracked %d, untracked %d, conflicted %d)"),
			impact.Total(), impact.Tracked, impact.Untracked, impact.Conflicted))
	} else {
		lines = append(lines, t("没有未提交的改动。", "No uncommitted changes."))
	}
	if impact.RunningSessions > 0 {
		lines = append(lines, fmt.Sprintf(t("有 %d 个会话正在这里运行。",
			"%d sessions are running here."), impact.RunningSessions))
	}
	return lines
}

// dockWorktreeError keeps git's words unless this app has a plainer sentence.
func dockWorktreeError(err error) string {
	if errors.Is(err, gitwrite.ErrMainWorktree) {
		return t("主工作树不能删除。", "The main worktree cannot be removed.")
	}
	return err.Error()
}

// worktreeGroupChildren are the projects filed under folder: the repositories a
// group made there would hold.
func (a *App) worktreeGroupChildren(folder projects.Project) []projects.Project {
	path := filepath.Clean(folder.Path)
	var children []projects.Project
	for _, project := range a.projectList {
		if project.GroupPath == nil || strings.TrimSpace(*project.GroupPath) == "" {
			continue
		}
		if filepath.Clean(*project.GroupPath) == path {
			children = append(children, project)
		}
	}
	return children
}

// worktreeGroupRoot is where a group called name lives: one container per
// workspace folder, so two folders cannot collide on a branch name.
func worktreeGroupRoot(projectPath, name string) string {
	folder := filepath.Clean(projectPath)
	container := filepath.Join(filepath.Dir(folder), ".worktrees", filepath.Base(folder))
	return filepath.Join(container, strings.ReplaceAll(name, "/", "-"))
}

// groupMemberOptions names each member's checkout under the group root; two
// repositories can share a last component, so the second gets a suffix.
func groupMemberOptions(members []projects.Project) []gitwrite.GroupMember {
	taken := map[string]bool{}
	options := make([]gitwrite.GroupMember, 0, len(members))
	for _, member := range members {
		base := filepath.Base(filepath.Clean(member.Path))
		directory := base
		for suffix := 2; taken[directory]; suffix++ {
			directory = fmt.Sprintf("%s-%d", base, suffix)
		}
		taken[directory] = true
		options = append(options, gitwrite.GroupMember{
			RepositoryRoot: member.Path, Directory: directory,
		})
	}
	return options
}

// worktreeGroupMember is one repository offered in the new-group form.
type worktreeGroupMember struct {
	project projects.Project
	chosen  bool
}

// worktreeGroupForm is the form's state; only this face opens it, so it stays
// out of the dock's own struct.
type worktreeGroupForm struct {
	open      bool
	projectID string
	name      string
	start     string
	members   []worktreeGroupMember
}

var groupForm worktreeGroupForm

// openWorktreeGroupDialog offers every child repository, all ticked: a group is
// usually all of them, and leaving one out is the exception.
func (a *App) openWorktreeGroupDialog(project projects.Project) {
	children := a.worktreeGroupChildren(project)
	if len(children) == 0 {
		a.dockFinish(t("没有子项目，不能新建工作树组。",
			"This project has no sub-projects to put in a group."), true)
		return
	}
	groupForm = worktreeGroupForm{open: true, projectID: project.ID}
	groupForm.members = make([]worktreeGroupMember, 0, len(children))
	for _, child := range children {
		groupForm.members = append(groupForm.members, worktreeGroupMember{project: child, chosen: true})
	}
}

func (a *App) newWorktreeGroupDialog(c *ui.Context) {
	form := &groupForm
	if !form.open {
		return
	}
	project, ok := a.project(form.projectID)
	if !ok {
		groupForm = worktreeGroupForm{}
		return
	}
	p := a.palette
	ui.Modal(c, &form.open, func() {
		ui.Column(c).Width(420).Gap(10).Children(func() {
			ui.Text(c, t("新建工作树组", "New Worktree Group")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("一个需求横跨多个仓库：共用一条分支，各自检出放在同一个组目录里。",
				"One task across several repositories: one branch, each checkout under one shared folder.")).
				FontSize(10).TextColor(p.Faint).MaxLines(2)
			ui.Field(c, t("组名", "Group name"), func() {
				ui.TextInput(c, &form.name).AutoFocus().Placeholder("feat/login")
			})
			ui.Text(c, t("组名同时是分支名和组目录名。",
				"The name is both the branch and the group folder.")).FontSize(10).TextColor(p.Faint)
			name := strings.TrimSpace(form.name)
			if name != "" {
				ui.Text(c, shorten(worktreeGroupRoot(project.Path, name))).
					FontSize(10).TextColor(p.Faint).Ellipsis("…")
			}
			ui.Field(c, t("起点", "Start from"), func() {
				ui.TextInput(c, &form.start).Placeholder(t("留空 = 各仓库的 HEAD",
					"Empty = each repository's HEAD"))
			})
			ui.Text(c, t("成员仓库", "Repositories")).FontSize(10).TextColor(p.Muted)
			selected := 0
			for i := range form.members {
				if form.members[i].chosen {
					selected++
				}
				ui.Checkbox(c, &form.members[i].chosen, form.members[i].project.Name)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					form.open = false
				}
				create := ui.PrimaryButton(c, t("创建工作树组", "Create Group")).
					Disabled(name == "" || selected == 0)
				if create.Clicked() && name != "" && selected > 0 {
					members := make([]projects.Project, 0, selected)
					for _, member := range form.members {
						if member.chosen {
							members = append(members, member.project)
						}
					}
					start := strings.TrimSpace(form.start)
					form.open = false
					a.createWorktreeGroup(project, name, start, members)
				}
			})
		})
	})
	if !form.open {
		groupForm = worktreeGroupForm{}
	}
}

// createWorktreeGroup plans the whole group before anything is created, then
// hands the plan to the usual two-stage confirmation.
func (a *App) createWorktreeGroup(project projects.Project, name, startPoint string, members []projects.Project) {
	name = strings.TrimSpace(name)
	if name == "" || len(members) == 0 {
		return
	}
	root := worktreeGroupRoot(project.Path, name)
	options := gitwrite.GroupOptions{
		Root: root, Branch: name, StartPoint: strings.TrimSpace(startPoint),
		Members: groupMemberOptions(members),
	}
	if !a.dockBegin(t("正在准备工作树组…", "Preparing the worktree group…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var plan gitwrite.Plan
		if err == nil {
			plan, err = writer.PlanWorktreeGroup(ctx, options)
		}
		if err != nil {
			a.post(func() {
				a.dockFinish(t("新建工作树组失败：", "Could not create the worktree group: ")+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		confirm := dockConfirm{
			open:    true,
			title:   t("新建工作树组？", "Create the worktree group?"),
			action:  t("确认创建", "Create"),
			details: worktreeGroupImpactLines(plan.Impact, root, name),
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    t("已新建工作树组。", "Worktree group created."),
			failure: t("新建工作树组失败", "Could not create the worktree group"),
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = t("等待确认。", "Waiting for confirmation."), false
		})
	}()
}

// worktreeGroupImpactLines is what a creation confirmation says the plan found.
func worktreeGroupImpactLines(impact gitwrite.Impact, root, branch string) []string {
	lines := []string{
		t("组目录：", "Group folder: ") + shorten(root),
		t("分支：", "Branch: ") + branch,
		fmt.Sprintf(t("仓库：%d 个", "Repositories: %d"), len(impact.Creates)),
	}
	for _, create := range impact.Creates {
		lines = append(lines, "· "+shorten(create))
	}
	return lines
}

// worktreeGroupRemoval is a planned group removal: one plan per member, which
// the single token a dockConfirm holds cannot carry.
type worktreeGroupRemoval struct {
	open    bool
	project projects.Project
	root    string
	details []string
	warning string
	plans   []gitwrite.Plan
	writer  *gitwrite.Writer
}

var groupRemoval worktreeGroupRemoval

// groupMemberRoot names the repository a checkout belongs to: git lists a
// repository's main worktree first, and a removal must name that one.
func groupMemberRoot(ctx context.Context, writer *gitwrite.Writer, fallback, path string) string {
	if _, err := os.Stat(path); err != nil {
		return fallback
	}
	table, err := writer.ListWorktrees(ctx, path)
	if err != nil || len(table) == 0 || table[0].Path == "" {
		return fallback
	}
	return table[0].Path
}

// askRemoveWorktreeGroup plans every member's removal and asks one confirmation
// for all of them. A dirty member is planned again with force and warned about.
func (a *App) askRemoveWorktreeGroup(project projects.Project, groupRoot string, paths []string) {
	if len(paths) == 0 {
		return
	}
	// A folder project has no repository of its own; each member names its own.
	fallback := a.panelsFor(project.ID).root
	if !a.dockBegin(t("正在准备移除…", "Preparing the removal…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		plans := make([]gitwrite.Plan, 0, len(paths))
		dirty := 0
		if err == nil {
			for _, path := range paths {
				repositoryRoot := groupMemberRoot(ctx, writer, fallback, path)
				plan, planErr := writer.PlanRemoveWorktree(ctx, repositoryRoot, path, false)
				if errors.Is(planErr, gitwrite.ErrDirtyWorktree) {
					plan, planErr = writer.PlanRemoveWorktree(ctx, repositoryRoot, path, true)
					if planErr == nil {
						dirty++
					}
				}
				if planErr != nil {
					err = planErr
					break
				}
				plans = append(plans, plan)
			}
		}
		if err != nil {
			a.post(func() {
				a.dockFinish(t("移除工作树组失败：",
					"Could not remove the worktree group: ")+dockWorktreeError(err), true)
				a.refreshDock(project)
			})
			return
		}
		warning := ""
		if dirty > 0 {
			warning = t(
				fmt.Sprintf("有 %d 个工作树含未提交的改动，移除后这些文件无法恢复。", dirty),
				fmt.Sprintf("%d worktree(s) have uncommitted changes; removing them cannot be undone.", dirty))
		}
		removal := worktreeGroupRemoval{
			open:    true,
			project: project,
			root:    groupRoot,
			details: worktreeGroupRemovalLines(groupRoot, plans),
			warning: warning,
			plans:   plans,
			writer:  writer,
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			groupRemoval = removal
			st.status, st.failed = t("等待确认。", "Waiting for confirmation."), false
		})
	}()
}

// worktreeGroupRemovalLines is what the removal confirmation says would go.
func worktreeGroupRemovalLines(groupRoot string, plans []gitwrite.Plan) []string {
	lines := []string{
		t("组目录：", "Group folder: ") + shorten(groupRoot),
		fmt.Sprintf(t("工作树：%d 个", "Worktrees: %d"), len(plans)),
	}
	for _, plan := range plans {
		branch := plan.Impact.WorktreeBranch
		if branch == "" {
			branch = t("游离 HEAD", "detached HEAD")
		}
		lines = append(lines, "· "+filepath.Base(plan.Impact.WorktreePath)+" · "+branch)
	}
	return lines
}

func (a *App) removeWorktreeGroupDialog(c *ui.Context) {
	if !groupRemoval.open {
		return
	}
	p := a.palette
	ui.Modal(c, &groupRemoval.open, func() {
		ui.Column(c).Width(420).Gap(10).Children(func() {
			ui.Text(c, t("移除工作树组？", "Remove the worktree group?")).
				FontSize(15).Bold().TextColor(p.Ink)
			ui.Column(c).Gap(2).Children(func() {
				for _, line := range groupRemoval.details {
					ui.Text(c, line).FontSize(11).TextColor(p.Muted).MaxLines(2)
				}
			})
			if groupRemoval.warning != "" {
				ui.Text(c, groupRemoval.warning).FontSize(11).TextColor(p.Amber).MaxLines(3)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					groupRemoval.open = false
				}
				if ui.Button(c, t("确认移除", "Remove")).Background(p.Red).
					TextColor(hex(0xFFFFFF)).Clicked() {
					a.applyWorktreeGroupRemoval()
				}
			})
		})
	})
	if !groupRemoval.open {
		groupRemoval = worktreeGroupRemoval{}
	}
}

// applyWorktreeGroupRemoval spends every member's plan, then removes the group
// root, which os.Remove takes only once it is empty.
func (a *App) applyWorktreeGroupRemoval() {
	pending := groupRemoval
	if pending.writer == nil || len(pending.plans) == 0 ||
		!a.dockBegin(t("正在移除工作树组…", "Removing the worktree group…")) {
		groupRemoval = worktreeGroupRemoval{}
		return
	}
	groupRemoval = worktreeGroupRemoval{}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var failure error
		for _, plan := range pending.plans {
			if _, err := pending.writer.Apply(ctx, plan.Token); err != nil {
				failure = err
				break
			}
		}
		if failure == nil && pending.root != "" {
			_ = os.Remove(pending.root)
		}
		a.post(func() {
			if failure != nil {
				a.dockFinish(t("移除工作树组失败：",
					"Could not remove the worktree group: ")+dockPlanError(failure), true)
			} else {
				a.forgetRemovedWorkspaces(pending)
				a.dockFinish(t("已移除工作树组。", "Worktree group removed."), false)
			}
			a.refreshDock(pending.project)
		})
	}()
}

// forgetRemovedWorkspaces moves the session scope back to the project when it
// pointed inside the group that just went.
func (a *App) forgetRemovedWorkspaces(removal worktreeGroupRemoval) {
	current := filepath.Clean(a.activeWorkspace)
	if current == filepath.Clean(removal.root) {
		a.activeWorkspace = removal.project.Path
		return
	}
	for _, plan := range removal.plans {
		path := plan.Impact.WorktreePath
		if path != "" && current == filepath.Clean(path) {
			a.activeWorkspace = removal.project.Path
			return
		}
	}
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
