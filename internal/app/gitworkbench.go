package app

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// The workbench's own measures: a top bar, the commit column, the details
// column, and the rows each pane draws.
const (
	wbTopBarHeight        float32 = 44
	wbCommitWidthDefault  float32 = 300
	wbCommitMinWidth      float32 = 240
	wbCommitMaxWidth      float32 = 420
	wbDetailsWidthDefault float32 = 320
	wbDetailsMinWidth     float32 = 260
	wbDetailsMaxWidth     float32 = 480
	wbRowHeight           float32 = treeRowHeight
	wbSectionHeight       float32 = treeRowHeight + 2
)

// Workbench repository discovery scopes.
const (
	wbScopeWorkspace = 0 // Current project + discovered child repos / worktrees
	wbScopeGroup     = 1 // Current workspace group projects + their repos
	wbScopeAll       = 2 // All added projects + their repos
)

// Workbench main canvas sub-views.
const (
	wbViewLog         = 0 // Wide 3-column IDEA Git Log
	wbViewPreviewDiff = 1 // Live Preview Diff for selected working change
	wbViewStash       = 2 // Multi-repo Stash manager
	wbViewBranches    = 3 // Whole-repository branch graph
)

// wbRepo is one checkout in the workbench: a project, its repository facts,
// upstream drift, stashes, and the changes the commit column lists.
type wbRepo struct {
	project     projects.Project
	root        string
	branch      string
	detachedOID string
	upstream    string
	ahead       int
	behind      int
	changes     []gitread.FileChange
	op          gitread.Operation
	remotes     []gitread.Remote
	stashes     []gitwrite.Stash
	loading     bool
	loaded      bool
	err         string
}

// key uniquely identifies a checkout across local and remote machines.
func (r *wbRepo) key() string {
	clean := filepath.Clean(r.project.Path)
	if r.project.Remote != "" {
		return r.project.Remote + ":" + clean
	}
	return clean
}

// displayName is the repository's own name, not the project's alias: two
// projects can point at the same checkout and must read as one row.
func (r *wbRepo) displayName() string {
	if r.root != "" {
		if base := filepath.Base(r.root); base != "" && base != "." {
			return base
		}
	}
	if r.project.Name != "" {
		return r.project.Name
	}
	return filepath.Base(r.project.Path)
}

// branchLabel returns the branch name or short detached commit hash.
func (r *wbRepo) branchLabel() string {
	if r.branch != "" {
		return r.branch
	}
	if r.detachedOID != "" {
		return wbShortHash(r.detachedOID)
	}
	return t("无分支", "No branch")
}

// repoColor picks a stable accent color for a repository dot in multi-repo views.
func (r *wbRepo) repoColor(p Palette) ui.Color {
	colors := []ui.Color{p.Brand, p.Cyan, p.Purple, p.Gold, p.Green, p.Amber}
	h := fnv.New32a()
	_, _ = h.Write([]byte(r.key()))
	return colors[int(h.Sum32())%len(colors)]
}

func (r *wbRepo) hasStaged() bool {
	for _, ch := range r.changes {
		if ch.Area == gitread.Staged {
			return true
		}
	}
	return false
}

func (r *wbRepo) hasConflicts() bool {
	for _, ch := range r.changes {
		if ch.Area == gitread.Conflicted {
			return true
		}
	}
	return false
}

// workbench is the IDEA-style multi-repository Git client: the scope it covers,
// the repositories it tracks, the shared commit draft, and the active dialogs.
type workbench struct {
	scope         int
	scopeMenuOpen bool
	repos         []*wbRepo
	active        string
	repoMenuOpen  bool

	// Tree display state for the left Commit panel.
	treeMode        bool
	collapsedGroups map[string]bool
	collapsedRepos  map[string]bool
	collapsedDirs   map[string]bool

	// Main canvas sub-view (Log / Preview Diff / Stash / Branches).
	mainView int

	// Commit form state.
	draft           string
	amend           bool
	signOff         bool
	commitHistory   []string
	historyMenuOpen bool
	commitOptsOpen  bool
	aiBusy          bool

	// Status, busy state, and partial-failure recovery for multi-repo commits.
	status      string
	statusErr   bool
	busy        bool
	abortAt     string
	failedRepos []*wbRepo
	failedMsg   string

	loading    bool
	loaded     bool
	generation int

	commitWidth  float32
	detailsWidth float32
	widthKnown   bool
	widthSaved   [2]float32
	widthShown   [2]float32

	// Popovers & dialogs.
	branchesMenuOpen bool
	branchesQuery    string

	// Log & modals.
	log           *wbLog
	logGeneration int
	rebase        *wbRebasePlan
	confirm       *wbConfirm
	push          *wbPushDialog
	update        *wbUpdateDialog
	rollback      *wbRollbackDialog
	stashDialog   *wbStashDialog
	conflictModal *wbConflictModal
	newBranch     *wbNewBranchDialog
	newTag        *wbNewTagDialog
	stashFiles    map[string][]string
	stashSelected string
}

// openWorkbench shows the workbench, or brings it back to the front.
func (a *App) openWorkbench() {
	if a.workbench == nil {
		scope := wbScopeWorkspace
		switch settingsString(a.settingsValues, "git", "scope") {
		case "group":
			scope = wbScopeGroup
		case "all":
			scope = wbScopeAll
		}
		a.workbench = &workbench{
			scope:           scope,
			treeMode:        true,
			collapsedGroups: map[string]bool{},
			collapsedRepos:  map[string]bool{},
			collapsedDirs:   map[string]bool{},
			stashFiles:      map[string][]string{},
			commitWidth:     wbCommitWidthDefault,
			detailsWidth:    wbDetailsWidthDefault,
			signOff:         settingsBool(a.settingsValues, false, "git", "signOff"),
		}
		if width := settingsFloat(a.settingsValues, float64(wbCommitWidthDefault), "git", "commitWidth"); width > 0 {
			a.workbench.commitWidth = float32(width)
		}
		if width := settingsFloat(a.settingsValues, float64(wbDetailsWidthDefault), "git", "detailsWidth"); width > 0 {
			a.workbench.detailsWidth = float32(width)
		}
	}
	if !a.workbench.loaded && !a.workbench.loading {
		a.refreshWorkbench()
	}
}

// closeWorkbench returns the middle column to the sessions and the dock.
func (a *App) closeWorkbench() {
	a.workbench = nil
	a.workbenchOpen = false
}

// openWorkbenchTab opens the workbench's tab and brings it to the front; the
// rail's Git mode and the empty page's button both land here.
func (a *App) openWorkbenchTab() {
	a.workbenchOpen = true
	a.ensureWorkbench()
	a.front = "workbench"
}

// closeWorkbenchTab closes the tab but keeps the repositories and log: the
// dock's Git panes and the sidebar still read them.
func (a *App) closeWorkbenchTab() {
	a.workbenchOpen = false
	if a.front == "workbench" {
		a.front = ""
	}
}

func wbClamp(value, low, high float32) float32 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func (a *App) wbSaveWidths(c *ui.Context) {
	st := a.workbench
	now := [2]float32{st.commitWidth, st.detailsWidth}
	if !st.widthKnown {
		st.widthKnown = true
		st.widthSaved = now
		st.widthShown = now
		return
	}
	if now == st.widthSaved {
		st.widthShown = now
		return
	}
	if now != st.widthShown {
		st.widthShown = now
		c.After(dockSaveDelay)
		return
	}
	st.widthSaved = now
	a.persistGitSettings(map[string]any{
		"commitWidth":  float64(now[0]),
		"detailsWidth": float64(now[1]),
	})
}

func (a *App) persistGitSettings(values map[string]any) {
	if a.settingsStore == nil {
		return
	}
	doc, err := a.settingsStore.Patch(settingsPatch([]string{"git"}, values))
	if err != nil {
		a.err = err.Error()
		return
	}
	a.settingsValues = doc.Values
}

func (a *App) wbLogPageSize() int {
	size := settingsInt(a.settingsValues, gitlog.DefaultLimit, "git", "logPageSize")
	if size < 20 {
		return 20
	}
	if size > 2000 {
		return 2000
	}
	return size
}

func (a *App) wbNetworkTimeout() time.Duration {
	seconds := settingsInt(a.settingsValues, 300, "git", "networkTimeoutSeconds")
	if seconds < 30 {
		seconds = 30
	}
	return time.Duration(seconds) * time.Second
}

func (a *App) wbIgnoreWhitespace() bool {
	return settingsBool(a.settingsValues, false, "git", "ignoreWhitespace")
}

func (a *App) wbPullRebases() bool {
	return settingsString(a.settingsValues, "git", "pullMode") == "rebase"
}

// wbSetScope switches between workspace, workspace group, and all projects.
func (a *App) wbSetScope(scope int) {
	st := a.workbench
	if st == nil || st.scope == scope {
		return
	}
	st.scope = scope
	st.scopeMenuOpen = false
	name := "workspace"
	switch scope {
	case wbScopeGroup:
		name = "group"
	case wbScopeAll:
		name = "all"
	}
	a.persistGitSettings(map[string]any{"scope": name})
	st.log = nil
	st.logGeneration++
	a.refreshWorkbench()
}

func wbScopeLabel(scope int) string {
	switch scope {
	case wbScopeGroup:
		return t("工作区组", "Workspace group")
	case wbScopeAll:
		return t("全部项目", "All projects")
	default:
		return t("当前工作区", "Current workspace")
	}
}

// wbRepoProjects lists the seed projects for the active workbench scope.
func (a *App) wbRepoProjects() []projects.Project {
	scope := wbScopeWorkspace
	if a.workbench != nil {
		scope = a.workbench.scope
	}
	switch scope {
	case wbScopeAll:
		out := make([]projects.Project, len(a.projectList))
		copy(out, a.projectList)
		return out
	case wbScopeGroup:
		project, ok := a.project(a.activeProject)
		if !ok {
			return nil
		}
		if children := a.worktreeGroupChildren(project); len(children) > 0 {
			return children
		}
		if project.GroupPath != nil && strings.TrimSpace(*project.GroupPath) != "" {
			groupClean := filepath.Clean(*project.GroupPath)
			var out []projects.Project
			for _, candidate := range a.projectList {
				if filepath.Clean(candidate.Path) == groupClean ||
					(candidate.GroupPath != nil && filepath.Clean(*candidate.GroupPath) == groupClean) {
					out = append(out, candidate)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
		return []projects.Project{project}
	default:
		project, ok := a.project(a.activeProject)
		if !ok {
			return nil
		}
		if children := a.worktreeGroupChildren(project); len(children) > 0 {
			return children
		}
		return []projects.Project{project}
	}
}

// refreshWorkbench rereads every repository the scope covers, off the main
// thread, including upstream ahead/behind counts, operations, remotes, and stashes.
func (a *App) refreshWorkbench() {
	st := a.workbench
	if st == nil {
		return
	}
	seeds := a.wbRepoProjects()
	st.generation++
	generation := st.generation
	st.loading = true
	if !st.loaded {
		st.repos = make([]*wbRepo, 0, len(seeds))
		for _, project := range seeds {
			st.repos = append(st.repos, &wbRepo{project: project, loading: true})
		}
	}
	if st.active == "" && len(seeds) > 0 {
		st.active = filepath.Clean(seeds[0].Path)
	}
	scope := st.scope
	go func(seeds []projects.Project, scope int) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		// Expand each seed folder into its checkouts, deduplicating by remote+path.
		seen := map[string]bool{}
		var list []projects.Project
		addProject := func(pr projects.Project) {
			k := pr.Remote + ":" + filepath.Clean(pr.Path)
			if seen[k] {
				return
			}
			seen[k] = true
			list = append(list, pr)
		}
		for _, seed := range seeds {
			if discovered, derr := a.wbDiscoverRepos(ctx, seed); derr == nil && len(discovered) > 0 {
				for _, d := range discovered {
					addProject(d)
				}
			} else {
				addProject(seed)
			}
		}

		reader, readErr := a.gitReader()
		writer, writeErr := a.gitWriter()

		// Bound concurrency to 4 parallel git scans so large multi-project scopes stay snappy.
		sem := make(chan struct{}, 4)
		out := make([]*wbRepo, len(list))
		var wg sync.WaitGroup
		for i, project := range list {
			wg.Add(1)
			go func(i int, project projects.Project) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				repo := &wbRepo{project: project, loaded: true}
				defer func() { out[i] = repo }()
				if readErr != nil {
					repo.err = readErr.Error()
					return
				}
				status, err := reader.ReadStatus(ctx, project.Path)
				if err != nil {
					if strings.Contains(err.Error(), "not a repository") {
						repo = nil
					} else {
						repo.err = err.Error()
					}
					return
				}
				repo.root = status.RepositoryRoot
				repo.branch = status.Branch
				repo.detachedOID = status.DetachedOID
				repo.upstream = status.Upstream
				repo.ahead = status.Ahead
				repo.behind = status.Behind
				repo.changes = status.Changes
				if op, opErr := reader.Operation(ctx, project.Path); opErr == nil {
					repo.op = op
				}
				if remotes, remErr := reader.Remotes(ctx, status.RepositoryRoot); remErr == nil {
					repo.remotes = remotes
				}
				if writeErr == nil {
					if stashes, sErr := writer.StashList(ctx, status.RepositoryRoot); sErr == nil {
						repo.stashes = stashes
					}
				}
			}(i, project)
		}
		wg.Wait()

		kept := out[:0]
		for _, repo := range out {
			if repo != nil {
				kept = append(kept, repo)
			}
		}
		out = kept
		// Deduplicate by repository root+checkout path in case two projects pointed to the same checkout.
		a.post(func() {
			if a.workbench != st || st.generation != generation {
				return
			}
			st.repos = out
			st.loading = false
			st.loaded = true
			if st.active != "" {
				found := false
				for _, repo := range out {
					if filepath.Clean(repo.project.Path) == st.active {
						found = true
						break
					}
				}
				if !found && len(out) > 0 {
					st.active = filepath.Clean(out[0].project.Path)
				}
			} else if len(out) > 0 {
				st.active = filepath.Clean(out[0].project.Path)
			}
			// Reload log to stay in sync after writes/refreshes.
			if st.log == nil {
				a.ensureWorkbenchLog()
			} else {
				a.reloadWorkbenchLog()
			}
		})
	}(seeds, scope)
}

func (a *App) ensureWorkbench() {
	if st := a.workbench; st == nil || (!st.loading && !st.loaded) {
		a.openWorkbench()
	}
}

func (a *App) wbInitMaps() {
	st := a.workbench
	if st == nil {
		return
	}
	if st.collapsedGroups == nil {
		st.collapsedGroups = map[string]bool{}
	}
	if st.collapsedRepos == nil {
		st.collapsedRepos = map[string]bool{}
	}
	if st.collapsedDirs == nil {
		st.collapsedDirs = map[string]bool{}
	}
	if st.stashFiles == nil {
		st.stashFiles = map[string][]string{}
	}
}

// wbScopeHeader draws the scope switcher + Commit tree toolbar at the top of the
// Git Commit drawer, matching IDEA's Commit tool window.
func (a *App) wbScopeHeader(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	p := a.palette
	totalChanges := a.wbChangeCount()
	pill := ""
	if totalChanges > 0 {
		pill = fmt.Sprintf(t("%d 变更", "%d changes"), totalChanges)
	}
	a.railTitleRow(c, t("提交", "Commit"), pill, p.Amber, func() {
		treeTip := t("切换为扁平列表", "Switch to flat list")
		if !st.treeMode {
			treeTip = t("切换为目录树", "Switch to directory tree")
		}
		a.headerButton(c, "list", treeTip, st.treeMode, func() {
			st.treeMode = !st.treeMode
		})
		a.headerButton(c, "fold-all", t("全部折叠 / 展开", "Collapse / Expand all"), false, func() {
			a.wbToggleCollapseAll()
		})
		a.headerButton(c, "trash", t("回滚改动…", "Rollback changes…"), false, func() {
			a.openWBRollbackModal(nil, "")
		})
		a.headerButton(c, "stack", t("贮藏改动…", "Stash changes…"), false, func() {
			a.openWBStashModal()
		})
		a.headerButton(c, "refresh", t("刷新全部仓库 (⌘R)", "Refresh all repositories (⌘R)"), st.loading, a.refreshWorkbench)
	})

	// Scope selector capsule (Current Workspace / Workspace Group / All Projects)
	ui.Row(c).Padding(2, railGutter).Children(func() {
		label := fmt.Sprintf("%s (%d)", wbScopeLabel(st.scope), len(st.repos))
		btn := ui.Row(c).Height(toolButtonSize).FillWidth().MinWidth(0).Padding(0, 8).Gap(6).Radius(rowRadius).
			AlignItems(ui.Center).Background(p.DrawerWell).Border(1, p.DrawerWellEdge).Label(label)
		if btn.Hovered() {
			btn.Background(p.DrawerWellHover)
		}
		btn.Children(func() {
			if svg := Chrome("folder"); svg != nil {
				ui.Icon(c, svg).Size(14, 14).TextColor(p.Brand)
			}
			ui.Text(c, label).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			if ahead, behind := a.wbTotalDrift(); ahead > 0 || behind > 0 {
				if ahead > 0 {
					ui.Text(c, fmt.Sprintf("↑%d", ahead)).FontSize(9.5).Bold().TextColor(p.Brand)
				}
				if behind > 0 {
					ui.Text(c, fmt.Sprintf("↓%d", behind)).FontSize(9.5).Bold().TextColor(p.Amber)
				}
			}
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(10, 10).TextColor(p.DrawerFaint)
			}
		})
		if btn.Clicked() {
			st.scopeMenuOpen = !st.scopeMenuOpen
		}
		ui.Popover(c, btn, &st.scopeMenuOpen, func() {
			ui.Column(c).Padding(4).Gap(2).MinWidth(210).Children(func() {
				scopes := []struct {
					id   int
					name string
					desc string
				}{
					{wbScopeWorkspace, t("当前工作区", "Current Workspace"), t("当前项目及自动发现的子仓库", "Active project and discovered sub-repos")},
					{wbScopeGroup, t("当前工作区组", "Workspace Group"), t("同组工作树与子项目", "Grouped worktrees and sub-projects")},
					{wbScopeAll, t("全部项目", "All Projects"), t("聚合所有已添加项目的 Git 仓库", "All added projects' Git repositories")},
				}
				for _, sc := range scopes {
					sc := sc
					row := ui.Column(c).Padding(5, 8).Gap(1).Radius(6).Label(sc.name)
					switch {
					case st.scope == sc.id:
						row.Background(p.SelectedRow)
					case row.Hovered():
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Text(c, sc.name).FontSize(11.5).Bold().TextColor(p.Ink)
						ui.Text(c, sc.desc).FontSize(9.5).TextColor(p.Faint)
					})
					if row.Clicked() {
						a.wbSetScope(sc.id)
					}
				}
			})
		})
	})

	a.railSearchWell(c, t("搜索仓库或变更文件…", "Search repos or changed files…"), &a.gitSearch, nil, nil)
}

func (a *App) wbToggleCollapseAll() {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	anyOpen := false
	for _, repo := range st.repos {
		if !st.collapsedRepos["staged:"+repo.key()] || !st.collapsedRepos["unstaged:"+repo.key()] {
			anyOpen = true
			break
		}
	}
	st.collapsedGroups = map[string]bool{}
	st.collapsedRepos = map[string]bool{}
	st.collapsedDirs = map[string]bool{}
	if anyOpen {
		for _, repo := range st.repos {
			st.collapsedRepos["staged:"+repo.key()] = true
			st.collapsedRepos["unstaged:"+repo.key()] = true
		}
	}
}

func (a *App) wbTotalDrift() (ahead, behind int) {
	if a.workbench == nil {
		return 0, 0
	}
	for _, repo := range a.workbench.repos {
		ahead += repo.ahead
		behind += repo.behind
	}
	return ahead, behind
}

func (a *App) wbTotalStashes() int {
	if a.workbench == nil {
		return 0
	}
	total := 0
	for _, repo := range a.workbench.repos {
		total += len(repo.stashes)
	}
	return total
}

// wbCommitTree draws the multi-repository IDEA Staging Area tree:
// Operations/Conflicts first, then Staged (checked), then Unstaged/Untracked.
func (a *App) wbCommitTree(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	p := a.palette
	query := a.gitQuery()

	switch {
	case st.loading && len(st.repos) == 0:
		ui.Text(c, t("读取仓库…", "Reading repositories…")).FontSize(11).TextColor(p.Faint).Padding(8, 6)
		return
	case len(st.repos) == 0:
		ui.Text(c, t("这个范围内没有 Git 仓库。", "No Git repositories in this scope.")).FontSize(11).TextColor(p.Faint).Padding(8, 6)
		return
	}

	// 1. Paused operations (merge/rebase/cherry-pick/revert) and Conflicts.
	for _, repo := range st.repos {
		conflicts := wbFilterChanges(changesInArea(repo.changes, gitread.Conflicted), repo.displayName(), query)
		if !repo.op.InProgress && len(conflicts) == 0 {
			continue
		}
		ui.Column(c).Padding(4).Gap(3).Radius(6).Background(p.Raised).Border(1, hexaAlpha(p.Red, 0.30)).Children(func() {
			if repo.op.InProgress {
				a.wbOperationBanner(c, repo)
			}
			for _, change := range conflicts {
				a.wbConflictRow(c, repo, change)
			}
		})
		ui.Box(c).Height(4)
	}

	// 2. Errors on individual repositories (never block other repos).
	for _, repo := range st.repos {
		if repo.err != "" {
			ui.Row(c).Padding(4, 6).Gap(6).Radius(5).Background(p.Raised).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "!").FontSize(10).Bold().TextColor(p.Red)
				ui.Text(c, repo.displayName()+": "+repo.err).FontSize(10).TextColor(p.Red).Grow(1).MaxLines(2).Ellipsis("…")
			})
		}
	}

	// 3. Staged & Unstaged/Untracked multi-repo groups.
	multiRepo := len(st.repos) > 1
	a.wbStagingGroup(c, "staged", t("已暂存", "Staged"), true, multiRepo, query)
	ui.Box(c).Height(6)
	a.wbStagingGroup(c, "unstaged", t("未暂存 / 未跟踪", "Unstaged / Untracked"), false, multiRepo, query)
}

func wbFilterChanges(changes []gitread.FileChange, repoName, query string) []gitread.FileChange {
	if query == "" {
		return changes
	}
	repoMatch := strings.Contains(strings.ToLower(repoName), query)
	var out []gitread.FileChange
	for _, ch := range changes {
		if repoMatch || strings.Contains(strings.ToLower(ch.Path), query) {
			out = append(out, ch)
		}
	}
	return out
}

const (
	wbTreeBasePad      float32 = 4
	wbTreeIndentStep   float32 = 12
	wbTreeChevronWidth float32 = 16
	wbTreeGap          float32 = 4
)

func wbTreePad(depth int) float32 {
	return wbTreeBasePad + float32(depth)*wbTreeIndentStep
}

// wbTreeChevron renders a uniform 16x16 disclosure control so every tree level
// shares the exact same chevron glyph size and horizontal rhythm.
func (a *App) wbTreeChevron(c *ui.Context, collapsed bool, label string, onToggle func()) bool {
	p := a.palette
	chev := "chevron-down"
	if collapsed {
		chev = "chevron-right"
	}
	btn := ui.Row(c).Width(wbTreeChevronWidth).Height(wbTreeChevronWidth).Radius(4).
		Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Label(label)
	if btn.Hovered() {
		btn.Background(p.DrawerHover)
	}
	btn.Children(func() {
		if svg := Chrome(chev); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.DrawerFaint)
		}
	})
	if btn.Clicked() {
		if onToggle != nil {
			onToggle()
		}
		return true
	}
	return false
}

// wbTreeLeafSpacer reserves the chevron slot width for leaf rows so every
// level's checkbox forms a clean, uniform diagonal step.
func wbTreeLeafSpacer(c *ui.Context) {
	ui.Box(c).Width(wbTreeChevronWidth).Height(wbTreeChevronWidth).Shrink(0)
}

func (a *App) wbStagingGroup(c *ui.Context, groupKey, title string, isStaged, multiRepo bool, query string) {
	st := a.workbench
	p := a.palette

	type repoBucket struct {
		repo  *wbRepo
		files []gitread.FileChange
	}
	var buckets []repoBucket
	totalFiles := 0
	for _, repo := range st.repos {
		var raw []gitread.FileChange
		if isStaged {
			raw = changesInArea(repo.changes, gitread.Staged)
		} else {
			raw = append(raw, changesInArea(repo.changes, gitread.Unstaged)...)
			raw = append(raw, changesInArea(repo.changes, gitread.UntrackedArea)...)
		}
		filtered := wbFilterChanges(raw, repo.displayName(), query)
		if len(filtered) > 0 {
			buckets = append(buckets, repoBucket{repo: repo, files: filtered})
			totalFiles += len(filtered)
		}
	}

	collapsed := st.collapsedGroups[groupKey]
	// Depth 0: Group header row
	ui.Row(c).Height(wbSectionHeight).PaddingStart(wbTreePad(0)).PaddingEnd(4).Gap(wbTreeGap).Radius(5).AlignItems(ui.Center).Children(func() {
		a.wbTreeChevron(c, collapsed, title, func() {
			st.collapsedGroups[groupKey] = !collapsed
		})
		checked := isStaged && totalFiles > 0
		box := ui.Checkbox(c, &checked, "")
		if box.Changed() && totalFiles > 0 {
			if isStaged {
				a.wbUnstageAllRepos()
			} else {
				a.wbStageAllRepos()
			}
		}
		ui.Text(c, title).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).MaxLines(1)
		ui.Text(c, fmt.Sprintf("%d", totalFiles)).FontSize(badgeFont).TextColor(p.DrawerFaint)
		ui.Spacer(c)
		if totalFiles > 0 {
			if isStaged {
				if ui.Button(c, t("全部取消", "Unstage All")).FontSize(metaFont).Height(controlSize).Disabled(st.busy).Clicked() {
					a.wbUnstageAllRepos()
				}
			} else {
				if ui.Button(c, t("全部暂存", "Stage All")).FontSize(metaFont).Height(controlSize).Disabled(st.busy).Clicked() {
					a.wbStageAllRepos()
				}
			}
		}
	})

	if collapsed {
		return
	}
	if totalFiles == 0 {
		msg := t("勾选下方文件加入暂存区。", "Check files below to stage.")
		if !isStaged {
			if query != "" {
				msg = t("没有匹配的文件。", "No matching files.")
			} else {
				msg = t("工作区干净。", "Working tree clean.")
			}
		}
		ui.Text(c, msg).FontSize(metaFont).TextColor(p.DrawerFaint).PaddingStart(wbTreePad(0) + wbTreeChevronWidth + wbTreeGap).PaddingY(2)
		return
	}

	for _, bucket := range buckets {
		repo := bucket.repo
		files := bucket.files
		rKey := groupKey + ":" + repo.key()
		rCollapsed := st.collapsedRepos[rKey]
		showRepoHeader := multiRepo || repo.project.ID != a.activeProject

		if showRepoHeader {
			// Depth 1: Repository header row
			hdr := ui.Row(c).Key("wbrepo:" + rKey).Height(wbRowHeight).PaddingStart(wbTreePad(1)).PaddingEnd(4).Gap(wbTreeGap).Radius(6).AlignItems(ui.Center)
			if hdr.Hovered() {
				hdr.Background(p.DrawerHover)
			}
			toggled := false
			hdr.Children(func() {
				if a.wbTreeChevron(c, rCollapsed, repo.displayName(), func() {
					st.collapsedRepos[rKey] = !rCollapsed
				}) {
					toggled = true
				}
				checked := isStaged
				box := ui.Checkbox(c, &checked, "")
				if box.Changed() {
					toggled = true
					if isStaged {
						a.wbUnstageAll(repo)
					} else {
						a.wbStagePaths(repo, wbPathsOf(files))
					}
				}
				ui.Box(c).Width(6).Height(6).Radius(3).Background(repo.repoColor(p)).Shrink(0)
				ui.Text(c, repo.displayName()).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
				if bl := repo.branchLabel(); bl != "" {
					ui.Text(c, "⎇ "+bl).Font(homeMonoFont).FontSize(badgeFont).TextColor(p.Faint).Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
				} else {
					ui.Spacer(c)
				}
				if repo.ahead > 0 {
					ui.Text(c, fmt.Sprintf("↑%d", repo.ahead)).FontSize(badgeFont).Bold().TextColor(p.Brand)
				}
				if repo.behind > 0 {
					ui.Text(c, fmt.Sprintf("↓%d", repo.behind)).FontSize(badgeFont).Bold().TextColor(p.Amber)
				}
				ui.Text(c, fmt.Sprintf("%d", len(files))).FontSize(badgeFont).TextColor(p.Faint)
			})
			if !toggled && hdr.Clicked() {
				a.wbSelectRepo(repo)
			}
			if rCollapsed {
				continue
			}
		}

		childDepth := 1
		if showRepoHeader {
			childDepth = 2
		}
		if st.treeMode {
			a.wbRenderFilesByDir(c, repo, rKey, files, isStaged, childDepth)
		} else {
			for _, change := range files {
				a.wbChangeRowAt(c, repo, change, childDepth, false)
			}
		}
	}
}

func (a *App) wbRenderFilesByDir(c *ui.Context, repo *wbRepo, rKey string, files []gitread.FileChange, isStaged bool, depth int) {
	st := a.workbench
	p := a.palette
	byDir := map[string][]gitread.FileChange{}
	var dirs []string
	for _, ch := range files {
		dir := filepath.Dir(ch.Path)
		if dir == "." {
			dir = ""
		}
		if _, exists := byDir[dir]; !exists {
			dirs = append(dirs, dir)
		}
		byDir[dir] = append(byDir[dir], ch)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		groupFiles := byDir[dir]
		if dir == "" {
			for _, ch := range groupFiles {
				a.wbChangeRowAt(c, repo, ch, depth, true)
			}
			continue
		}
		dKey := rKey + ":" + dir
		dCollapsed := st.collapsedDirs[dKey]
		dRow := ui.Row(c).Key("wbdir:" + dKey).Height(wbRowHeight).PaddingStart(wbTreePad(depth)).PaddingEnd(4).Gap(wbTreeGap).Radius(6).AlignItems(ui.Center)
		if dRow.Hovered() {
			dRow.Background(p.DrawerHover)
		}
		boxChanged := false
		dRow.Children(func() {
			a.wbTreeChevron(c, dCollapsed, dir, func() {
				st.collapsedDirs[dKey] = !dCollapsed
				boxChanged = true
			})
			checked := isStaged
			box := ui.Checkbox(c, &checked, "")
			if box.Changed() {
				boxChanged = true
				paths := wbPathsOf(groupFiles)
				if isStaged {
					a.wbUnstagePaths(repo, paths)
				} else {
					a.wbStagePaths(repo, paths)
				}
			}
			if svg := FileIcon(dir, true, !dCollapsed, p.Dark); svg != nil {
				ui.Image(c, svg).Size(12, 12)
			}
			ui.Text(c, dir+"/").FontSize(listItemFont).TextColor(p.Muted).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(dir)
			ui.Text(c, fmt.Sprintf("%d", len(groupFiles))).FontSize(badgeFont).TextColor(p.Faint)
		})
		if !boxChanged && dRow.Clicked() {
			st.collapsedDirs[dKey] = !dCollapsed
		}
		if !dCollapsed {
			for _, ch := range groupFiles {
				a.wbChangeRowAt(c, repo, ch, depth+1, true)
			}
		}
	}
}

func (a *App) wbSelectRepo(repo *wbRepo) {
	st := a.workbench
	if st == nil || repo == nil {
		return
	}
	next := filepath.Clean(repo.project.Path)
	if st.active != next {
		st.active = next
		st.log = nil
		st.logGeneration++
		a.ensureWorkbenchLog()
	}
}

// wbConflictRow draws one conflicted file with inline IDEA resolution actions.
func (a *App) wbConflictRow(c *ui.Context, repo *wbRepo, change gitread.FileChange) {
	p := a.palette
	ui.Column(c).Padding(2, 4).Gap(3).Radius(4).Children(func() {
		row := ui.Row(c).Height(22).Gap(5).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(p.Hover)
		}
		row.Children(func() {
			ui.Text(c, "!").FontSize(10).Bold().TextColor(p.Red).Width(12).TextAlign(ui.Center)
			ui.Text(c, repo.displayName()).FontSize(9.5).Bold().TextColor(p.Muted).MaxLines(1)
			ui.Text(c, change.Path).FontSize(10.5).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…").Tooltip(change.Path)
		})
		row.ContextMenu(func(m *ui.Menu) { a.wbChangeMenu(m, repo, change) })
		if row.Clicked() {
			a.openWBConflictModal(repo, change)
		}
		ui.Row(c).PaddingStart(16).Gap(4).AlignItems(ui.Center).Children(func() {
			if ui.Button(c, t("我方", "Ours")).FontSize(9).Height(18).Disabled(a.workbench.busy).Clicked() {
				a.wbResolve(repo, change, gitwrite.Ours)
			}
			if ui.Button(c, t("对方", "Theirs")).FontSize(9).Height(18).Disabled(a.workbench.busy).Clicked() {
				a.wbResolve(repo, change, gitwrite.Theirs)
			}
			if ui.Button(c, t("三方合并…", "3-Way Merge…")).FontSize(9).Height(18).Disabled(a.workbench.busy).Clicked() {
				a.openWBConflictModal(repo, change)
			}
			if ui.Button(c, t("标记解决", "Mark Resolved")).FontSize(9).Height(18).Disabled(a.workbench.busy).Clicked() {
				a.wbStage(repo, change)
			}
		})
	})
}

// wbCommitForm is the IDEA-style commit box: AI message generation, history,
// options popover, amend auto-prefill, and Commit / Commit & Push buttons.
func (a *App) wbCommitForm(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	p := a.palette
	targets := a.wbCommitTargets()
	stagedFiles := 0
	hasConflict := false
	for _, repo := range targets {
		stagedFiles += len(wbPathsInArea(repo.changes, gitread.Staged))
		if repo.hasConflicts() {
			hasConflict = true
		}
	}

	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Children(func() {
		// Partial failure banner with retry button
		if len(st.failedRepos) > 0 && st.failedMsg != "" {
			ui.Column(c).Padding(6, 8).Gap(4).Radius(6).Background(hexaAlpha(p.Red, 0.12)).Border(1, hexaAlpha(p.Red, 0.35)).Children(func() {
				ui.Text(c, st.failedMsg).FontSize(10).TextColor(p.Red).MaxLines(3).Ellipsis("…")
				ui.Row(c).Gap(6).Justify(ui.End).Children(func() {
					if ui.Button(c, t("关闭", "Dismiss")).FontSize(9).Height(18).Clicked() {
						st.failedRepos = nil
						st.failedMsg = ""
					}
					if ui.Button(c, t("重试失败仓库", "Retry Failed")).FontSize(9).Height(18).Background(p.Red).TextColor(hex(0xFFFFFF)).Clicked() {
						a.wbCommitRepos(st.failedRepos, false)
					}
				})
			})
		}

		// Mini toolbar: ✨ AI generate, History, subject len, ⚙ options
		ui.Row(c).Height(toolButtonSize).Gap(4).AlignItems(ui.Center).Children(func() {
			aiLabel := t("AI 生成", "AI")
			if st.aiBusy {
				aiLabel = t("生成中…", "Generating…")
			}
			a.tintButton(c, "sparkles", aiLabel, p.Brand, st.aiBusy || stagedFiles == 0, func() {
				a.wbGenerateCommitMessage()
			})

			histBtn := ui.Button(c, t("历史 ▾", "History ▾")).FontSize(actionFont).Height(toolButtonSize).Disabled(len(st.commitHistory) == 0)
			if histBtn.Clicked() {
				st.historyMenuOpen = !st.historyMenuOpen
			}
			ui.Popover(c, histBtn, &st.historyMenuOpen, func() {
				ui.Scroll(c).MaxHeight(220).Children(func() {
					ui.Column(c).Padding(4).Gap(2).Width(250).Children(func() {
						ui.Text(c, t("最近提交信息", "Recent commit messages")).FontSize(9.5).Bold().TextColor(p.Muted).Padding(2, 6)
						for _, msg := range st.commitHistory {
							msg := msg
							first, _, _ := strings.Cut(msg, "\n")
							row := ui.Row(c).Height(24).Padding(0, 6).Radius(4).AlignItems(ui.Center)
							if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Text(c, first).FontSize(10.5).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
							})
							if row.Clicked() {
								st.draft = msg
								st.historyMenuOpen = false
							}
						}
					})
				})
			})

			ui.Spacer(c)

			if first, _, _ := strings.Cut(st.draft, "\n"); len([]rune(first)) > 0 {
				n := len([]rune(first))
				col := p.Faint
				if n > 72 {
					col = p.Amber
				}
				ui.Text(c, fmt.Sprintf("%d/72", n)).Font(homeMonoFont).FontSize(9).TextColor(col)
			}

			optsBtn := a.headerButton(c, "gear", t("提交选项", "Commit options"), st.commitOptsOpen, func() {
				st.commitOptsOpen = !st.commitOptsOpen
			})
			ui.Popover(c, optsBtn, &st.commitOptsOpen, func() {
				ui.Column(c).Padding(8, 10).Gap(8).Width(240).Children(func() {
					ui.Text(c, t("提交选项", "Commit Options")).FontSize(11).Bold().TextColor(p.Ink)
					amendBox := ui.Checkbox(c, &st.amend, t("修补上次提交 (Amend)", "Amend last commit")).FontSize(10.5)
					if amendBox.Changed() {
						a.wbOnToggleAmend()
					}
					if len(targets) > 1 {
						ui.Text(c, t("多仓库同时暂存时不支持 Amend。", "Amend is disabled when multiple repos are staged.")).FontSize(9.5).TextColor(p.Amber).MaxLines(2)
					}
					if ui.Checkbox(c, &st.signOff, t("添加签名 (Sign-off)", "Sign-off")).FontSize(10.5).Changed() {
						a.persistGitSettings(map[string]any{"signOff": st.signOff})
					}
				})
			})
		})

		// Commit message input
		placeholder := t("提交信息（⌘Enter 提交，⌘⇧Enter 提交并推送）", "Commit message (⌘Enter Commit, ⌘⇧Enter Commit & Push)")
		ui.TextArea(c, &st.draft).Placeholder(placeholder).Height(72).FontSize(listItemFont).FillWidth()

		// Status message line
		if st.status != "" {
			color := p.Muted
			if st.statusErr {
				color = p.Red
			} else if st.busy {
				color = p.Faint
			}
			ui.Text(c, st.status).FontSize(10).TextColor(color).MaxLines(2).Ellipsis("…")
		}

		// Summary & inline Amend checkbox
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			summary := t("还没有暂存任何内容", "Nothing staged yet")
			summaryColor := p.Faint
			switch {
			case hasConflict:
				summary = t("目标仓库存在未解决冲突", "Target repo has unresolved conflicts")
				summaryColor = p.Red
			case stagedFiles > 0:
				if len(targets) > 1 {
					summary = fmt.Sprintf(t("已暂存 %d 文件 · %d 仓库", "%d files · %d repos staged"), stagedFiles, len(targets))
				} else {
					summary = fmt.Sprintf(t("已暂存 %d 个文件", "%d files staged"), stagedFiles)
				}
				summaryColor = p.Muted
			case st.amend:
				summary = t("将修补当前仓库上次提交", "Will amend active repo's HEAD")
				summaryColor = p.Brand
			}
			ui.Text(c, summary).FontSize(metaFont).TextColor(summaryColor).Grow(1).MaxLines(1).Ellipsis("…")
			if ui.Checkbox(c, &st.amend, "Amend").FontSize(metaFont).Changed() {
				a.wbOnToggleAmend()
			}
		})

		// Commit + Commit and Push buttons
		blocked := (stagedFiles == 0 && !st.amend) || st.busy || strings.TrimSpace(st.draft) == "" || hasConflict
		commitLabel := t("提交", "Commit")
		if st.amend {
			commitLabel = t("修补提交", "Amend")
		} else if len(targets) > 1 {
			commitLabel = fmt.Sprintf(t("提交 %d 仓库", "Commit %d Repos"), len(targets))
		} else if stagedFiles > 0 {
			commitLabel = fmt.Sprintf("%s (%d)", commitLabel, stagedFiles)
		}
		ui.Row(c).Gap(6).FillWidth().Children(func() {
			if ui.PrimaryButton(c, commitLabel).FontSize(actionFont).Height(toolButtonSize).Grow(1).Disabled(blocked).Clicked() {
				a.wbCommit(false)
			}
			if ui.Button(c, t("提交并推送…", "Commit & Push…")).FontSize(actionFont).Height(toolButtonSize).Grow(1).Disabled(blocked).Clicked() {
				a.wbCommit(true)
			}
		})
	})
}

func (a *App) wbOnToggleAmend() {
	st := a.workbench
	if st == nil {
		return
	}
	if !st.amend {
		return
	}
	targets := a.wbStagedRepos()
	if len(targets) > 1 {
		st.amend = false
		st.status = t("Amend 仅支持单仓库，当前有多个仓库包含暂存文件。", "Amend only supports one repository; multiple repositories have staged files.")
		st.statusErr = true
		return
	}
	repo := a.wbActiveRepo()
	if len(targets) == 1 {
		repo = targets[0]
	}
	if repo == nil || repo.root == "" || strings.TrimSpace(st.draft) != "" {
		return
	}
	root := repo.root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		reader, err := a.gitLog()
		if err != nil {
			return
		}
		commit, err := reader.Show(ctx, root, "HEAD")
		if err != nil {
			return
		}
		msg := commit.Subject
		if strings.TrimSpace(commit.Body) != "" {
			msg += "\n\n" + strings.TrimSpace(commit.Body)
		}
		a.post(func() {
			if a.workbench == st && st.amend && strings.TrimSpace(st.draft) == "" {
				st.draft = msg
			}
		})
	}()
}

// wbGenerateCommitMessage invokes CodeBay's built-in AI commit_message mode on
// the primary staged repository and populates the commit draft.
func (a *App) wbGenerateCommitMessage() {
	st := a.workbench
	if st == nil || st.aiBusy {
		return
	}
	targets := a.wbStagedRepos()
	if len(targets) == 0 {
		st.status = t("先暂存至少一个文件再生成提交信息。", "Stage at least one file before generating a message.")
		st.statusErr = true
		return
	}
	repo := targets[0]
	st.aiBusy = true
	st.status = t("正在用 AI 生成提交信息…", "Generating commit message with AI…")
	st.statusErr = false
	settings := a.aiSettings()
	dir := repo.root
	if dir == "" {
		dir = repo.project.Path
	}
	go func() {
		result, err := a.aiComplete(map[string]any{
			"mode":      "commit_message",
			"directory": dir,
			"settings":  settings,
		}, 45*time.Second)
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.aiBusy = false
			if err != nil {
				st.status = t("AI 生成失败：", "AI generation failed: ") + err.Error()
				st.statusErr = true
				return
			}
			text := strings.TrimSpace(result.Text)
			if text == "" {
				st.status = t("AI 返回了空提交信息。", "AI returned an empty commit message.")
				st.statusErr = true
				return
			}
			st.draft = text
			st.status = t("已生成提交信息。", "Commit message generated.")
			st.statusErr = false
		})
	}()
}

// wbRepoSection is kept for single-repository rendering and existing search tests.
func (a *App) wbRepoSection(c *ui.Context, repo *wbRepo) {
	p := a.palette
	if len(a.workbench.repos) > 1 || repo.project.ID != a.activeProject {
		header := ui.Row(c).Height(wbSectionHeight).Padding(0, 4).Gap(5).Radius(5).AlignItems(ui.Center)
		if header.Hovered() {
			header.Background(p.Hover)
		}
		header.Children(func() {
			ui.Text(c, repo.displayName()).FontSize(11).Bold().TextColor(p.Ink).MaxLines(1).Ellipsis("…")
			if repo.branch != "" {
				ui.Text(c, "⎇ "+repo.branch).FontSize(9).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
			}
			ui.Spacer(c)
			if len(repo.changes) > 0 {
				ui.Text(c, fmt.Sprintf("%d", len(repo.changes))).FontSize(9).TextColor(p.Faint)
			}
		})
		if header.Clicked() {
			a.wbSelectRepo(repo)
		}
	}
	if repo.op.InProgress {
		a.wbOperationBanner(c, repo)
	}
	if repo.loading {
		ui.Text(c, t("读取中…", "Loading…")).FontSize(10).TextColor(p.Faint).Padding(0, 8)
		return
	}
	if repo.err != "" {
		ui.Text(c, repo.err).FontSize(10).TextColor(p.Red).Padding(0, 8).MaxLines(3).Ellipsis("…")
		return
	}
	all := wbFilterChanges(repo.changes, repo.displayName(), a.gitQuery())
	if len(all) == 0 {
		msg := t("工作区干净。", "Working tree clean.")
		if a.gitQuery() != "" {
			msg = t("没有匹配的文件。", "No matching files.")
		}
		ui.Text(c, msg).FontSize(10).TextColor(p.Faint).Padding(0, 8)
		return
	}
	for _, area := range gitAreaOrder {
		changes := changesInArea(all, area)
		if len(changes) == 0 {
			continue
		}
		ui.Row(c).Height(20).Padding(0, 4).Gap(5).AlignItems(ui.Center).Children(func() {
			if area != gitread.Conflicted {
				checked := area == gitread.Staged
				box := ui.Checkbox(c, &checked, "")
				if box.Changed() {
					if checked {
						a.wbStageAll(repo, area)
					} else {
						a.wbUnstageAll(repo)
					}
				}
			}
			ui.Text(c, gitAreaTitle(area)).FontSize(9).LetterSpacing(0.3).TextColor(p.Muted)
			ui.Text(c, fmt.Sprintf("%d", len(changes))).FontSize(9).TextColor(p.Faint).PaddingStart(4)
			ui.Spacer(c)
			switch area {
			case gitread.Staged:
				if ui.Button(c, t("全部取消", "Unstage All")).FontSize(9).Height(18).Clicked() {
					a.wbUnstageAll(repo)
				}
			case gitread.Unstaged, gitread.UntrackedArea:
				if ui.Button(c, t("全部暂存", "Stage All")).FontSize(9).Height(18).Clicked() {
					a.wbStageAll(repo, area)
				}
			}
		})
		for _, change := range changes {
			a.wbChangeRow(c, repo, change)
		}
	}
}

func (a *App) wbChangeRow(c *ui.Context, repo *wbRepo, change gitread.FileChange) {
	a.wbChangeRowAt(c, repo, change, 0, false)
}

// wbChangeRowAt renders one changed file row: uniform leaf spacer + checkbox for
// staging, status mark, file icon, counts, hover quick actions, click -> Preview
// Diff, double-click -> Full Diff Tab.
func (a *App) wbChangeRowAt(c *ui.Context, repo *wbRepo, change gitread.FileChange, depth int, nested bool) {
	p := a.palette
	staged := change.Area == gitread.Staged
	selected := a.workbench != nil && a.workbench.mainView == wbViewPreviewDiff &&
		a.diffStage != nil && a.diffStage.change.Path == change.Path &&
		a.diffStage.change.Area == change.Area &&
		filepath.Clean(a.diffStage.project.Path) == filepath.Clean(repo.project.Path)

	row := ui.Row(c).Key("wb:" + repo.key() + ":" + fmt.Sprintf("%d:%s", change.Area, change.Path)).
		Height(wbRowHeight).PaddingStart(wbTreePad(depth)).PaddingEnd(4).Gap(wbTreeGap).Radius(6).AlignItems(ui.Center)
	hovered := row.Hovered()
	switch {
	case selected:
		row.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge).
			Shadow(0, 1, 3, 0, p.DrawerSelectedShadow)
	case hovered:
		row.Background(p.DrawerHover).Border(1, hexa(0x000000, 0))
	default:
		row.Border(1, hexa(0x000000, 0))
	}
	actionClicked := false
	row.Children(func() {
		wbTreeLeafSpacer(c)
		if change.Area == gitread.Conflicted {
			ui.Text(c, "!").FontSize(10).Bold().TextColor(p.Red).Width(16).TextAlign(ui.Center)
		} else {
			checked := staged
			box := ui.Checkbox(c, &checked, "")
			if box.Changed() {
				actionClicked = true
				if checked {
					a.wbStage(repo, change)
				} else {
					a.wbUnstage(repo, change)
				}
			}
		}
		ui.Text(c, markOf(change)).FontSize(badgeFont).Bold().TextColor(colorOf(p, change)).Width(11).TextAlign(ui.Center)
		if svg := FileIcon(change.Path, false, false, p.Dark); svg != nil {
			ui.Image(c, svg).Size(14, 14)
		}
		ui.Text(c, filepath.Base(change.Path)).FontSize(listItemFont).TextColor(p.Ink).MinWidth(0).MaxLines(1).Ellipsis("…").Tooltip(change.Path)
		if !nested {
			if dir := filepath.Dir(change.Path); dir != "." && dir != "" {
				ui.Text(c, dir).FontSize(badgeFont).TextColor(p.Faint).Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
			} else {
				ui.Spacer(c)
			}
		} else {
			ui.Spacer(c)
		}
		if hovered && change.Area != gitread.Conflicted {
			if change.Area != gitread.UntrackedArea {
				a.iconButton(c, "trash", t("回滚改动…", "Rollback…"), func() {
					actionClicked = true
					a.discardOne(repo.project, change)
				})
			}
			a.iconButton(c, "columns", t("在新标签打开全屏差异", "Open full diff tab"), func() {
				actionClicked = true
				a.wbSelectRepo(repo)
				a.openDiffWithChain(repo.project, change)
			})
		} else if change.Added != nil || change.Removed != nil {
			ui.Text(c, counts(change)).FontSize(badgeFont).TextColor(p.Faint)
		}
	})
	row.ContextMenu(func(m *ui.Menu) { a.wbChangeMenu(m, repo, change) })
	if !actionClicked && row.DoubleClicked() {
		a.wbSelectRepo(repo)
		a.openDiffWithChain(repo.project, change)
		return
	}
	if !actionClicked && row.Clicked() {
		a.wbSelectRepo(repo)
		a.openWBPreviewDiff(repo.project, change)
	}
}

// wbDetailsPane is the right column when no commit is selected or in fallback views.
func (a *App) wbDetailsPane(c *ui.Context) {
	p := a.palette
	repo := a.wbActiveRepo()
	if log := a.workbench.log; log != nil && log.selected >= 0 && log.selected < len(log.entries) {
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("提交详情", "Commit")).FontSize(12).Bold().TextColor(p.Ink)
				ui.Spacer(c)
			})
			ui.Box(c).Height(1).Background(p.Separator)
			a.wbCommitDetails(c, log)
		})
		return
	}
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("详情", "Details")).FontSize(12).Bold().TextColor(p.Ink)
			ui.Spacer(c)
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Scroll(c).Grow(1).MinHeight(0).Padding(10, 12).Children(func() {
			if repo == nil {
				ui.Text(c, t("选一个仓库。", "Choose a repository.")).FontSize(11).TextColor(p.Faint)
				return
			}
			ui.Column(c).Gap(10).Children(func() {
				ui.Text(c, repo.displayName()).FontSize(14).Bold().TextColor(p.Ink).MaxLines(2)
				if repo.branch != "" {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						if svg := Chrome("git-branch"); svg != nil {
							ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
						}
						ui.Text(c, repo.branch).FontSize(11).TextColor(p.Muted)
					})
				}
				ui.Text(c, shorten(repo.project.Path)).FontSize(10).TextColor(p.Faint).MaxLines(3).Ellipsis("…")
				ui.Box(c).Height(1).Background(p.Separator)
				staged, changed, untracked := wbAreaCounts(repo.changes)
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, t("变更", "Changes")).FontSize(10).LetterSpacing(0.4).TextColor(p.Muted)
					a.wbCountRow(c, t("已暂存", "Staged"), staged, p.Green)
					a.wbCountRow(c, t("未暂存", "Changes"), changed, p.Amber)
					a.wbCountRow(c, t("未跟踪", "Untracked"), untracked, p.Cyan)
				})
				ui.Box(c).Height(1).Background(p.Separator)
				ui.Text(c, t("快捷键", "Shortcuts")).FontSize(10).LetterSpacing(0.4).TextColor(p.Muted)
				ui.Text(c, "⌘Enter  "+t("提交已暂存更改", "Commit staged changes")).FontSize(10).TextColor(p.Faint)
				ui.Text(c, "⌘⇧Enter  "+t("提交并推送", "Commit and Push")).FontSize(10).TextColor(p.Faint)
				ui.Text(c, "⌘⇧K  "+t("推送预览弹窗", "Push Commits dialog")).FontSize(10).TextColor(p.Faint)
				ui.Text(c, "⌘T  "+t("更新项目 (多仓拉取)", "Update Project (Pull)")).FontSize(10).TextColor(p.Faint)
			})
		})
	})
}

func (a *App) wbCountRow(c *ui.Context, label string, count int, color ui.Color) {
	p := a.palette
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(6).Height(6).Radius(3).Background(color)
		ui.Text(c, label).FontSize(11).TextColor(p.Muted).Grow(1)
		ui.Text(c, fmt.Sprintf("%d", count)).FontSize(11).TextColor(p.Ink)
	})
}

func (a *App) wbActiveRepo() *wbRepo {
	st := a.workbench
	if st == nil {
		return nil
	}
	for _, repo := range st.repos {
		if filepath.Clean(repo.project.Path) == st.active {
			return repo
		}
	}
	if len(st.repos) > 0 {
		return st.repos[0]
	}
	return nil
}

func (a *App) wbStagedRepos() []*wbRepo {
	st := a.workbench
	if st == nil {
		return nil
	}
	var out []*wbRepo
	for _, repo := range st.repos {
		if repo.hasStaged() {
			out = append(out, repo)
		}
	}
	return out
}

func (a *App) wbCommitTargets() []*wbRepo {
	st := a.workbench
	if st == nil {
		return nil
	}
	if st.amend {
		if staged := a.wbStagedRepos(); len(staged) == 1 {
			return staged
		}
		if repo := a.wbActiveRepo(); repo != nil {
			return []*wbRepo{repo}
		}
		return nil
	}
	return a.wbStagedRepos()
}

// wbRepoPicker is kept for contexts that pick a single active repository.
func (a *App) wbRepoPicker(c *ui.Context) {
	repo := a.wbActiveRepo()
	name, branch := t("没有仓库", "No repository"), ""
	if repo != nil {
		name, branch = repo.displayName(), repo.branch
	}
	ui.Row(c).Padding(2, railGutter).Children(func() {
		a.wbRepoPickerRow(c, name, branch)
	})
}

func (a *App) wbRepoPickerRow(c *ui.Context, name, branch string) {
	p := a.palette
	st := a.workbench
	button := ui.Row(c).Height(24).FillWidth().MinWidth(0).Padding(0, 8).Gap(6).Radius(6).AlignItems(ui.Center).
		Background(p.Chip).Label(name)
	if button.Hovered() {
		button.Background(p.ChipHover)
	}
	button.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
		}
		ui.Text(c, name).FontSize(11).TextColor(p.Muted).Shrink(0).MaxLines(1)
		ui.Text(c, "·").FontSize(11).TextColor(p.Faint)
		if branch != "" {
			ui.Text(c, branch).Font(homeMonoFont).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		} else {
			ui.Text(c, t("无分支", "No branch")).FontSize(11).TextColor(p.Faint).Grow(1).MaxLines(1)
		}
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
		}
	})
	if button.Clicked() {
		st.repoMenuOpen = !st.repoMenuOpen
	}
	ui.Popover(c, button, &st.repoMenuOpen, func() {
		ui.Scroll(c).MaxHeight(320).Children(func() {
			ui.Column(c).Padding(4).Gap(2).MinWidth(220).Children(func() {
				for _, item := range st.repos {
					r := item
					row := ui.Row(c).Height(28).Padding(0, 6).Gap(6).Radius(6).AlignItems(ui.Center).Label(r.displayName())
					switch {
					case filepath.Clean(r.project.Path) == st.active:
						row.Background(p.SelectedRow)
					case row.Hovered():
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Text(c, r.displayName()).FontSize(12).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
						if r.branch != "" {
							ui.Text(c, r.branch).FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
						}
						if n := len(r.changes); n > 0 {
							ui.Text(c, fmt.Sprintf("%d", n)).FontSize(10).TextColor(p.Muted)
						}
					})
					if row.Clicked() {
						st.repoMenuOpen = false
						a.wbSelectRepo(r)
					}
				}
			})
		})
	})
}

func wbAreaCounts(changes []gitread.FileChange) (staged, changed, untracked int) {
	for _, change := range changes {
		switch change.Area {
		case gitread.Staged:
			staged++
		case gitread.Unstaged:
			changed++
		case gitread.UntrackedArea:
			untracked++
		}
	}
	return staged, changed, untracked
}

func wbStagedCount(repos []*wbRepo) int {
	count := 0
	for _, repo := range repos {
		for _, change := range repo.changes {
			if change.Area == gitread.Staged {
				count++
			}
		}
	}
	return count
}

func wbPathsOf(changes []gitread.FileChange) []string {
	seen := map[string]bool{}
	var paths []string
	for _, ch := range changes {
		if !seen[ch.Path] {
			seen[ch.Path] = true
			paths = append(paths, ch.Path)
		}
	}
	return paths
}

func (a *App) wbStage(repo *wbRepo, change gitread.FileChange) {
	a.wbStagePaths(repo, []string{change.Path})
}

func (a *App) wbUnstage(repo *wbRepo, change gitread.FileChange) {
	a.wbUnstagePaths(repo, []string{change.Path})
}

func (a *App) wbStagePaths(repo *wbRepo, paths []string) {
	if len(paths) == 0 {
		return
	}
	a.wbWrite(repo, t("暂存失败", "Staging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Stage(ctx, repo.project.Path, paths)
	})
}

func (a *App) wbUnstagePaths(repo *wbRepo, paths []string) {
	if len(paths) == 0 {
		return
	}
	a.wbWrite(repo, t("取消暂存失败", "Unstaging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Unstage(ctx, repo.project.Path, paths)
	})
}

func (a *App) wbStageAll(repo *wbRepo, area gitread.Area) {
	paths := wbPathsInArea(repo.changes, area)
	a.wbStagePaths(repo, paths)
}

func (a *App) wbUnstageAll(repo *wbRepo) {
	paths := wbPathsInArea(repo.changes, gitread.Staged)
	a.wbUnstagePaths(repo, paths)
}

// wbStageAllRepos stages all unstaged and untracked files across every repo in scope.
func (a *App) wbStageAllRepos() {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	type task struct {
		path  string
		files []string
	}
	var tasks []task
	for _, repo := range st.repos {
		var paths []string
		paths = append(paths, wbPathsInArea(repo.changes, gitread.Unstaged)...)
		paths = append(paths, wbPathsInArea(repo.changes, gitread.UntrackedArea)...)
		if len(paths) > 0 {
			tasks = append(tasks, task{path: repo.project.Path, files: paths})
		}
	}
	if len(tasks) == 0 {
		return
	}
	st.busy = true
	st.status = t("正在全部暂存…", "Staging all…")
	st.statusErr = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			for _, tk := range tasks {
				if e := writer.Stage(ctx, tk.path, tk.files); e != nil && err == nil {
					err = e
				}
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("暂存失败：", "Staging failed: ") + err.Error()
				st.statusErr = true
			} else {
				st.status = ""
				st.statusErr = false
			}
			a.refreshWorkbench()
		})
	}()
}

// wbUnstageAllRepos unstages all staged files across every repo in scope.
func (a *App) wbUnstageAllRepos() {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	type task struct {
		path  string
		files []string
	}
	var tasks []task
	for _, repo := range st.repos {
		if paths := wbPathsInArea(repo.changes, gitread.Staged); len(paths) > 0 {
			tasks = append(tasks, task{path: repo.project.Path, files: paths})
		}
	}
	if len(tasks) == 0 {
		return
	}
	st.busy = true
	st.status = t("正在取消全部暂存…", "Unstaging all…")
	st.statusErr = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			for _, tk := range tasks {
				if e := writer.Unstage(ctx, tk.path, tk.files); e != nil && err == nil {
					err = e
				}
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("取消暂存失败：", "Unstaging failed: ") + err.Error()
				st.statusErr = true
			} else {
				st.status = ""
				st.statusErr = false
			}
			a.refreshWorkbench()
		})
	}()
}

// wbOperationBanner is the strip a paused merge, rebase, cherry-pick or revert
// puts above its repository's files.
func (a *App) wbOperationBanner(c *ui.Context, repo *wbRepo) {
	p := a.palette
	op := repo.op
	ui.Row(c).Height(26).Padding(0, 6).Gap(4).Radius(4).Background(hexaAlpha(p.Amber, 0.14)).AlignItems(ui.Center).Children(func() {
		title := repo.displayName() + " · " + wbOperationTitle(op)
		ui.Text(c, title).FontSize(9.5).Bold().TextColor(p.Amber).Grow(1).MaxLines(1).Ellipsis("…")
		if ui.Button(c, t("继续", "Continue")).FontSize(9).Height(18).Clicked() {
			a.workbench.abortAt = ""
			a.wbOperation(repo, "continue")
		}
		if op.Kind != gitread.OperationMerge {
			if ui.Button(c, t("跳过", "Skip")).FontSize(9).Height(18).Clicked() {
				a.workbench.abortAt = ""
				a.wbOperation(repo, "skip")
			}
		}
		key := repo.key()
		label := t("中止", "Abort")
		if a.workbench.abortAt == key {
			label = t("确认中止", "Confirm")
		}
		if ui.Button(c, label).FontSize(9).Height(18).Clicked() {
			if a.workbench.abortAt != key {
				a.workbench.abortAt = key
				a.workbench.status = t("再点一次中止，操作中的进度会丢失。", "Click Abort again; the operation's progress will be lost.")
				a.workbench.statusErr = true
				return
			}
			a.workbench.abortAt = ""
			a.wbOperation(repo, "abort")
		}
	})
}

func wbOperationTitle(op gitread.Operation) string {
	var label string
	switch op.Kind {
	case gitread.OperationMerge:
		label = t("合并中", "Merging")
	case gitread.OperationRebase:
		label = t("变基中", "Rebasing")
	case gitread.OperationCherryPick:
		label = t("拣选中", "Cherry-picking")
	case gitread.OperationRevert:
		label = t("还原中", "Reverting")
	default:
		return t("操作中", "In progress")
	}
	if op.Kind == gitread.OperationRebase && op.Total > 0 {
		label += fmt.Sprintf(" %d/%d", op.Step, op.Total)
	}
	return label
}

func (a *App) wbOperation(repo *wbRepo, step string) {
	if repo.op.Kind == "" {
		return
	}
	failure := t("操作失败", "Operation failed")
	a.wbWrite(repo, failure, func(ctx context.Context, writer *gitwrite.Writer) error {
		switch step {
		case "continue":
			_, err := writer.OperationContinue(ctx, repo.project.Path, repo.op.Kind)
			return err
		case "skip":
			_, err := writer.OperationSkip(ctx, repo.project.Path, repo.op.Kind)
			return err
		case "abort":
			_, err := writer.OperationAbort(ctx, repo.project.Path, repo.op.Kind)
			return err
		}
		return nil
	})
}

func (a *App) wbChangeMenu(m *ui.Menu, repo *wbRepo, change gitread.FileChange) {
	if change.Area == gitread.Conflicted {
		if m.Item(t("三方合并对比…", "3-Way Merge…")).Chosen() {
			a.openWBConflictModal(repo, change)
		}
		if m.Item(t("保留我方版本", "Keep Ours")).Chosen() {
			a.wbResolve(repo, change, gitwrite.Ours)
		}
		if m.Item(t("保留对方版本", "Keep Theirs")).Chosen() {
			a.wbResolve(repo, change, gitwrite.Theirs)
		}
		if m.Item(t("标记为已解决", "Mark Resolved")).Chosen() {
			a.wbStage(repo, change)
		}
		return
	}
	if m.Item(t("在右侧预览差异", "Preview Diff")).Chosen() {
		a.wbSelectRepo(repo)
		a.openWBPreviewDiff(repo.project, change)
	}
	if m.Item(t("在新标签打开全屏差异", "Open Full Diff Tab")).Chosen() {
		a.wbSelectRepo(repo)
		a.openDiffWithChain(repo.project, change)
	}
	full := filepath.Join(repo.project.Path, change.Path)
	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		if m.Item(t("跳转源文件", "Jump to Source")).Chosen() {
			a.openPreviewAt(repo.project.ID, change.Path, 0)
		}
	}
	if m.Item(t("在文件管理器中显示", "Reveal in File Manager")).Chosen() {
		mygo.Shell.ShowItemInFolder(full)
	}
	m.Separator()
	if change.Area == gitread.Staged {
		if m.Item(t("取消暂存", "Unstage")).Chosen() {
			a.wbUnstage(repo, change)
		}
	} else {
		if m.Item(t("暂存", "Stage")).Chosen() {
			a.wbStage(repo, change)
		}
	}
	if m.Item(t("贮藏此仓库改动…", "Stash Repo Changes…")).Chosen() {
		a.openWBStashModalFor(repo)
	}
	if change.Area != gitread.UntrackedArea {
		m.Separator()
		label := t("回滚改动…", "Rollback Changes…")
		if change.Area == gitread.Staged {
			label = t("丢弃暂存的改动…", "Discard Staged Changes…")
		}
		if m.Item(label).Chosen() {
			a.discardOne(repo.project, change)
		}
	}
}

func (a *App) wbResolve(repo *wbRepo, change gitread.FileChange, side gitwrite.ConflictSide) {
	a.wbWrite(repo, t("解决冲突失败", "Resolving the conflict failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.ResolveConflict(ctx, repo.project.Path, change.Path, side)
	})
}

// wbFetchAllRepos concurrently fetches every repository in the current scope.
func (a *App) wbFetchAllRepos() {
	st := a.workbench
	if st == nil || st.busy || len(st.repos) == 0 {
		return
	}
	repos := append([]*wbRepo(nil), st.repos...)
	st.busy = true
	st.status = fmt.Sprintf(t("正在抓取 %d 个仓库…", "Fetching %d repositories…"), len(repos))
	st.statusErr = false
	timeout := a.wbNetworkTimeout()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		writer, err := a.gitWriter()
		var failed []string
		var firstErr error
		if err != nil {
			firstErr = err
		} else {
			sem := make(chan struct{}, 4)
			var mu sync.Mutex
			var wg sync.WaitGroup
			for _, repo := range repos {
				wg.Add(1)
				go func(r *wbRepo) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					if ferr := writer.FetchAll(ctx, r.project.Path); ferr != nil {
						mu.Lock()
						failed = append(failed, r.displayName())
						if firstErr == nil {
							firstErr = ferr
						}
						mu.Unlock()
					}
				}(repo)
			}
			wg.Wait()
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if firstErr != nil {
				st.status = t("抓取失败：", "Fetch failed: ") + wbNetworkError(firstErr)
				if len(failed) > 0 {
					st.status += " (" + strings.Join(failed, ", ") + ")"
				}
				st.statusErr = true
			} else {
				st.status = fmt.Sprintf(t("已完成 %d 个仓库的抓取。", "Fetched %d repositories."), len(repos))
				st.statusErr = false
			}
			a.refreshWorkbench()
		})
	}()
}

// wbNetwork fetches, pulls or pushes the active repository (single-repo fallback).
func (a *App) wbNetwork(kind string) {
	switch kind {
	case "fetch":
		a.wbFetchAllRepos()
	case "pull":
		a.openWBUpdateModal()
	case "push":
		a.openWBPushModal(nil)
	}
}

func wbNetworkError(err error) string {
	switch {
	case errors.Is(err, gitwrite.ErrNoUpstream):
		return t("当前分支没有上游，先发布分支。", "This branch has no upstream; publish it first.")
	case errors.Is(err, gitwrite.ErrNonFastForward):
		return t("远程有本地没有的提交，先拉取。", "The remote has commits you do not; pull first.")
	case errors.Is(err, gitwrite.ErrAuthFailed):
		return t("认证失败，检查凭据或 SSH 密钥。", "Authentication failed; check credentials or the SSH key.")
	case errors.Is(err, gitwrite.ErrNetwork):
		return t("网络不可达，稍后重试。", "The remote is unreachable; try again later.")
	case errors.Is(err, gitwrite.ErrDirtyWorktree):
		return t("工作区有未提交的改动，先提交或开启 Autostash。", "Commit your changes or enable Autostash.")
	}
	return err.Error()
}

func wbPathsInArea(changes []gitread.FileChange, area gitread.Area) []string {
	var paths []string
	for _, change := range changes {
		if change.Area == area {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

func (a *App) wbWrite(repo *wbRepo, failure string, run func(context.Context, *gitwrite.Writer) error) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	st.busy = true
	st.status = ""
	st.statusErr = false
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			err = run(ctx, writer)
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = failure + t("：", ": ") + err.Error()
				st.statusErr = true
				return
			}
			st.status = ""
			st.statusErr = false
			a.refreshWorkbench()
		})
	}()
}

// wbCommitAll is kept as an alias for wbCommit(false).
func (a *App) wbCommitAll() {
	a.wbCommit(false)
}

// wbCommit commits every repository with staged files (or active repo for amend).
// When andPush is true, it opens the IDEA Push Commits dialog pre-selecting all
// successfully committed repositories.
func (a *App) wbCommit(andPush bool) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	targets := a.wbCommitTargets()
	a.wbCommitRepos(targets, andPush)
}

func (a *App) wbCommitRepos(targets []*wbRepo, andPush bool) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	message := strings.TrimSpace(st.draft)
	if message == "" {
		st.status = t("先写提交信息。", "Write a commit message first.")
		st.statusErr = true
		return
	}
	if len(targets) == 0 && !st.amend {
		st.status = t("还没有暂存任何内容。", "Nothing staged yet.")
		st.statusErr = true
		return
	}
	for _, repo := range targets {
		if repo.hasConflicts() {
			st.status = fmt.Sprintf(t("%s 存在未解决的冲突，请先解决。", "%s has unresolved conflicts; resolve them first."), repo.displayName())
			st.statusErr = true
			return
		}
	}
	st.busy = true
	st.status = fmt.Sprintf(t("正在提交 %d 个仓库…", "Committing in %d repositories…"), len(targets))
	st.statusErr = false
	st.failedRepos = nil
	st.failedMsg = ""
	amend, signOff := st.amend, st.signOff

	go func(targets []*wbRepo) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var committedKeys []string
		var committedLabels []string
		var failed []*wbRepo
		var failedNames []string
		var firstErr error

		if err == nil {
			for _, repo := range targets {
				res, commitErr := writer.CommitWith(ctx, repo.project.Path, gitwrite.CommitOptions{
					Message: message,
					Amend:   amend,
					SignOff: signOff,
				})
				if commitErr != nil {
					failed = append(failed, repo)
					failedNames = append(failedNames, repo.displayName())
					if firstErr == nil {
						firstErr = commitErr
					}
					continue
				}
				committedKeys = append(committedKeys, repo.key())
				label := repo.displayName()
				if res.Hash != "" {
					label += " (" + wbShortHash(res.Hash) + ")"
				}
				committedLabels = append(committedLabels, label)
			}
		} else {
			firstErr = err
			failed = targets
		}

		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			// Record message in history (deduplicated, newest first, max 20).
			if len(committedKeys) > 0 {
				nextHist := []string{message}
				for _, prev := range st.commitHistory {
					if prev != message && len(nextHist) < 20 {
						nextHist = append(nextHist, prev)
					}
				}
				st.commitHistory = nextHist
			}
			switch {
			case len(failed) == 0:
				st.draft = ""
				st.amend = false
				st.status = t("已提交：", "Committed: ") + strings.Join(committedLabels, " · ")
				st.statusErr = false
			case len(committedKeys) == 0:
				st.status = t("提交失败：", "Commit failed: ") + firstErr.Error()
				st.statusErr = true
			default:
				st.failedRepos = failed
				st.failedMsg = fmt.Sprintf(t("%d 个仓库已提交，%d 个失败（%s）：%s",
					"%d committed, %d failed (%s): %s"),
					len(committedKeys), len(failed), strings.Join(failedNames, ", "), firstErr.Error())
				st.status = ""
				st.statusErr = true
			}
			a.refreshWorkbench()
			if andPush && len(committedKeys) > 0 {
				a.openWBPushModal(committedKeys)
			}
		})
	}(targets)
}
