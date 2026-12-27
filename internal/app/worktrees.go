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

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// worktreesFace is dock face 0: the project's own checkout and its worktrees.
func (a *App) worktreesFace(project projects.Project, data *panelData) {
	p := a.palette
	st := a.dockSt()
	isTop := st.headClose
	row := ui.Row().Style(s.Height(dockRowHeight), s.Align(s.Center), s.Gap(6))
	if isTop {
		row.DragWindow()
	}
	row.Children(func() {
		ui.Text(project.Name).Style(s.FontSize(13), s.TextColor(p.Muted), s.Grow(1))
		if st.busy {
			ui.Text(t("执行中…", "Working…")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
		}
		a.iconButton("plus", t("新建工作树", "New Worktree"), func() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		}).Style(s.MinWidth(0))
		if st.headClose {
			st.headClose = false
			a.dockCloseButton()
		}
	})
	ui.Text(t("工作区", "Workspace")).Style(s.FontSize(metaFont), s.LetterSpacing(0.4), s.TextColor(p.Faint), s.Padding(8, 6, 4, 6))
	ui.ScrollView().TrackScroll(a.scrollState("worktrees-face:"+project.ID)).Style(s.Grow(1), s.Gap(1)).Children(func() {
		switch {
		case data.loading:
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(6))
		case data.root == "" && len(data.repos) == 0:
			a.dockEmpty(t("不是 git 仓库。", "Not a git repository."),
				t("工作树和分支需要这个目录在 git 仓库里。",
					"Worktrees and branches need this folder to be a git repository."))
		default:
			a.worktreeRows(project, data)
		}
	})
	a.dockStatusLine()
	// A group needs sub-projects, not a repository of its own: the folder is a
	// scope, and every member is checked out inside it.
	if len(a.worktreeGroupChildren(project)) > 0 {
		ui.Button(t("新建工作树组…", "New Worktree Group…")).Style(s.FontSize(11), s.Width(s.Fill)).OnClick(func() {
			a.openWorktreeGroupDialog(project)
		})
	}
	a.newWorktreeGroupDialog()
	a.removeWorktreeGroupDialog()
}

// worktreeRows draws the project directory, then the worktrees of the project,
// with the checkouts that share a group directory folded under one row.
// worktreeGroupsKey fingerprints the expanded groups for the dock's render key.
func (a *App) worktreeGroupsKey() string {
	groups := a.dockSt().worktreeGroups
	if len(groups) == 0 {
		return ""
	}
	open := make([]string, 0, len(groups))
	for parent, expanded := range groups {
		if expanded {
			open = append(open, parent)
		}
	}
	sort.Strings(open)
	return strings.Join(open, "\x00")
}

func (a *App) worktreeRows(project projects.Project, data *panelData) {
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

	a.worktreeRow(project, root, branchAt[root], selected, true)
	for _, path := range singles {
		a.worktreeRow(project, path, branchAt[path], selected, false)
	}
	for _, parent := range parents {
		paths := grouped[parent]
		sort.Strings(paths)
		name := filepath.Base(parent)
		opened := st.worktreeGroups[parent]
		row := ui.Row().Key("wtg:"+parent).Style(s.Height(dockRowHeight), s.Padding(0, 6), s.Gap(6), s.Radius(rowRadius), s.Align(s.Center))
		row.Style(s.Hover(s.Background(p.Hover)))
		row.Children(func() {
			arrow := "chevron-right"
			if opened {
				arrow = "chevron-down"
			}
			if svg := Chrome(arrow); svg != nil {
				ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.Faint))
			}
			if svg := Chrome("stack"); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted))
			}
			ui.Text(name).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
			ui.Textf(t("%d 个仓库", "%d repositories"), len(paths)).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
		})
		row.OnClick(func() {
			if st.worktreeGroups == nil {
				st.worktreeGroups = map[string]bool{}
			}
			st.worktreeGroups[parent] = !opened
		})
		row.PopoverMenu(func(m *ui.Menu) {
			m.Item(t("移除工作树组…", "Remove Worktree Group…")).OnClick(func() {
				a.askRemoveWorktreeGroup(project, parent, paths)
			})
		})
		if opened {
			for _, path := range paths {
				a.worktreeRow(project, path, branchAt[path], selected, false)
			}
		}
	}
}

// worktreeRow is one checkout: its folder, name, branch and whether the session
// would start there.
func (a *App) worktreeRow(project projects.Project, path, branch, selected string, isMain bool) {
	p := a.palette
	current := path == selected
	row := ui.Row().Key("wt:"+path).Style(s.Height(dockRowHeight), s.Padding(0, 6), s.Gap(6), s.Radius(rowRadius), s.Align(s.Center))
	switch {
	case current:
		row.Style(s.Background(p.SelectedRow))
	default:
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	name := filepath.Base(path)
	row.Children(func() {
		if isMain {
			if svg := FileIcon(name, true, false, p.Dark); svg != nil {
				ui.Image(svg).Style(s.Width(14), s.Height(14))
			}
			ui.Text(t("主工作区", "Main Workspace")).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1))
			return
		}
		// A checkout reads as its branch first, then the folder that holds it.
		if branch != "" {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
			}
			ui.Text(branch).Style(s.FontSize(12), s.TextColor(p.Ink), s.MaxLines(1))
		}
		ui.Text(name).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
	})
	row.OnClick(func() {
		a.activeWorkspace = path
	})
	if !isMain {
		row.PopoverMenu(func(m *ui.Menu) {
			m.Item(t("删除工作树…", "Delete Worktree…")).OnClick(func() {
				a.askRemoveWorktree(project, path)
			})
			m.Item(t("分支…", "Branches…")).OnClick(func() {
				a.dockSt().branchesOpen = true
			})
		})
	}
}

// gitWorkspaceHeader is the Git rail's workspace block: the checkout in front
// as a plain title (folder, name, more actions), its two actions as light
// buttons, and the branch it is on with its change count. No plate behind the
// title -- it is a heading, not a selected row. Other checkouts list below only
// when there is more than one, so a lone main workspace stays quiet.
func (a *App) gitWorkspaceHeader(project projects.Project, data *panelData) {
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
	a.railTitleRow(t("Git 工作台", "Git workbench"), pill, p.Amber, func() {
		a.headerButton("folder-plus", t("新建工作树", "New Worktree"), false, func() {
			st.worktreeName, st.worktreeBranch = "", ""
			st.worktreeOpen = true
		})
		a.headerButton("refresh", t("刷新", "Refresh"), false, a.refreshWorkbench)
		if !isMain {
			more := a.headerButton("ellipsis", t("工作区操作", "Workspace actions"), false, nil)
			more.PopoverMenu(func(m *ui.Menu) {
				m.Item(t("删除工作树…", "Delete Worktree…")).OnClick(func() {
					a.askRemoveWorktree(project, selected)
				})
				m.Item(t("分支…", "Branches…")).OnClick(func() {
					st.branchesOpen = true
				})
			})
		}
	})
	a.railSearchWell(t("搜索变更文件…", "Search changed files…"), &a.gitSearch, nil, func() {
		ui.Text("HEAD").Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Green))
	})
	ui.Row().Style(s.Padding(2, railGutter)).Children(func() {
		// Tier 3: the checkout in front as a neutral capsule -- workspace name,
		// then the branch in mono -- the change count already rides the pill above.
		ui.Row().Style(s.Height(panelToolHeight), s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 8), s.Gap(6), s.Radius(panelRowRadius), s.Align(s.Center), s.Background(p.Chip)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(p.Green))
			ui.Text(name).Style(s.FontSize(11), s.TextColor(p.Muted), s.NoShrink(true), s.MaxLines(1))
			ui.Text("·").Style(s.FontSize(11), s.TextColor(p.Faint))
			if branch != "" {
				ui.Text(branch).Style(s.Font(homeMonoFont), s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
			} else {
				ui.Text(t("无分支", "No branch")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Grow(1), s.MaxLines(1))
			}
		})
	})
	// Workspace first, then the checkout under it: the repo picker sits right
	// below the workspace capsule, in the same capsule language.
	if a.workbench != nil && len(a.workbench.repos) > 0 {
		onlySelf := len(a.workbench.repos) == 1 &&
			filepath.Clean(a.workbench.repos[0].project.Path) == filepath.Clean(project.Path)
		if !onlySelf {
			a.wbRepoPicker()
		}
	}
	if len(data.worktrees) > 1 {
		ui.ScrollView().TrackScroll(a.scrollState("worktree-cards:"+project.ID)).Style(s.MaxHeight(132), s.NoShrink(true), s.Padding(4, 6)).Children(func() {
			a.worktreeRows(project, data)
		})
	}
}

func (a *App) newWorktreeDialog() {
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
	modalUI(&st.worktreeOpen, func() {
		panelForm(380).Children(func() {
			ui.Text(t("新建工作树", "New Worktree")).Style(panelTitle(p.Ink))
			draft := bindUI(&st.worktreeName)
			branchDraft := bindUI(&st.worktreeBranch)
			var nameInput, branchInput *ui.TextInputElement
			ui.Field(t("名称", "Name"), func() {
				nameInput = ui.TextInput(draft).Placeholder("feat-login")
				nameInput.AutoFocus()
			})
			ui.Field(t("分支名", "Branch name"), func() {
				branchInput = ui.TextInput(branchDraft).Placeholder("feat/login")
			})
			currentName := func() string { return strings.TrimSpace(draft.Get()) }
			currentBranch := func() string { return strings.TrimSpace(branchDraft.Get()) }
			if root == "" {
				ui.Text(t("先把这个项目放进 git 仓库。",
					"Put this project inside a git repository first.")).Style(s.FontSize(11), s.TextColor(p.Amber))
			} else {
				ui.DynamicOn(currentName, func(name string) {
					if name == "" {
						ui.Text(t("工作树会放在仓库旁边的 .worktrees 目录。",
							"Worktrees go in the .worktrees folder beside the repository.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
						return
					}
					ui.Text(availableWorktreePath(root, name)).
						Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Ellipsis("…"))
				})
			}
			submit := func() {
				name := currentName()
				branch := currentBranch()
				if name != "" && branch != "" && root != "" {
					st.worktreeOpen = false
					a.createWorktree(project, name, branch)
				}
			}
			if nameInput != nil {
				nameInput.OnSubmit(submit)
			}
			if branchInput != nil {
				branchInput.OnSubmit(submit)
			}
			panelActions().Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					st.worktreeOpen = false
				})
				create := panelPrimaryButton(t("创建工作树", "Create Worktree")).
					Disabled(func() bool { return currentName() == "" || currentBranch() == "" || root == "" })
				create.OnClick(submit)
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

func (a *App) newWorktreeGroupDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%s|%d", groupForm.open, groupForm.projectID, len(groupForm.members))
	}, func(string) { a.newWorktreeGroupDialogView() })
}

func (a *App) newWorktreeGroupDialogView() {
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
	modalUI(&form.open, func() {
		panelForm(420).Children(func() {
			ui.Text(t("新建工作树组", "New Worktree Group")).Style(panelTitle(p.Ink))
			ui.Text(t("一个需求横跨多个仓库：共用一条分支，各自检出放在同一个组目录里。",
				"One task across several repositories: one branch, each checkout under one shared folder.")).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(2))
			draft := bindUI(&form.name)
			startDraft := bindUI(&form.start)
			var nameInput, startInput *ui.TextInputElement
			ui.Field(t("组名", "Group name"), func() {
				nameInput = ui.TextInput(draft).Placeholder("feat/login")
				nameInput.AutoFocus()
			})
			ui.Text(t("组名同时是分支名和组目录名。",
				"The name is both the branch and the group folder.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			currentName := func() string { return strings.TrimSpace(draft.Get()) }

			ui.DynamicOn(currentName, func(name string) {
				if name == "" {
					return
				}
				ui.Text(shorten(worktreeGroupRoot(project.Path, name))).
					Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Ellipsis("…"))
			})
			ui.Field(t("起点", "Start from"), func() {
				startInput = ui.TextInput(startDraft).Placeholder(t("留空 = 各仓库的 HEAD",
					"Empty = each repository's HEAD"))
			})
			choices := make([]*ui.Signal[bool], len(form.members))
			for i := range form.members {
				choices[i] = bindUI(&form.members[i].chosen)
			}
			count := func() int {
				n := 0
				for _, choice := range choices {
					if choice.Get() {
						n++
					}
				}
				return n
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("仓库", "Repositories")).Style(s.FontSize(metaFont), s.TextColor(p.Muted))
				ui.Spacer()
				panelSelectActions(p, false, func() {
					for i := range form.members {
						form.members[i].chosen = true
						choices[i].Set(true)
					}
				}, func() {
					for i := range form.members {
						next := !choices[i].Get()
						form.members[i].chosen = next
						choices[i].Set(next)
					}
				})
			})
			panelDialogList(p, a.scrollState("worktree-group-create-members"), 220, 300, func() {
				for i := range form.members {
					ui.Checkbox(choices[i], form.members[i].project.Name)
				}
			})
			submit := func() {
				name := currentName()
				selected := count()
				if name != "" && selected > 0 {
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
			}
			if nameInput != nil {
				nameInput.OnSubmit(submit)
			}
			if startInput != nil {
				startInput.OnSubmit(submit)
			}
			panelActions().Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					form.open = false
				})
				create := panelPrimaryButton(t("创建工作树组", "Create Group")).
					Disabled(func() bool { return currentName() == "" || count() == 0 })
				create.OnClick(submit)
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
func groupMemberRoot(ctx context.Context, writer *gitwrite.Writer, fallback, path string, remote bool) string {
	if !remote {
		if _, err := os.Stat(path); err != nil {
			return fallback
		}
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
				repositoryRoot := groupMemberRoot(ctx, writer, fallback, path, project.Remote != "")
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

func (a *App) removeWorktreeGroupDialog() {
	watchUI(func() string {
		return fmt.Sprintf("%t|%s|%s|%d|%s", groupRemoval.open, groupRemoval.project.ID, groupRemoval.root, len(groupRemoval.details), groupRemoval.warning)
	}, func(string) { a.removeWorktreeGroupDialogView() })
}

func (a *App) removeWorktreeGroupDialogView() {
	if !groupRemoval.open {
		return
	}
	p := a.palette
	modalUI(&groupRemoval.open, func() {
		panelForm(420).Children(func() {
			ui.Text(t("移除工作树组？", "Remove the worktree group?")).
				Style(panelTitle(p.Ink))
			panelDialogList(p, a.scrollState("worktree-group-remove-details"), 280, 148, func() {
				for _, line := range groupRemoval.details {
					ui.Text(line).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
				}
			})
			if groupRemoval.warning != "" {
				ui.Text(groupRemoval.warning).Style(s.FontSize(11), s.TextColor(p.Amber), s.MaxLines(3))
			}
			panelActions().Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					groupRemoval.open = false
				})
				dangerButton(t("确认移除", "Remove")).OnClick(func() {
					a.applyWorktreeGroupRemoval()
				})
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
func (a *App) dockEmpty(title, detail string) {
	p := a.palette
	ui.Column().Style(s.Padding(6), s.Gap(4)).Children(func() {
		ui.Text(title).Style(s.FontSize(11), s.TextColor(p.Muted))
		if detail != "" {
			ui.Text(detail).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
		}
	})
}
