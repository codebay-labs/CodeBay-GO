package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// branchPanel is one project's branch table, read off the main thread so a
// frame never waits on git.
type branchPanel struct {
	loading  bool
	loaded   bool
	branches []protocol.GitBranch
	err      string

	// history is the whole-repository graph the branch page draws: recent
	// commits from every ref, laid out once so the rows keep their lanes.
	history    []protocol.GitCommit
	graphRows  []protocol.GitGraphRow
	graphWidth float32
	historyErr string
}

// branchHistoryLimit is how much of every ref the branch graph draws. It is
// enough to see where branches forked without reading a whole large history.
const branchHistoryLimit = 120

// branchCacheKey keys a branch table by repository root when known so multiple
// checkouts under one workspace folder never overwrite each other's branches.
func branchCacheKey(projectID, root string) string {
	if clean := filepath.Clean(root); clean != "" && clean != "." {
		return "root:" + clean
	}
	return projectID
}

// wbSameProjectRepo reports whether two projects point at the same checkout.
// Discovered sub-repositories share the parent project ID and differ by path.
func wbSameProjectRepo(a, b projects.Project) bool {
	return a.ID == b.ID && filepath.Clean(a.Path) == filepath.Clean(b.Path)
}

// workbenchRepoFor finds the discovered workbench repository matching project.
func (a *App) workbenchRepoFor(project projects.Project) *wbRepo {
	if a == nil || a.workbench == nil {
		return nil
	}
	clean := filepath.Clean(project.Path)
	if clean == "" || clean == "." {
		return nil
	}
	match := func(repo *wbRepo) bool {
		return repo != nil && (filepath.Clean(repo.project.Path) == clean || (repo.root != "" && filepath.Clean(repo.root) == clean))
	}
	for _, repo := range a.workbench.allRepos {
		if match(repo) {
			return repo
		}
	}
	for _, repo := range a.workbench.repos {
		if match(repo) {
			return repo
		}
	}
	return nil
}

// projectCurrentBranch is the checked-out branch of the specific checkout
// behind project, falling back to the project panel's branch when unknown.
func (a *App) projectCurrentBranch(project projects.Project) string {
	if repo := a.workbenchRepoFor(project); repo != nil {
		return repo.branch
	}
	return a.panelsFor(project.ID).branch
}

// branchRepoRoot resolves the checkout root for branch writes: the workbench's
// discovered repository wins for sub-checkouts sharing a workspace project ID.
func (a *App) branchRepoRoot(project projects.Project) string {
	if clean := filepath.Clean(project.Path); clean != "" && clean != "." {
		if repo := a.workbenchRepoFor(project); repo != nil && repo.root != "" {
			return repo.root
		}
		if data := a.panelsFor(project.ID); data != nil && data.root != "" {
			if clean == filepath.Clean(data.root) || strings.HasPrefix(clean, filepath.Clean(data.root)+string(filepath.Separator)) {
				return data.root
			}
		}
		return project.Path
	}
	return a.panelsFor(project.ID).root
}

// ensureBranches returns the cached table, starting its one read when cold.
func (a *App) ensureBranches(project projects.Project, root string) *branchPanel {
	st := a.dockSt()
	if st.branches == nil {
		st.branches = map[string]*branchPanel{}
	}
	key := branchCacheKey(project.ID, root)
	panel, ok := st.branches[key]
	if !ok && project.ID != "" {
		if legacy, found := st.branches[project.ID]; found {
			if data := a.panels[project.ID]; data != nil && filepath.Clean(data.root) == filepath.Clean(root) {
				panel, ok = legacy, true
			}
		}
	}
	if !ok {
		panel = &branchPanel{}
		st.branches[key] = panel
	}
	if panel.loading || panel.loaded || root == "" {
		return panel
	}
	panel.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		result := &branchPanel{loaded: true}
		gateway := a.gitForProject(project)
		if list, err := gateway.Branches(ctx, root, "HEAD"); err == nil {
			result.branches = list
		} else if list, retry := gateway.Branches(ctx, root, ""); retry == nil {
			// A repository with no commit yet has no HEAD to measure "merged" on.
			result.branches = list
		} else {
			result.err = err.Error()
		}
		if result.err == "" {
			a.readBranchHistory(ctx, gateway, root, result)
		}
		a.post(func() {
			// A write may have dropped this entry while the read ran; its answer
			// is for a table that no longer exists.
			if current, ok := a.dockSt().branches[key]; ok && current == panel {
				// Keep the pointer mounted views watch; a refresh elsewhere may have
				// dropped and recreated the entry, in which case this read is stale.
				*panel = *result
			}
		})
	}()
	return panel
}

// readBranchHistory loads the recent history of every ref and lays it out once.
// The branch page draws these rows as the relationship graph, so this is a
// bonus: when it fails the list still works and the page says why the graph is
// missing.
func (a *App) readBranchHistory(ctx context.Context, gateway *gitGateway, root string, result *branchPanel) {
	graph, err := gateway.Graph(ctx, root, protocol.GitLogOptions{
		Limit:    branchHistoryLimit,
		Revision: "--all",
		Topo:     true,
	})
	if err != nil {
		result.historyErr = err.Error()
		return
	}
	result.history = graph.Commits
	result.graphRows = graph.Rows
	if len(result.graphRows) == 0 && len(graph.Commits) > 0 {
		result.graphRows = protocol.GitLanes(graph.Commits)
	}
	result.graphWidth = wbGraphWidth(result.graphRows)
}

// gitBranchesMain is the branch page: the whole repository's recent history
// drawn as one graph, with the branch chips each commit carries. The rail keeps
// the branch list and its actions; this page is where the relationships live.
func (a *App) gitBranchesMain(project projects.Project) {
	data := a.panelsFor(project.ID)
	branchProject, branchRoot, branchCurrent := project, data.root, data.branch
	if repo := a.wbActiveRepo(); repo != nil && repo.root != "" {
		branchProject, branchRoot, branchCurrent = repo.project, repo.root, repo.branch
	}
	panel := a.ensureBranches(branchProject, branchRoot)
	// The first read starts here; render the loading state until the answer lands.
	watchUI(func() string {
		return fmt.Sprintf("%p|%t|%t|%s|%s|%d|%d", panel, panel.loading, panel.loaded, panel.err, panel.historyErr, len(panel.branches), len(panel.history))
	}, func(string) {
		a.gitBranchesMainBody(branchProject, branchRoot, branchCurrent, panel)
	})
}

func (a *App) gitBranchesMainBody(branchProject projects.Project, branchRoot, branchCurrent string, panel *branchPanel) {
	p := a.palette
	branchData := &panelData{root: branchRoot, branch: branchCurrent}
	locals := localBranches(panel.branches)
	remotes := remoteBranches(panel.branches)
	unmerged := 0
	for _, branch := range locals {
		if !branch.MergedIntoTarget {
			unmerged++
		}
	}
	byName := make(map[string]protocol.GitBranch, len(panel.branches))
	for _, branch := range panel.branches {
		byName[branch.Name] = branch
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Height(wbTopBarHeight), s.Padding(0, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Muted))
			}
			ui.Text(t("分支关系", "Branch relationships")).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.MaxLines(1))
			ui.Textf(t("%d 个本地 · %d 个远程 · %d 个未合并", "%d local · %d remote · %d unmerged"), len(locals), len(remotes), unmerged).
				Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(1))
			ui.Spacer()
			a.iconButton("refresh", t("刷新分支", "Refresh branches"), func() {
				delete(a.dockSt().branches, branchCacheKey(branchProject.ID, branchRoot))
				a.ensureBranches(branchProject, branchRoot)
			})
		})
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		switch {
		case panel.loading:
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(t("读取分支关系…", "Reading branch relationships…")).Style(s.FontSize(11), s.TextColor(p.Faint))
			})
		case branchRoot == "":
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Text(t("不是 git 仓库。", "Not a git repository.")).Style(s.FontSize(11), s.TextColor(p.Faint))
			})
		case panel.err != "":
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("读取分支失败：", "Could not read the branches: ")+panel.err).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(4), s.MaxWidth(460), s.TextAlign(s.Center))
				ui.Button(t("重试", "Retry")).Style(s.FontSize(11)).OnClick(func() {
					delete(a.dockSt().branches, branchCacheKey(branchProject.ID, branchRoot))
					a.ensureBranches(branchProject, branchRoot)
				})
			})
		case panel.historyErr != "":
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("读取分支关系失败：", "Could not read the branch graph: ")+panel.historyErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(4), s.MaxWidth(460), s.TextAlign(s.Center))
				ui.Button(t("重试", "Retry")).Style(s.FontSize(11)).OnClick(func() {
					delete(a.dockSt().branches, branchCacheKey(branchProject.ID, branchRoot))
					a.ensureBranches(branchProject, branchRoot)
				})
			})
		case len(panel.history) == 0:
			ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Text(t("还没有提交，先从一次提交开始。", "No commits yet; start with one commit.")).Style(s.FontSize(11), s.TextColor(p.Faint))
			})
		default:
			ui.ScrollView().TrackScroll(a.scrollState("git-branches:"+branchProject.ID+":"+branchRoot)).Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				for i, commit := range panel.history {
					a.gitBranchGraphRow(panel, branchData, commit, i, byName)
				}
			})
			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			ui.Row().Style(s.Height(30), s.Padding(0, 12), s.Gap(14), s.Align(s.Center)).Children(func() {
				a.branchLegendItem(p.Green, t("当前", "Current"))
				a.branchLegendItem(p.Amber, t("未合并", "Unmerged"))
				a.branchLegendItem(p.Faint, t("已合并", "Merged"))
				a.branchLegendItem(p.Cyan, t("远程", "Remote"))
				ui.Spacer()
				ui.Textf(t("共 %d 个分支", "%d branches"), len(panel.branches)).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			})
		}
	})
}

// gitBranchGraphRow is one commit in the relationship graph: lanes on the left,
// subject and branch chips leading, then the quiet hash/author/date line.
func (a *App) gitBranchGraphRow(panel *branchPanel, data *panelData, commit protocol.GitCommit, i int, byName map[string]protocol.GitBranch) {
	p := a.palette
	const rowHeight = 36
	row := ui.Row().Key(commit.Hash).Style(s.Height(rowHeight), s.Padding(0, 8), s.Gap(8), s.Align(s.Center))
	row.Children(func() {
		width := panel.graphWidth
		if width < 36 {
			width = 36
		}
		if i < len(panel.graphRows) {
			graphRow := panel.graphRows[i]
			ui.Box().Style(s.Width(width), s.Height(rowHeight)).Draw(func(painter *ui.Painter, r ui.Rect) {
				a.drawWBGraphRow(painter, r, graphRow)
			})
		} else {
			ui.Box().Style(s.Width(width))
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(commit.Subject).Style(s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
				refs := commit.Refs
				shown := 0
				for _, ref := range refs {
					if shown == 3 {
						ui.Textf("+%d", len(refs)-shown).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
						break
					}
					branch, known := byName[ref]
					a.branchRefChip(ref, branch, known && ref == data.branch)
					shown++
				}
			})
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Text(wbShortHash(commit.Hash)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Faint))
				ui.Text("·").Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				ui.Text(commit.AuthorName).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxLines(1), s.Ellipsis("…"))
				ui.Text("·").Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				ui.Text(wbCommitDate(commit)).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.NoShrink(true))
			})
		})
	})
}

// branchRefChip is one branch or tag a commit carries. A remote branch reads
// cyan, the current branch green, merged work quiet; tags fall back to gold.
func (a *App) branchRefChip(ref string, branch protocol.GitBranch, current bool) {
	p := a.palette
	background, ink := p.Raised, p.Gold
	switch {
	case current:
		background, ink = p.Chip, p.Green
	case branch.Remote:
		background, ink = p.Chip, p.Cyan
	case branch.Name != "" && branch.MergedIntoTarget:
		background, ink = p.Raised, p.Faint
	case branch.Name != "":
		background, ink = p.SelectedRow, p.Brand
	}
	chip := ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(panelBadgeRadius), s.Background(background), s.Align(s.Center))
	chip.Children(func() {
		ui.Text(ref).Style(s.FontSize(badgeFont), s.TextColor(ink), s.MaxWidth(120), s.MaxLines(1), s.Ellipsis("…"))
	})
}

// branchLegendItem is one dot and word in the graph's footer.
func (a *App) branchLegendItem(color s.Color, label string) {
	p := a.palette
	ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(color))
		ui.Text(label).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
	})
}

// branchGroupLabel is a quiet heading between the local and remote halves of
// the rail's branch list.
func (a *App) branchGroupLabel(label string, count int) {
	p := a.palette
	ui.Row().Style(s.Height(22), s.Padding(4, 6, 2, 6), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(s.FontSize(metaFont), s.LetterSpacing(0.3), s.TextColor(p.Faint))
		ui.Textf("%d", count).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.PaddingStart(4))
	})
}

func (a *App) branchRow(project projects.Project, branch protocol.GitBranch, data *panelData) {
	p := a.palette
	current := branch.Name == data.branch
	row := ui.Row().Key("br:"+project.ID+":"+filepath.Clean(project.Path)+":"+branch.Name).Style(s.Height(dockRowHeight-4), s.Padding(0, 6), s.Gap(6), s.Radius(rowRadius), s.Align(s.Center))
	switch {
	case current:
		row.Style(s.Background(p.SelectedRow))
	default:
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	row.Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(branchDotColor(p, branch, current)))
		ui.Text(branch.Name).Style(s.FontSize(12), s.TextColor(p.Ink), s.Grow(1), s.Ellipsis("…"))
		if !current && (branch.Ahead > 0 || branch.Behind > 0) {
			a.branchDrift(branch)
		} else if meta := branchMeta(branch, current); meta != "" {
			ui.Text(meta).Style(s.FontSize(metaFont), s.TextColor(branchMetaColor(p, branch, current)))
		}
	})
	row.OnClick(func() {
		// A click reads the branch; checking it out stays in the menu, where
		// a stray click cannot move the working tree.
		a.openBranchTab(project, branch)
	})
	row.PopoverMenu(func(m *ui.Menu) {
		if !current {
			m.Item(t("检出", "Check out")).OnClick(func() {
				a.checkoutBranch(project, branch)
			})
		}
		if !current {
			m.Item(t("合并到当前分支…", "Merge into current branch…")).OnClick(func() {
				a.mergeBranch(project, branch)
			})
		}
		if !current {
			m.Item(t("变基当前分支到此分支…", "Rebase current onto this…")).OnClick(func() {
				a.rebaseBranch(project, branch)
			})
		}
		if branch.Remote {
			return
		}
		m.Item(t("重命名…", "Rename…")).OnClick(func() {
			st := a.dockSt()
			st.renameFrom, st.renameDraft, st.renameOpen = branch.Name, branch.Name, true
		})
		item := m.Item(t("删除…", "Delete…"))
		if current || branch.CheckedOutAt != "" {
			item.Disabled(true)
		}
		item.OnClick(func() {
			a.askDeleteBranch(project, branch)
		})
	})
}

// localBranches keeps the branches this checkout can switch to directly.
func localBranches(list []protocol.GitBranch) []protocol.GitBranch {
	locals := make([]protocol.GitBranch, 0, len(list))
	for _, branch := range list {
		if !branch.Remote {
			locals = append(locals, branch)
		}
	}
	return locals
}

// remoteBranches keeps the remote-tracking rows, which can be merged or checked
// out as a local branch that tracks them.
func remoteBranches(list []protocol.GitBranch) []protocol.GitBranch {
	remotes := make([]protocol.GitBranch, 0, len(list))
	for _, branch := range list {
		if branch.Remote {
			remotes = append(remotes, branch)
		}
	}
	return remotes
}

// branchDotColor is the row's state at a glance: current, remote-tracking,
// already landed, or still carrying work that has not merged.
func branchDotColor(p Palette, branch protocol.GitBranch, current bool) s.Color {
	switch {
	case current:
		return p.Green
	case branch.Remote:
		return p.Cyan
	case branch.UpstreamGone:
		return p.Amber
	case branch.MergedIntoTarget:
		return p.Faint
	}
	return p.Amber
}

// branchMeta is a row's trailing fact, one thing at a time: where it is checked
// out, how far it drifted, or whether its work already landed.
func branchMeta(branch protocol.GitBranch, current bool) string {
	switch {
	case current:
		return t("当前", "Current")
	case branch.Ahead > 0 || branch.Behind > 0:
		// Drift is drawn as arrows beside the name, not repeated as a word.
		return ""
	case branch.UpstreamGone:
		return t("上游已删除", "Upstream gone")
	case branch.CheckedOutAt != "":
		return t("已检出", "Checked out")
	case branch.MergedIntoTarget:
		return t("已合并", "Merged")
	case branch.Remote:
		return ""
	}
	return t("未合并", "Unmerged")
}

func branchMetaColor(p Palette, branch protocol.GitBranch, current bool) s.Color {
	switch {
	case current:
		return p.Green
	case branch.Remote:
		return p.Cyan
	case branch.UpstreamGone:
		return p.Amber
	case branch.MergedIntoTarget:
		return p.Faint
	}
	return p.Amber
}

// checkoutBranch switches the project's checkout to branch.
func (a *App) checkoutBranch(project projects.Project, branch protocol.GitBranch) {
	root := a.branchRepoRoot(project)
	currentBranch := a.projectCurrentBranch(project)
	if branch.Name == currentBranch {
		a.dockFinish(t("已经在这个分支上。", "Already on this branch."), false)
		return
	}
	if branch.CheckedOutAt != "" {
		a.dockFinish(fmt.Sprintf(t("「%s」已在 %s 检出。", "“%s” is already checked out at %s."), branch.Name, shorten(branch.CheckedOutAt)), true)
		return
	}
	if root == "" {
		a.dockFinish(t("检出失败：不是 git 仓库。", "Checkout failed: not a git repository."), true)
		return
	}
	name := branch.Name
	var start *string
	done := t("已检出 ", "Checked out ") + name + t("。", ".")
	if branch.Remote {
		// origin/feat becomes the local feat, tracking the remote. Checking out
		// origin/feat itself would detach HEAD, which is almost never what a
		// click on a branch in a list means.
		if cut := strings.Index(name, "/"); cut > 0 && cut < len(name)-1 {
			local := name[cut+1:]
			start = &branch.Name
			name = local
			done = fmt.Sprintf(t("已检出 %s（跟踪 %s）。", "Checked out %s, tracking %s."), name, branch.Name)
		}
	}
	a.dockWrite(t("检出失败", "Checkout failed"), done, project,
		func(ctx context.Context, gateway *gitGateway) error {
			err := gateway.Checkout(ctx, root, name, start)
			// The local branch may already exist with the same name; use it
			// rather than refusing the click.
			if start != nil && gitReasonIs(err, protocol.GitReasonInvalidOption) {
				return gateway.Checkout(ctx, root, name, nil)
			}
			return err
		}, a.afterGitChange)
}

// mergeBranch brings a branch into the current checkout, adding a merge commit
// when the histories diverged.
func (a *App) mergeBranch(project projects.Project, branch protocol.GitBranch) {
	root := a.branchRepoRoot(project)
	if root == "" {
		a.dockFinish(t("合并失败：不是 git 仓库。", "Merge failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("合并失败", "Merge failed"), t("已合并 ", "Merged ")+branch.Name+t("。", "."), project,
		func(ctx context.Context, gateway *gitGateway) error {
			_, err := gateway.Merge(ctx, root, branch.Name)
			return err
		}, a.afterGitChange)
}

// rebaseBranch replays the current branch onto branch.
func (a *App) rebaseBranch(project projects.Project, branch protocol.GitBranch) {
	root := a.branchRepoRoot(project)
	if root == "" {
		a.dockFinish(t("变基失败：不是 git 仓库。", "Rebase failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("变基失败", "Rebase failed"), t("已变基到 ", "Rebased onto ")+branch.Name+t("。", "."), project,
		func(ctx context.Context, gateway *gitGateway) error {
			_, err := gateway.Rebase(ctx, root, branch.Name)
			return err
		}, a.afterGitChange)
}

// newBranchDialog asks for a branch name; git creates it at HEAD, not checked out.
func (a *App) newBranchDialog() {
	st := a.dockSt()
	if !st.branchOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.branchOpen = false
		return
	}
	if repo := a.wbActiveRepo(); repo != nil && repo.root != "" {
		project = repo.project
	}
	root := a.branchRepoRoot(project)
	p := a.palette
	modalUI(&st.branchOpen, func() {
		panelForm(360).Children(func() {
			a.desktopDialogHeader(t("新建分支", "New Branch"), t("关闭", "Close"), func() { st.branchOpen = false })
			ui.Text(t("从当前 HEAD 创建，不切换检出。", "Created at the current HEAD, without checking it out.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			draft := bindUI(&st.branchName)
			input := panelTextInput(p, draft).Placeholder("feat/login")
			input.AutoFocus()
			input.Style(s.Width(s.Fill))
			currentName := func() string { return strings.TrimSpace(draft.Get()) }
			submit := func() {
				name := currentName()
				if name != "" && root != "" {
					st.branchOpen = false
					a.createBranch(project, name)
				}
			}
			input.OnSubmit(submit)
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					st.branchOpen = false
				})
				create := dialogPrimaryButton(t("创建", "Create")).Disabled(func() bool { return currentName() == "" || root == "" })
				create.OnClick(submit)
			})
		})
	})
}

func (a *App) createBranch(project projects.Project, name string) {
	root := a.branchRepoRoot(project)
	if root == "" {
		a.dockFinish(t("新建分支失败：不是 git 仓库。", "Could not create the branch: not a git repository."), true)
		return
	}
	a.dockWrite(t("新建分支失败", "Could not create the branch"), t("已新建分支 ", "Created ")+name+t("（未检出）。", " (not checked out)."), project,
		func(ctx context.Context, gateway *gitGateway) error {
			return gateway.CreateBranch(ctx, root, name, "")
		}, a.afterGitChange)
}

// renameBranchDialog asks for a new name; git moves whichever checkout holds
// the branch with it.
func (a *App) renameBranchDialog() {
	st := a.dockSt()
	if !st.renameOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.renameOpen = false
		return
	}
	if repo := a.wbActiveRepo(); repo != nil && repo.root != "" {
		project = repo.project
	}
	root := a.branchRepoRoot(project)
	p := a.palette
	modalUI(&st.renameOpen, func() {
		panelForm(380).Children(func() {
			a.desktopDialogHeader(t("重命名分支", "Rename Branch"), t("关闭", "Close"), func() { st.renameOpen = false })
			ui.Text("「"+st.renameFrom+"」").Style(s.FontSize(11), s.TextColor(p.Muted), s.Ellipsis("…"))
			draft := bindUI(&st.renameDraft)
			input := panelTextInput(p, draft).Placeholder(t("例如：feat/login", "e.g. feat/login"))
			input.AutoFocus()
			input.Style(s.Width(s.Fill))

			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					st.renameOpen = false
				})
				currentName := func() string { return strings.TrimSpace(draft.Get()) }
				rename := dialogPrimaryButton(t("重命名", "Rename")).
					Disabled(func() bool { return currentName() == "" || currentName() == st.renameFrom || root == "" })
				submit := func() {

					name := currentName()
					if name != "" && name != st.renameFrom && root != "" {
						from := st.renameFrom
						st.renameOpen = false
						a.renameBranch(project, from, name)
					}
				}
				input.OnSubmit(submit)
				rename.OnClick(submit)
			})
		})
	})
}

func (a *App) renameBranch(project projects.Project, from, to string) {
	root := a.branchRepoRoot(project)
	if root == "" {
		a.dockFinish(t("重命名失败：不是 git 仓库。", "Rename failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("重命名失败", "Rename failed"), t("已重命名为 ", "Renamed to ")+to+t("。", "."), project,
		func(ctx context.Context, gateway *gitGateway) error {
			return gateway.RenameBranch(ctx, root, from, to)
		}, a.afterGitChange)
}

// askDeleteBranch plans the deletion and asks for confirmation. An unmerged
// branch is planned again with force, and the confirmation says so.
func (a *App) askDeleteBranch(project projects.Project, branch protocol.GitBranch) {
	root := a.branchRepoRoot(project)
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
		gateway := a.gitForProject(project)
		var plan protocol.GitPlan
		forced := false
		plan, err := gateway.PlanDeleteBranch(ctx, root, branch.Name, false)
		if gitReasonIs(err, protocol.GitReasonBranchNotMerged) {
			plan, err = gateway.PlanDeleteBranch(ctx, root, branch.Name, true)
			forced = err == nil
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
			writer:  gateway,
			project: project,
			done:    t("已删除分支。", "Branch deleted."),
			failure: t("删除分支失败", "Could not delete the branch"),
			after:   a.afterGitChange,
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
func branchImpactLines(branch protocol.GitBranch, forced bool) []string {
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
	root := a.branchRepoRoot(project)
	if root == "" {
		a.dockFinish(t("快进失败：不是 git 仓库。", "Fast-forward failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("快进失败", "Fast-forward failed"), t("快进完成。", "Fast-forwarded."), project,
		func(ctx context.Context, gateway *gitGateway) error {
			_, err := gateway.MergeFastForward(ctx, root, "origin/main")
			return err
		}, a.afterGitChange)
}

func (a *App) fetchBranches(project projects.Project) {
	root := a.branchRepoRoot(project)
	if root == "" {
		a.dockFinish(t("Fetch 失败：不是 git 仓库。", "Fetch failed: not a git repository."), true)
		return
	}
	a.dockWrite(t("Fetch 失败", "Fetch failed"), t("Fetch 完成。", "Fetched."), project,
		func(ctx context.Context, gateway *gitGateway) error {
			return gateway.FetchAll(ctx, root)
		}, a.afterGitChange)
}

// branchesDialog is the branch panel as a sheet, opened from a checkout's menu,
// which is how the Swift app reaches it.
func (a *App) branchesDialog() {
	st := a.dockSt()
	if !st.branchesOpen {
		return
	}
	p := a.palette
	modalUI(&st.branchesOpen, func() {
		dialog := ui.Column().Style(s.Width(dialogWidth(branchDialogWidth, dialogInsets)), s.Height(dialogHeight(branchDialogHeight, dialogInsets)), s.Gap(10))
		dialog.Children(func() {
			project, ok := a.project(a.activeProject)
			if !ok {
				ui.Text(t("先添加一个项目。", "Add a project first.")).Style(s.FontSize(12), s.TextColor(p.Muted))
				return
			}
			a.ensurePanels(project)
			data := a.panelsFor(project.ID)
			panel := a.ensureBranches(project, data.root)
			locals := localBranches(panel.branches)
			ui.Row().Style(s.Height(dockRowHeight), s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(t("分支", "Branches")).Style(desktopDialogTitle(p), s.Grow(1))
				ui.Textf(t("%d 个", "%d"), len(locals)).Style(s.FontSize(11), s.TextColor(p.Faint))
				a.desktopTopButton("x", t("关闭", "Close"), false, func() { st.branchesOpen = false })
			})
			ui.ScrollView().TrackScroll(a.scrollState("branches-dialog:"+project.ID)).Style(s.Grow(1), s.Gap(1)).Children(func() {
				switch {
				case data.loading || (data.root != "" && panel.loading):
					ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(6))
				case data.root == "":
					a.dockEmpty(t("不是 git 仓库。", "Not a git repository."),
						t("分支和检出需要这个目录在 git 仓库里。", "Branches and checkouts need this directory to be a git repository."))
				case panel.err != "":
					ui.Text(t("读取分支失败。", "Could not read the branches.")).Style(s.FontSize(11), s.TextColor(p.Red), s.Padding(6))
				case len(locals) == 0:
					a.dockEmpty(t("还没有分支。", "No branches yet."), t("新建分支会从当前 HEAD 开始。", "A new branch starts at the current HEAD."))
				default:
					for _, branch := range locals {
						a.branchRow(project, branch, data)
					}
				}
			})
			ui.Row().Style(s.Gap(4)).Children(func() {
				disabled := data.root == ""
				a.tintButton("git-branch", t("新建分支", "New Branch"), p.Brand, disabled, func() {
					st.branchName = ""
					st.branchOpen = true
				}).Style(s.Grow(1))
				a.tintButton("chevron-right", t("快进 main", "Fast-forward main"), p.Green, disabled, func() {
					a.fastForwardMain(project)
				}).Style(s.Grow(1))
				a.tintButton("refresh", "Fetch", p.Cyan, disabled, func() {
					a.fetchBranches(project)
				}).Style(s.Grow(1))
				dialogSecondaryButton(p, t("关闭", "Close")).OnClick(func() {
					st.branchesOpen = false
				})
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
func (a *App) branchDrift(branch protocol.GitBranch) {
	p := a.palette
	colour := branchMetaColor(p, branch, false)
	ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
		if branch.Ahead > 0 {
			if svg := Chrome("arrow-up"); svg != nil {
				ui.Icon(svg).Style(s.Width(9), s.Height(9), s.TextColor(colour))
			}
			ui.Textf("%d", branch.Ahead).Style(s.FontSize(metaFont), s.TextColor(colour))
		}
		if branch.Behind > 0 {
			if svg := Chrome("arrow-down"); svg != nil {
				ui.Icon(svg).Style(s.Width(9), s.Height(9), s.TextColor(colour))
			}
			ui.Textf("%d", branch.Behind).Style(s.FontSize(metaFont), s.TextColor(colour))
		}
	})
}
