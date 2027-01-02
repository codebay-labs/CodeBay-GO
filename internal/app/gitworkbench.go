package app

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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
	changes     []protocol.GitFileChange
	op          protocol.GitOperation
	remotes     []protocol.GitRemote
	stashes     []protocol.GitStash
	loading     bool
	loaded      bool
	err         string
	// stageSeq bumps on every optimistic stage/unstage for this repo; a
	// background status read only replaces changes while its sequence matches.
	stageSeq uint64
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
func (r *wbRepo) repoColor(p Palette) s.Color {
	colors := []s.Color{p.Brand, p.Cyan, p.Purple, p.Gold, p.Green, p.Amber}
	h := fnv.New32a()
	_, _ = h.Write([]byte(r.key()))
	return colors[int(h.Sum32())%len(colors)]
}

func (r *wbRepo) hasStaged() bool {
	for _, ch := range r.changes {
		if ch.Area == protocol.GitAreaStaged {
			return true
		}
	}
	return false
}

func (r *wbRepo) hasConflicts() bool {
	for _, ch := range r.changes {
		if ch.Area == protocol.GitAreaConflicted {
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
	// allRepos is every checkout discovered in the active workspace project;
	// repos is the slice after applying the folder and checkout filters.
	allRepos     []*wbRepo
	singleRepo   string
	changedOnly  bool
	scanErr      string
	folderGroup  string // "" = all repos, or a second-level folder under the workspace root
	repos        []*wbRepo
	active       string
	repoMenuOpen bool

	// Tree display state for the left Commit panel.
	treeRevision    int
	treeMode        bool
	treeScroll      ui.ScrollState
	collapsedGroups map[string]bool
	collapsedRepos  map[string]bool
	collapsedDirs   map[string]bool

	// Main canvas sub-view (Log / Preview Diff / Stash / Branches).
	mainView int

	// Commit form state.
	draft            string
	amend            bool
	signOff          bool
	commitHistory    []string
	historyMenuOpen  bool
	commitOptsOpen   bool
	commitReviewOpen bool
	aiBusy           bool

	// Status, busy state, and partial-failure recovery for multi-repo commits.
	status       string
	statusErr    bool
	busy         bool
	stageMu      sync.Mutex
	stagePending int // Outstanding optimistic index writes; commit only after they settle.
	abortAt      string
	review       map[string]*wbReviewEntry
	failedRepos  map[string]bool
	failedMsg    string

	loading    bool
	loaded     bool
	generation int
	scopeKey   string
	scanCancel context.CancelFunc
	logCancel  context.CancelFunc

	commitWidth  float32
	detailsWidth float32
	widthKnown   bool
	widthSaved   [2]float32
	widthShown   [2]float32

	// Popovers & dialogs.
	branchesMenuOpen bool
	branchesQuery    string
	// Project filter keys for the Branches popover and Stash Manager; empty
	// means all repositories.
	branchesRepoFilter string
	stashRepoFilter    string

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
	stashDrop     string
}

// openWorkbench shows the workbench, or brings it back to the front.
func (a *App) openWorkbench() {
	if a.workbench == nil {
		a.workbench = &workbench{
			changedOnly:     true,
			folderGroup:     settingsString(a.settingsValues, "git", "folderGroup"),
			mainView:        wbViewPreviewDiff,
			treeMode:        false,
			treeScroll:      *ui.NewScrollState(),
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
	if st := a.workbench; st != nil {
		if st.scanCancel != nil {
			st.scanCancel()
		}
		if st.logCancel != nil {
			st.logCancel()
		}
	}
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

func (a *App) wbSaveWidths() {
	c := ui.Current()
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
		c.After(dockSaveDelay, a.wbSaveWidths)
		return
	}
	st.widthSaved = now
	a.persistGitSettings(map[string]any{
		"commitWidth":  float64(now[0]),
		"detailsWidth": float64(now[1]),
	})
}

func (a *App) persistGitSettings(values map[string]any) {
	if !a.daemonAvailable() {
		return
	}
	latest, err := a.patchSettingsNow(settingsPatch([]string{"git"}, values))
	if err != nil {
		a.err = err.Error()
		return
	}
	a.setSettingsValues(latest)
}

func (a *App) wbLogPageSize() int {
	size := settingsInt(a.settingsValues, gitDefaultLogLimit, "git", "logPageSize")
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

// wbRepoFolderGroup returns the second-level folder under workspaceRoot that
// holds repoPath, or "" when the repository is not inside a child folder.
// A repo directly under the workspace root (workspace/solo) has no group;
// workspace/backend/api-service belongs to "backend".
func wbRepoFolderGroup(workspaceRoot, repoPath string) string {
	if strings.TrimSpace(workspaceRoot) == "" || strings.TrimSpace(repoPath) == "" {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(workspaceRoot), filepath.Clean(repoPath))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) >= 2 && parts[0] != "" && parts[0] != "." && parts[0] != ".." {
		return parts[0]
	}
	return ""
}

// wbFolderGroupInfo is one second-level folder group in the workbench's
// repository switcher, with its aggregate state.
type wbFolderGroupInfo struct {
	name    string
	repos   int
	changes int
	ahead   int
	behind  int
}

// wbWorkspaceRoot is the active project's root, the anchor for folder groups.
func (a *App) wbWorkspaceRoot() string {
	if project, ok := a.project(a.activeProject); ok {
		return filepath.Clean(project.Path)
	}
	return ""
}

// wbFolderGroups collects the unique second-level folder groups in allRepos,
// sorted case-insensitively.
func (a *App) wbFolderGroups() []wbFolderGroupInfo {
	st := a.workbench
	if st == nil {
		return nil
	}
	root := a.wbWorkspaceRoot()
	byName := map[string]*wbFolderGroupInfo{}
	for _, repo := range st.allRepos {
		if repo == nil {
			continue
		}
		name := wbRepoFolderGroup(root, repo.project.Path)
		if name == "" {
			continue
		}
		info := byName[name]
		if info == nil {
			info = &wbFolderGroupInfo{name: name}
			byName[name] = info
		}
		info.repos++
		info.changes += len(repo.changes)
		info.ahead += repo.ahead
		info.behind += repo.behind
	}
	out := make([]wbFolderGroupInfo, 0, len(byName))
	for _, info := range byName {
		out = append(out, *info)
	}
	sort.Slice(out, func(i, j int) bool {
		li, lj := strings.ToLower(out[i].name), strings.ToLower(out[j].name)
		if li == lj {
			return out[i].name < out[j].name
		}
		return li < lj
	})
	return out
}

// wbApplyFolderGroup filters allRepos into repos for the selected folder group
// without touching disk. A group that no longer exists falls back to all repos.
func (a *App) wbApplyFolderGroup() {
	st := a.workbench
	if st == nil {
		return
	}
	if st.allRepos == nil && len(st.repos) > 0 {
		st.allRepos = st.repos
	}
	if st.folderGroup == "" {
		st.repos = st.allRepos
	} else {
		root := a.wbWorkspaceRoot()
		filtered := make([]*wbRepo, 0, len(st.allRepos))
		for _, repo := range st.allRepos {
			if repo != nil && wbRepoFolderGroup(root, repo.project.Path) == st.folderGroup {
				filtered = append(filtered, repo)
			}
		}
		if len(filtered) == 0 {
			st.folderGroup = ""
			st.repos = st.allRepos
		} else {
			st.repos = filtered
		}
	}
	if st.singleRepo != "" {
		candidates := st.repos
		st.repos = nil
		for _, r := range candidates {
			if r != nil && r.key() == st.singleRepo {
				st.repos = []*wbRepo{r}
				break
			}
		}
	}
	if len(st.repos) == 0 {
		return
	}
	for _, repo := range st.repos {
		if repo != nil && filepath.Clean(repo.project.Path) == st.active {
			return
		}
	}
	for _, repo := range st.repos {
		if repo != nil {
			st.active = filepath.Clean(repo.project.Path)
			return
		}
	}
}

// wbSetFolderGroup switches the visible repository set to one second-level
// folder group (or all repos when group is ""), instantly and without a rescan.
func (a *App) wbSetFolderGroup(group string) {
	a.wbSetScope(group, "")
}

func (a *App) wbSetScope(group, key string) {
	st := a.workbench
	if st == nil {
		return
	}
	if st.singleRepo != key || st.folderGroup != group {
		st.clearCommitReview()
		st.commitReviewOpen = false
		st.amend = false
	}
	st.singleRepo = key
	st.folderGroup = group
	st.scopeMenuOpen = false
	a.wbApplyFolderGroup()
	a.persistGitSettings(map[string]any{"folderGroup": st.folderGroup})
	if st.logCancel != nil {
		st.logCancel()
	}
	st.log = nil
	st.logGeneration++
	st.treeRevision++
	a.refreshModel()
	if st.loaded && len(st.repos) > 0 {
		a.ensureWorkbenchLog()
	}
}

// wbRepoProjects lists the seed projects for the active workspace project:
// its worktree group children when it has them, otherwise the project itself.
func (a *App) wbRepoProjects() []projects.Project {
	project, ok := a.project(a.activeProject)
	if !ok {
		return nil
	}
	if children := a.worktreeGroupChildren(project); len(children) > 0 {
		return children
	}
	return []projects.Project{project}
}

// refreshWorkbench rereads every repository the scope covers, off the main
// thread, including upstream ahead/behind counts, operations, remotes, and stashes.
func (a *App) refreshWorkbench() {
	st := a.workbench
	if st == nil {
		return
	}
	seeds := a.wbRepoProjects()
	reposCacheKey := wbReposCacheKey(wbScopeWorkspace, seeds)
	if st.loading && st.scopeKey == reposCacheKey {
		return
	}
	if st.scanCancel != nil {
		st.scanCancel()
	}
	scopeChanged := st.scopeKey != "" && st.scopeKey != reposCacheKey
	if scopeChanged {
		if st.logCancel != nil {
			st.logCancel()
		}
		st.log = nil
		st.logGeneration++
		st.allRepos = nil
		st.repos = nil
		st.loaded = false
		st.folderGroup = ""
		st.singleRepo = ""
		st.clearCommitReview()
		st.commitReviewOpen = false
		st.active = ""
	}
	st.scanErr = ""
	st.scopeKey = reposCacheKey
	st.generation++
	generation := st.generation
	hasRemote := wbSeedsHaveRemote(seeds)
	cold := !st.loaded
	hydrate := cold && hasRemote
	st.loading = true
	if !st.loaded {
		st.allRepos = make([]*wbRepo, 0, len(seeds))
		for _, project := range seeds {
			st.allRepos = append(st.allRepos, &wbRepo{project: project, loading: true})
		}
		st.repos = st.allRepos
	}
	a.refreshModel()
	if st.active == "" && len(seeds) > 0 {
		st.active = filepath.Clean(seeds[0].Path)
	}
	ctx, cancel := context.WithTimeout(backgroundGit(context.Background()), 90*time.Second)
	st.scanCancel = cancel
	taskID := a.startBgTask(
		t("扫描 Git 仓库", "Scanning Git repositories"),
		fmt.Sprintf(t("正在扫描 %d 个目录", "Scanning %d folders"), len(seeds)),
		0, cancel,
		withBgTaskQuietDone(),
	)
	go func(seeds []projects.Project) {
		defer cancel()
		if hydrate {
			if cached, ok := a.wbLoadCachedRepos(reposCacheKey); ok {
				a.post(func() {
					if a.workbench != st || st.generation != generation || ctx.Err() != nil || st.loaded {
						return
					}
					st.allRepos = cached
					st.loaded = true
					a.wbApplyFolderGroup()
					st.treeRevision++
					a.ensureWorkbenchLog()
				})
			}
		}
		var progressDone atomic.Int64
		var scanErrMu sync.Mutex
		var scanErr error
		failedHosts := map[string]bool{}
		hostFailed := func(host string) bool {
			scanErrMu.Lock()
			defer scanErrMu.Unlock()
			return host != "" && failedHosts[host]
		}
		failHost := func(host string, err error) bool {
			scanErrMu.Lock()
			defer scanErrMu.Unlock()
			if host == "" || !hostScanUnavailable(err) {
				return false
			}
			if failedHosts[host] {
				return true
			}
			failedHosts[host] = true
			if scanErr == nil {
				scanErr = fmt.Errorf("SSH %s: %w", host, err)
			}
			return false
		}
		recordScanErr := func(err error) {
			if err == nil {
				return
			}
			scanErrMu.Lock()
			if scanErr == nil {
				scanErr = err
			}
			scanErrMu.Unlock()
		}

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
			if ctx.Err() != nil {
				break
			}
			if hostFailed(seed.Remote) {
				continue
			}
			if discovered, derr := a.wbDiscoverRepos(ctx, seed); derr == nil && len(discovered) > 0 {
				for _, d := range discovered {
					addProject(d)
				}
			} else if derr != nil && hostScanUnavailable(derr) {
				failHost(seed.Remote, derr)
				recordScanErr(derr)
				a.updateBgTask(taskID, seed.Remote, 0, 0, fmt.Sprintf("SSH %s: %v", seed.Remote, derr))
			} else {
				addProject(seed)
			}
		}

		a.updateBgTask(taskID, fmt.Sprintf(t("已发现 %d 个仓库", "Found %d repositories"), len(list)), 0, len(list), "")
		// Bound concurrency to 4 parallel git scans so large multi-project scopes stay snappy.
		sem := make(chan struct{}, 4)
		out := make([]*wbRepo, len(list))
		var partialMu sync.Mutex
		var lastPublish time.Time
		var wg sync.WaitGroup
		for i, project := range list {
			wg.Add(1)
			go func(i int, project projects.Project) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()
				repo := &wbRepo{project: project, loaded: true}
				repoName := project.Name
				if repoName == "" {
					repoName = filepath.Base(project.Path)
				}
				var repoErr error
				skipped := false
				defer func() {
					partialMu.Lock()
					out[i] = repo
					var partial []*wbRepo
					if cold && repo != nil && repo.root != "" && time.Since(lastPublish) >= 250*time.Millisecond {
						lastPublish = time.Now()
						for _, value := range out {
							if value != nil && value.root != "" {
								partial = append(partial, value)
							}
						}
					}
					partialMu.Unlock()
					if len(partial) > 0 {
						a.post(func() {
							if a.workbench != st || st.generation != generation || !st.loading || st.loaded {
								return
							}
							st.allRepos = partial
							a.wbApplyFolderGroup()
							st.treeRevision++
						})
					}
					if repo != nil && repo.root != "" {
						repoName = filepath.Base(repo.root)
					}
					n := int(progressDone.Add(1))
					line := fmt.Sprintf("[%s] ✓ %s", repoName, t("已扫描", "Scanned"))
					if repoErr != nil {
						line = fmt.Sprintf("[%s] ✗ %s", repoName, repoErr.Error())
					}
					if skipped {
						line = ""
					}
					a.updateBgTask(taskID, repoName, n, len(list), line)
				}()
				if hostFailed(project.Remote) {
					repo = nil
					skipped = true
					return
				}
				gateway := a.gitForProject(project)
				status, err := gateway.ReadStatus(ctx, project.Path)
				if err != nil {
					if gitReasonIs(err, protocol.GitReasonNotRepository) || strings.Contains(err.Error(), "not a repository") {
						repo = nil
					} else {
						repo.err = err.Error()
						repoErr = err
						if hostScanUnavailable(err) {
							skipped = failHost(project.Remote, err)
							repo = nil
						}
						recordScanErr(err)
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
				if op, opErr := gateway.Operation(ctx, project.Path); opErr == nil {
					repo.op = op
				}
				if remotes, remErr := gateway.Remotes(ctx, status.RepositoryRoot); remErr == nil {
					repo.remotes = remotes
				}
				if stashes, sErr := gateway.StashList(ctx, status.RepositoryRoot); sErr == nil {
					repo.stashes = stashes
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
		if hasRemote && len(out) > 0 && ctx.Err() == nil {
			a.wbSaveCachedRepos(reposCacheKey, out)
		}
		scanErrMu.Lock()
		firstScanErr := scanErr
		scanErrMu.Unlock()
		status := bgTaskDone
		summary, errText, hostReason := "", "", ""
		switch {
		case ctx.Err() == context.Canceled:
			status = bgTaskCanceled
			summary = t("已取消扫描。", "Scan canceled.")
		case ctx.Err() != nil:
			status = bgTaskFailed
			errText = ctx.Err().Error()
			if hasRemote {
				hostReason = hostOperationReason(ctx.Err())
			}
		case firstScanErr != nil:
			status = bgTaskFailed
			errText = firstScanErr.Error()
			if hasRemote {
				hostReason = hostOperationReason(firstScanErr)
			}
		default:
			summary = fmt.Sprintf(t("已扫描 %d 个仓库", "Scanned %d repositories"), len(out))
		}
		a.finishBgTask(taskID, status, summary, errText, hostReason)
		scanAborted := ctx.Err() != nil
		a.post(func() {
			if a.workbench != st || st.generation != generation {
				return
			}
			st.loading = false
			st.scanCancel = nil
			st.scanErr = errText
			if scanAborted && st.scanErr == "" {
				st.scanErr = summary
			}
			if scanAborted || (len(out) == 0 && firstScanErr != nil && st.loaded) {
				// A failed/canceled cold load must not become a new scan on every render.
				st.loaded = true
				if firstScanErr != nil {
					st.status = firstScanErr.Error()
					st.statusErr = true
				}
				return
			}
			first := !st.loaded
			st.allRepos = out
			st.loaded = true
			a.wbApplyFolderGroup()
			st.treeRevision++
			if first && a.mode() == protocol.WorkspaceGit && st.mainView == wbViewPreviewDiff && a.diffStage == nil && !a.diffPending {
				if chain := a.wbWorkingDiffChain(); len(chain) > 0 {
					a.openWBPreviewDiff(chain[0].project, chain[0].change)
				}
			}
			// Reload log to stay in sync after writes/refreshes.
			if st.log == nil {
				a.ensureWorkbenchLog()
			} else {
				a.reloadWorkbenchLog()
			}
		})
	}(seeds)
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
		st.treeScroll = *ui.NewScrollState()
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
func (a *App) wbScopeHeader() {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	p := a.palette
	ui.Row().Style(s.Height(44), s.Padding(3, 12), s.Gap(5), s.Align(s.Center)).Children(func() {
		panelSearchRow(p, func() {
			ui.TextInput(bindUI(&a.gitSearch)).Placeholder(t("搜索变更文件", "Search changed files")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.Background(s.Transparent), s.BorderWidth(0))
		}).Style(s.Grow(1), s.MinWidth(0), s.Height(32))
		menu := a.headerButton("settings-2", t("Git 选项", "Git options"), false, nil)
		a.desktopActionPopoverWith(menu, t("查看设置", "View settings"), 270, ui.SideBottom, func() {
			watchUI(func() string {
				return fmt.Sprintf("%t|%s|%s|%d", st.treeMode, st.folderGroup, st.singleRepo, st.treeRevision)
			}, func(string) {
				a.wbScopeChoices()
				layout := t("扁平列表", "Flat list")
				if st.treeMode {
					layout = t("目录树", "Directory tree")
				}
				a.desktopSettingChoice(t("文件布局", "File layout"), layout, func(m *ui.Menu) {
					for _, tree := range []bool{true, false} {
						tree := tree
						label := t("扁平列表", "Flat list")
						if tree {
							label = t("目录树", "Directory tree")
						}
						m.Item(label).Checked(st.treeMode == tree).OnClick(func() { st.treeMode = tree; st.treeRevision++; a.refreshModel() })
					}
				})
			})
		}, func() []desktopAction {
			acts := []desktopAction{
				{icon: "fold-all", label: t("全部折叠 / 展开", "Collapse / Expand all"), run: a.wbToggleCollapseAll},

				{separator: true},
				{icon: "rotate-back", label: t("回滚改动…", "Rollback changes…"), danger: true, run: func() { a.openWBRollbackModal(nil, "") }},
				{icon: "tray-outline", label: t("贮藏改动…", "Stash changes…"), run: a.openWBStashModal},
				{icon: "refresh", label: t("刷新全部仓库 (⌘R)", "Refresh all repositories (⌘R)"), run: a.refreshWorkbench},
			}
			if pr, ok := a.project(a.activeProject); ok {
				acts = append(acts, desktopAction{icon: "gear", label: t("指定 Git 仓库…", "Configure Git repos…"), run: func() { a.beginProjectSettings(pr) }})
			}
			return append(a.wbBatchActions(), acts...)
		})

	})
	a.studioTabs()
	ui.Row().Style(s.Height(30), s.Padding(0, 12), s.Align(s.Center)).Children(func() {
		ui.Text(t("变更文件", "Changed files")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1))
		watchModel(a, func() string {
			if st.singleRepo != "" {
				if len(st.repos) == 1 {
					return a.wbRepoScopeLabel(st.repos[0])
				}
				return t("仓库不可用", "Repo unavailable")
			}
			if st.folderGroup != "" {
				return fmt.Sprintf("%s (%d)", st.folderGroup, len(st.repos))
			}
			return fmt.Sprintf(t("全部仓库 (%d)", "All repos (%d)"), len(st.repos))
		}, func(label string) {
			ui.Text(label).Style(s.FontSize(10), s.TextColor(p.Muted), s.MaxWidth(155), s.SingleLine(true), s.Ellipsis("…")).Tooltip(label)
		})
	})
}
func (a *App) wbToggleCollapseAll() {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	anyOpen := false
	for _, repo := range st.repos {
		if !st.collapsedRepos["repo:"+repo.key()] {
			anyOpen = true
			break
		}
	}
	st.treeRevision++
	a.refreshModel()
	st.collapsedGroups = map[string]bool{}
	st.collapsedRepos = map[string]bool{}
	st.collapsedDirs = map[string]bool{}
	if anyOpen {
		for _, repo := range st.repos {
			st.collapsedRepos["repo:"+repo.key()] = true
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
func (a *App) wbCommitTree() {
	st := a.workbench
	if st == nil {
		return
	}
	a.wbInitMaps()
	p := a.palette
	query := a.gitQuery()

	switch {
	case st.scanErr != "" && len(st.repos) == 0:
		ui.Text(st.scanErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3))
		return
	case (st.loading || !st.loaded) && len(st.repos) == 0:
		ui.Text(t("读取仓库…", "Reading repositories…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8, 6))
		return
	case len(st.repos) == 0:
		ui.Text(t("这个范围内没有 Git 仓库。", "No Git repositories in this scope.")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8, 6))
		return
	}

	// 1. Paused operations (merge/rebase/cherry-pick/revert) and Conflicts.
	for _, repo := range st.repos {
		conflicts := wbFilterChanges(changesInArea(repo.changes, protocol.GitAreaConflicted), repo.displayName(), query)
		if !repo.op.InProgress && len(conflicts) == 0 {
			continue
		}
		ui.Column().Style(s.Padding(4), s.Gap(3), s.Radius(panelRowRadius), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Red, 0.30))).Children(func() {
			if repo.op.InProgress {
				a.wbOperationBanner(repo)
			}
			for _, change := range conflicts {
				a.wbConflictRow(repo, change)
			}
		})
		ui.Box().Style(s.Height(4))
	}

	// 2. Errors on individual repositories (never block other repos).
	failed, pending, changed := false, st.loading, false
	if st.scanErr != "" {
		failed = true
		ui.Text(st.scanErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3))
	}
	for _, repo := range st.repos {
		pending = pending || repo.loading || (!repo.loaded && repo.err == "")
		changed = changed || len(repo.changes) > 0
		if repo.err != "" {
			failed = true
			if repo.err == st.scanErr {
				continue
			}
			ui.Row().Style(s.Padding(4, 6), s.Gap(6), s.Radius(panelRowRadius), s.Background(p.Raised), s.Align(s.Center)).Children(func() {
				ui.Text("!").Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Red))
				ui.Text(repo.displayName()+": "+repo.err).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Grow(1), s.MaxLines(2), s.Ellipsis("…"))
			})
		}
	}

	// 3. One compact repository group rather than duplicated staged/unstaged trees.
	any := false
	for _, repo := range st.repos {
		files := wbFilterChanges(repo.changes, repo.displayName(), query)
		if len(files) == 0 && !st.changedOnly && query == "" && repo.loaded && !repo.loading && repo.err == "" {
			ui.Text(repo.displayName()+" · "+t("工作区干净。", "Working tree clean.")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(5, 6))
			any = true
		}
		if len(files) == 0 {
			continue
		}
		any = true
		key := "repo:" + repo.key()
		closed := st.collapsedRepos[key]
		row := ui.Row().Key("studio-repo:"+repo.key()).Style(s.Height(30), s.Padding(0, 4), s.Gap(5), s.Align(s.Center), s.Radius(5), s.Hover(s.Background(p.DrawerHover)))
		row.Children(func() {
			a.wbTreeChevron(closed, repo.displayName(), func() { st.collapsedRepos[key] = !closed; st.treeRevision++; a.refreshModel() })
			ui.Text(repo.displayName()).Style(s.FontSize(12.5), s.FontWeight(550), s.TextColor(p.Ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(repo.branchLabel()).Style(s.FontSize(10), s.TextColor(p.Muted), s.MaxWidth(85), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(fmt.Sprint(len(files))).Style(s.FontSize(10), s.TextColor(p.Muted))
		})
		row.ContextMenu(func(m *ui.Menu) {
			for _, stage := range []bool{true, false} {
				paths := wbBatchPaths(repo, stage, query)
				if len(paths) > 0 {
					m.Item(wbBatchLabel(stage, query, len(paths), 1)).OnClick(func() { a.wbStageOp(repo, paths, stage) })
				}
			}
		})
		if closed {
			continue
		}
		if st.treeMode {
			staged := changesInArea(files, protocol.GitAreaStaged)
			unstaged := append(changesInArea(files, protocol.GitAreaUnstaged), changesInArea(files, protocol.GitAreaUntracked)...)
			a.wbRenderFilesByDir(repo, key+":staged", staged, true, 0)
			a.wbRenderFilesByDir(repo, key+":unstaged", unstaged, false, 0)
			continue
		}
		for _, change := range files {
			if change.Area != protocol.GitAreaConflicted {
				a.wbChangeRowAt(repo, change, 0, false)
			}
		}
	}
	if pending {
		ui.Text(t("读取仓库…", "Reading repositories…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8, 6))
	} else if !any && !failed {
		msg := t("工作区干净。", "Working tree clean.")
		if changed && query != "" {
			msg = t("没有匹配的文件。", "No matching files.")
		}
		ui.Text(msg).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(8, 10))
	}

}

func wbFilterChanges(changes []protocol.GitFileChange, repoName, query string) []protocol.GitFileChange {
	if query == "" {
		return changes
	}
	repoMatch := strings.Contains(strings.ToLower(repoName), query)
	var out []protocol.GitFileChange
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
func (a *App) wbTreeChevron(collapsed bool, label string, onToggle func()) {
	p := a.palette
	chev := "chevron-down"
	if collapsed {
		chev = "chevron-right"
	}
	btn := ui.Row().Style(s.Width(wbTreeChevronWidth), s.Height(wbTreeChevronWidth), s.Radius(panelBadgeRadius), s.NoShrink(true), s.Justify(s.Center), s.Align(s.Center)).Label(label)
	btn.Style(s.Hover(s.Background(p.DrawerHover)))
	btn.Children(func() {
		if svg := Chrome(chev); svg != nil {
			ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.DrawerFaint))
		}
	})
	if onToggle != nil {
		btn.OnClick(onToggle)
	}

}

// wbTreeLeafSpacer reserves the chevron slot width for leaf rows so every
// level's checkbox forms a clean, uniform diagonal step.
func wbTreeLeafSpacer() {
	ui.Box().Style(s.Width(wbTreeChevronWidth), s.Height(wbTreeChevronWidth), s.NoShrink(true))
}

func (a *App) wbStagingGroup(groupKey, title string, isStaged, multiRepo bool, query string) {
	st := a.workbench
	p := a.palette

	type repoBucket struct {
		repo  *wbRepo
		files []protocol.GitFileChange
	}
	var buckets []repoBucket
	totalFiles := 0
	for _, repo := range st.repos {
		var raw []protocol.GitFileChange
		if isStaged {
			raw = changesInArea(repo.changes, protocol.GitAreaStaged)
		} else {
			raw = append(raw, changesInArea(repo.changes, protocol.GitAreaUnstaged)...)
			raw = append(raw, changesInArea(repo.changes, protocol.GitAreaUntracked)...)
		}
		filtered := wbFilterChanges(raw, repo.displayName(), query)
		if len(filtered) > 0 {
			buckets = append(buckets, repoBucket{repo: repo, files: filtered})
			totalFiles += len(filtered)
		}
	}

	collapsed := st.collapsedGroups[groupKey]
	// Depth 0: Group header row
	ui.Row().Style(s.Height(wbSectionHeight), s.PaddingStart(wbTreePad(0)), s.PaddingEnd(4), s.Gap(wbTreeGap), s.Radius(panelRowRadius), s.Align(s.Center)).Children(func() {
		a.wbTreeChevron(collapsed, title, func() {
			st.treeRevision++
			a.refreshModel()
			st.collapsedGroups[groupKey] = !collapsed
		})
		checked := isStaged && totalFiles > 0
		box := ui.Checkbox(ui.NewSignal(checked), "")
		box.OnChange(func() {
			if totalFiles > 0 {
				if isStaged {
					a.wbUnstageAllRepos()
				} else {
					a.wbStageAllRepos()
				}
			}
		})
		ui.Text(title).Style(s.FontSize(listItemFont), s.FontWeight(600), s.TextColor(p.Ink), s.MaxLines(1))
		ui.Textf("%d", totalFiles).Style(s.FontSize(badgeFont), s.TextColor(p.DrawerFaint))
		ui.Spacer()
		if totalFiles > 0 {
			if isStaged {
				ui.Button(t("全部取消", "Unstage All")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(st.busy).OnClick(func() {
					a.wbUnstageAllRepos()
				})
			} else {
				ui.Button(t("全部暂存", "Stage All")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(st.busy).OnClick(func() {
					a.wbStageAllRepos()
				})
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
		ui.Text(msg).Style(s.FontSize(metaFont), s.TextColor(p.DrawerFaint), s.PaddingStart(wbTreePad(0)+wbTreeChevronWidth+wbTreeGap), s.PaddingY(2))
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
			hdr := ui.Row().Key("wbrepo:"+rKey).Style(s.Height(wbRowHeight), s.PaddingStart(wbTreePad(1)), s.PaddingEnd(4), s.Gap(wbTreeGap), s.Radius(panelRowRadius), s.Align(s.Center))
			hdr.Style(s.Hover(s.Background(p.DrawerHover)))
			toggled := false
			hdr.Children(func() {
				a.wbTreeChevron(rCollapsed, repo.displayName(), func() {
					st.treeRevision++
					a.refreshModel()
					st.collapsedRepos[rKey] = !rCollapsed
					toggled = true
				})

				box := ui.Checkbox(ui.NewSignal(isStaged), "")
				box.OnChange(func() {
					toggled = true
					if isStaged {
						a.wbUnstageAll(repo)
					} else {
						a.wbStagePaths(repo, wbPathsOf(files))
					}
				})
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(repo.repoColor(p)), s.NoShrink(true))
				ui.Text(repo.displayName()).Style(s.FontSize(listItemFont), s.FontWeight(600), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…"))
				if bl := repo.branchLabel(); bl != "" {
					ui.Text("⎇ "+bl).Style(s.Font(homeMonoFont), s.FontSize(badgeFont), s.TextColor(p.Faint), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
				} else {
					ui.Spacer()
				}
				if repo.ahead > 0 {
					ui.Textf("↑%d", repo.ahead).Style(s.FontSize(badgeFont), s.FontWeight(s.Bold), s.TextColor(p.Brand))
				}
				if repo.behind > 0 {
					ui.Textf("↓%d", repo.behind).Style(s.FontSize(badgeFont), s.FontWeight(s.Bold), s.TextColor(p.Amber))
				}
				ui.Textf("%d", len(files)).Style(s.FontSize(badgeFont), s.TextColor(p.Faint))
			})
			hdr.OnClick(func() {
				if toggled {
					toggled = false
					return
				}
				a.wbSelectRepo(repo)
			})
			hdr.OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 {
					toggled = false
				}
			})
			if rCollapsed {
				continue
			}
		}

		childDepth := 1
		if showRepoHeader {
			childDepth = 2
		}
		if st.treeMode {
			a.wbRenderFilesByDir(repo, rKey, files, isStaged, childDepth)
		} else {
			for _, change := range files {
				a.wbChangeRowAt(repo, change, childDepth, false)
			}
		}
	}
}

func (a *App) wbRenderFilesByDir(repo *wbRepo, rKey string, files []protocol.GitFileChange, isStaged bool, depth int) {
	st := a.workbench
	p := a.palette
	byDir := map[string][]protocol.GitFileChange{}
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
				a.wbChangeRowAt(repo, ch, depth, true)
			}
			continue
		}
		dKey := rKey + ":" + dir
		dCollapsed := st.collapsedDirs[dKey]
		dRow := ui.Row().Key("wbdir:"+dKey).Style(s.Height(wbRowHeight), s.PaddingStart(wbTreePad(depth)), s.PaddingEnd(4), s.Gap(wbTreeGap), s.Radius(panelRowRadius), s.Align(s.Center))
		dRow.Style(s.Hover(s.Background(p.DrawerHover)))
		boxChanged := false
		dRow.Children(func() {
			a.wbTreeChevron(dCollapsed, dir, func() {
				st.treeRevision++
				a.refreshModel()
				st.collapsedDirs[dKey] = !dCollapsed
				boxChanged = true
			})
			box := ui.Checkbox(ui.NewSignal(isStaged), "")
			box.OnChange(func() {
				boxChanged = true
				paths := wbPathsOf(groupFiles)
				if isStaged {
					a.wbUnstagePaths(repo, paths)
				} else {
					a.wbStagePaths(repo, paths)
				}
			})
			if svg := FileIcon(dir, true, !dCollapsed, p.Dark); svg != nil {
				ui.Image(svg).Style(s.Width(12), s.Height(12))
			}
			ui.Text(dir+"/").Style(s.FontSize(listItemFont), s.TextColor(p.Muted), s.Grow(1), s.MaxLines(1), s.Ellipsis("…")).Tooltip(dir)
			ui.Textf("%d", len(groupFiles)).Style(s.FontSize(badgeFont), s.TextColor(p.Faint))
		})
		dRow.OnClick(func() {
			if boxChanged {
				boxChanged = false
				return
			}
			st.treeRevision++
			a.refreshModel()
			st.collapsedDirs[dKey] = !dCollapsed
		})
		dRow.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 0 {
				boxChanged = false
			}
		})
		if !dCollapsed {
			for _, ch := range groupFiles {
				a.wbChangeRowAt(repo, ch, depth+1, true)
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
func (a *App) wbConflictRow(repo *wbRepo, change protocol.GitFileChange) {
	p := a.palette
	ui.Column().Style(s.Padding(2, 4), s.Gap(3), s.Radius(panelRowRadius)).Children(func() {
		row := ui.Row().Style(s.Height(panelCompactHeight), s.Gap(5), s.Align(s.Center))
		row.Style(s.Hover(s.Background(p.Hover)))
		row.Children(func() {
			ui.Text("!").Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Red), s.Width(12), s.TextAlign(s.Center))
			ui.Text(repo.displayName()).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.MaxLines(1))
			ui.Text(change.Path).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…")).Tooltip(change.Path)
		})
		row.ContextMenu(func(m *ui.Menu) { a.wbChangeMenu(m, repo, change) })
		row.OnClick(func() {
			a.openWBConflictModal(repo, change)
		})
		ui.Row().Style(s.PaddingStart(16), s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Button(t("我方", "Ours")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(a.workbench.busy).OnClick(func() {
				a.wbResolve(repo, change, protocol.GitConflictOurs)
			})
			ui.Button(t("对方", "Theirs")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(a.workbench.busy).OnClick(func() {
				a.wbResolve(repo, change, protocol.GitConflictTheirs)
			})
			ui.Button(t("三方合并…", "3-Way Merge…")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(a.workbench.busy).OnClick(func() {
				a.openWBConflictModal(repo, change)
			})
			ui.Button(t("标记解决", "Mark Resolved")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).Disabled(a.workbench.busy).OnClick(func() {
				a.wbStage(repo, change)
			})
		})
	})
}

type wbCommitFormState struct {
	revision       int
	stagedFiles    int
	repos          int
	hasConflict    bool
	missingMessage bool
	draft          string
	busy           bool
	amend          bool
}

type wbCommitAIState struct {
	revision int
	staged   int
	aiBusy   bool
}

func (a *App) wbCommitStagedFacts() (stagedFiles, repos int, hasConflict bool) {
	targets := a.wbCommitTargets()
	repos = len(targets)
	for _, repo := range targets {
		stagedFiles += len(wbPathsInArea(repo.changes, protocol.GitAreaStaged))
		if repo.hasConflicts() {
			hasConflict = true
		}
	}
	return stagedFiles, repos, hasConflict
}

func (a *App) wbCommitFormSnapshot(st *workbench) wbCommitFormState {
	stagedFiles, repos, hasConflict := a.wbCommitStagedFacts()
	missing := false
	for _, repo := range a.wbCommitTargets() {
		if st.commitMessage(repo) == "" {
			missing = true
			break
		}
	}
	return wbCommitFormState{
		missingMessage: missing,
		revision:       st.treeRevision,
		stagedFiles:    stagedFiles,
		repos:          repos,
		hasConflict:    hasConflict,
		draft:          st.draft,
		busy:           st.busy || st.stagePending > 0,
		amend:          st.amend,
	}
}

// wbCommitForm is the IDEA-style commit box: AI message generation, history,
// options popover, amend auto-prefill, and Commit / Commit & Push buttons.
func (a *App) wbCommitForm() {
	st := a.workbench
	if st == nil {
		return
	}
	p := a.palette

	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8)).Children(func() {
		// Partial failure banner with retry button
		if len(st.failedRepos) > 0 && st.failedMsg != "" {
			ui.Column().Style(s.Padding(8, 10), s.Gap(6), s.Radius(panelRowRadius), s.Background(hexaAlpha(p.Red, 0.12)), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Red, 0.35))).Children(func() {
				ui.Text(st.failedMsg).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.MaxLines(3), s.Ellipsis("…"))
				ui.Row().Style(s.Gap(6), s.Justify(s.End), s.Wrap(true)).Children(func() {
					ui.Button(t("关闭", "Dismiss")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
						st.clearCommitReview()
						a.wbOpenReview()
					})
					dangerButton(t("重试失败仓库", "Retry Failed")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight)).OnClick(func() {
						a.wbCommitRepos(a.wbRetryTargets(), false)
					})
				})
			})
		}

		if st.commitReviewOpen {
			a.wbReviewList()
			ui.Text(t("共用提交说明", "Shared commit message")).Style(s.FontSize(12), s.TextColor(p.Muted))
		}
		// Mini toolbar: ✨ AI generate, History, subject len, ⚙ options
		ui.Row().Style(s.Height(toolButtonSize), s.Gap(4), s.Align(s.Center)).Children(func() {
			watchModel(a, func() wbCommitAIState {
				staged, _, _ := a.wbCommitStagedFacts()
				return wbCommitAIState{revision: st.treeRevision, staged: staged, aiBusy: st.aiBusy}
			}, func(state wbCommitAIState) {
				aiLabel := t("AI 生成", "AI")
				if state.aiBusy {
					aiLabel = t("生成中…", "Generating…")
				}
				a.tintButton("sparkles", aiLabel, p.Brand, state.aiBusy || state.staged == 0, func() {
					a.wbGenerateCommitMessage()
				})
			})

			histBtn := ui.Button(t("历史 ▾", "History ▾")).Style(s.FontSize(actionFont), s.Height(toolButtonSize)).Disabled(len(st.commitHistory) == 0)
			histBtn.OnClick(func() {
				st.historyMenuOpen = !st.historyMenuOpen
			})
			ui.Popover(histBtn, bindUI(&st.historyMenuOpen), func(ui.Element) {
				pp := a.popoverPalette()
				ui.ScrollView().TrackScroll(a.scrollState("wb-commit-history")).Style(s.MaxHeight(220)).Children(func() {
					ui.Column().Style(s.Padding(6), s.Gap(2), s.Width(250)).Children(func() {
						ui.Text(t("最近提交信息", "Recent commit messages")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(pp.Muted), s.Padding(2, 6))
						for _, msg := range st.commitHistory {
							msg := msg
							first, _, _ := strings.Cut(msg, "\n")
							row := ui.Row().Style(s.Height(panelCompactHeight), s.Padding(0, 6), s.Radius(panelRowRadius), s.Align(s.Center))
							row.Style(s.Hover(s.Background(pp.Hover)))
							row.Children(func() {
								ui.Text(first).Style(s.FontSize(listItemFont), s.TextColor(pp.Ink), s.MaxLines(1), s.Ellipsis("…"))
							})
							row.OnClick(func() {
								st.draft = msg
								st.historyMenuOpen = false
							})
						}
					})
				})
			})

			ui.Spacer()

			watchUI(func() string { return st.draft }, func(draft string) {
				if first, _, _ := strings.Cut(draft, "\n"); len([]rune(first)) > 0 {
					n := len([]rune(first))
					col := p.Faint
					if n > 72 {
						col = p.Amber
					}
					ui.Textf("%d/72", n).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(col))
				}
			})

			optsBtn := a.headerButton("gear", t("提交选项", "Commit options"), st.commitOptsOpen, func() {
				st.commitOptsOpen = !st.commitOptsOpen
			})
			ui.Popover(optsBtn, bindUI(&st.commitOptsOpen), func(ui.Element) {
				pp := a.popoverPalette()
				ui.Column().Style(s.Padding(6), s.Gap(2), s.Width(240)).Children(func() {
					ui.Text(t("提交选项", "Commit Options")).Style(s.FontSize(listItemFont), s.FontWeight(s.Bold), s.TextColor(pp.Ink), s.Padding(2, 4))
					amendBox := ui.Checkbox(bindUI(&st.amend), t("修补上次提交 (Amend)", "Amend last commit")).Style(s.FontSize(actionFont), s.TextColor(pp.Ink))
					amendBox.OnChange(func() {
						a.wbOnToggleAmend()
					})
					if len(a.wbCommitTargets()) > 1 {
						ui.Text(t("多仓库同时暂存时不支持修补提交。", "Amend is disabled when multiple repos are staged.")).Style(s.FontSize(metaFont), s.TextColor(pp.Amber), s.MaxLines(2), s.Padding(2, 4))
					}
					ui.Checkbox(bindUI(&st.signOff), t("添加签名 (Sign-off)", "Sign-off")).Style(s.FontSize(actionFont), s.TextColor(pp.Ink)).OnChange(func() {
						a.persistGitSettings(map[string]any{"signOff": st.signOff})
					})
				})
			})
		})

		// Commit message input
		placeholder := t("输入共用提交说明", "Enter a shared commit message")
		draft := bindUI(&st.draft)
		panelTextArea(p, draft).Placeholder(placeholder).Disabled(st.busy).Style(s.Height(72), s.FontSize(listItemFont), s.Width(s.Fill))

		// Status message line
		if st.status != "" {
			color := p.Muted
			if st.statusErr {
				color = p.Red
			} else if st.busy {
				color = p.Faint
			}
			ui.Text(st.status).Style(s.FontSize(metaFont), s.TextColor(color), s.MaxLines(2), s.Ellipsis("…"))
		}

		// Summary, inline Amend checkbox, and Commit / Commit & Push buttons
		// follow the staged count without remounting the TextArea above.
		watchModel(a, func() wbCommitFormState {
			return a.wbCommitFormSnapshot(st)
		}, func(state wbCommitFormState) {
			// Summary & inline Amend checkbox
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				summary := t("还没有暂存任何内容", "Nothing staged yet")
				summaryColor := p.Faint
				switch {
				case state.hasConflict:
					summary = t("目标仓库存在未解决冲突", "Target repo has unresolved conflicts")
					summaryColor = p.Red
				case state.stagedFiles > 0:
					if state.repos > 1 {
						summary = fmt.Sprintf(t("已暂存 %d 文件 · %d 仓库", "%d files · %d repos staged"), state.stagedFiles, state.repos)
					} else {
						summary = fmt.Sprintf(t("已暂存 %d 个文件", "%d files staged"), state.stagedFiles)
					}
					summaryColor = p.Muted
				case state.amend:
					summary = t("将修补当前仓库上次提交", "Will amend active repo's HEAD")
					summaryColor = p.Brand
				}
				ui.Text(summary).Style(s.FontSize(metaFont), s.TextColor(summaryColor), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
				ui.Checkbox(bindUI(&st.amend), t("修补提交", "Amend")).Style(s.FontSize(metaFont)).OnChange(func() {
					a.wbOnToggleAmend()
				})
			})

			// Commit + Commit and Push buttons
			blocked := state.repos == 0 || state.busy || state.missingMessage || state.hasConflict || (state.amend && state.repos != 1)
			commitLabel := t("提交", "Commit")
			if state.amend {
				commitLabel = t("修补提交", "Amend")
			} else if st.commitReviewOpen {
				commitLabel = fmt.Sprintf(t("提交到 %d 个仓库", "Commit to %d repos"), state.repos)
			} else if state.repos > 1 {
				commitLabel = fmt.Sprintf(t("提交 %d 仓库", "Commit %d Repos"), state.repos)
			} else if state.stagedFiles > 0 {
				commitLabel = fmt.Sprintf("%s (%d)", commitLabel, state.stagedFiles)
			}
			ui.Row().Style(s.Gap(6), s.Width(s.Fill)).Children(func() {
				dialogPrimaryButton(commitLabel).Style(s.Grow(1)).Disabled(blocked).OnClick(func() {
					a.wbCommit(false)
				})
				dialogSecondaryButton(p, t("提交并推送…", "Commit & Push…")).Style(s.Grow(1)).Disabled(blocked).OnClick(func() {
					a.wbCommit(true)
				})
			})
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
	targets := a.wbCommitTargets()
	if len(targets) > 1 {
		st.amend = false
		st.status = t("修补提交仅支持单仓库，当前有多个仓库包含暂存文件。", "Amend only supports one repository; multiple repositories have staged files.")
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
		commit, err := a.gitForProject(repo.project).Show(ctx, root, "HEAD")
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
	targets := a.wbCommitTargets()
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
				a.logBgEventNow(bgEventError, "Git", t("AI 生成提交信息", "AI commit message"), err.Error())
				st.status = ""
				st.statusErr = false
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
func (a *App) wbRepoSection(repo *wbRepo) {
	watchUI(func() string {
		return fmt.Sprintf("%p|%s|%t|%s|%d|%t|%s", repo, a.gitQuery(), repo.loading, repo.branch, len(repo.changes), repo.op.InProgress, repo.err)
	}, func(string) { a.wbRepoSectionView(repo) })
}

func (a *App) wbRepoSectionView(repo *wbRepo) {
	p := a.palette
	if len(a.workbench.repos) > 1 || repo.project.ID != a.activeProject {
		header := ui.Row().Style(s.Height(wbSectionHeight), s.Padding(0, 4), s.Gap(5), s.Radius(panelRowRadius), s.Align(s.Center))
		header.Style(s.Hover(s.Background(p.Hover)))
		header.Children(func() {
			ui.Text(repo.displayName()).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…"))
			if repo.branch != "" {
				ui.Text("⎇ "+repo.branch).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"))
			}
			ui.Spacer()
			if len(repo.changes) > 0 {
				ui.Textf("%d", len(repo.changes)).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			}
		})
		header.OnClick(func() {
			a.wbSelectRepo(repo)
		})
	}
	if repo.op.InProgress {
		a.wbOperationBanner(repo)
	}
	if repo.loading {
		ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(0, 8))
		return
	}
	if repo.err != "" {
		ui.Text(repo.err).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Padding(0, 8), s.MaxLines(3), s.Ellipsis("…"))
		return
	}
	all := wbFilterChanges(repo.changes, repo.displayName(), a.gitQuery())
	if len(all) == 0 {
		msg := t("工作区干净。", "Working tree clean.")
		if a.gitQuery() != "" && len(repo.changes) > 0 {
			msg = t("没有匹配的文件。", "No matching files.")
		}
		ui.Text(msg).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(0, 8))
		return
	}
	for _, area := range gitAreaOrder {
		changes := changesInArea(all, area)
		if len(changes) == 0 {
			continue
		}
		ui.Row().Style(s.Height(panelToolHeight), s.Padding(0, 4), s.Gap(5), s.Align(s.Center)).Children(func() {
			if area != protocol.GitAreaConflicted {
				box := ui.Checkbox(ui.NewSignal(area == protocol.GitAreaStaged), "")
				box.OnChange(func() {
					if area != protocol.GitAreaStaged {
						a.wbStageAll(repo, area)
					} else {
						a.wbUnstageAll(repo)
					}
				})
			}
			ui.Text(gitAreaTitle(area)).Style(s.FontSize(metaFont), s.LetterSpacing(0.3), s.TextColor(p.Muted))
			ui.Textf("%d", len(changes)).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.PaddingStart(4))
			ui.Spacer()
			switch area {
			case protocol.GitAreaStaged:
				ui.Button(t("全部取消", "Unstage All")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
					a.wbUnstageAll(repo)
				})
			case protocol.GitAreaUnstaged, protocol.GitAreaUntracked:
				ui.Button(t("全部暂存", "Stage All")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
					a.wbStageAll(repo, area)
				})
			}
		})
		for _, change := range changes {
			a.wbChangeRow(repo, change)
		}
	}
}

func (a *App) wbChangeRow(repo *wbRepo, change protocol.GitFileChange) {
	a.wbChangeRowAt(repo, change, 0, false)
}

// wbChangeRowAt renders one changed file row: uniform leaf spacer + checkbox for
// staging, status mark, file icon, counts, hover quick actions, click -> Preview
// Diff, double-click -> Full Diff Tab.
func (a *App) wbChangeRowAt(repo *wbRepo, change protocol.GitFileChange, depth int, nested bool) {
	p := a.palette
	staged := change.Area == protocol.GitAreaStaged
	selected := a.workbench != nil && a.workbench.mainView == wbViewPreviewDiff &&
		a.diffStage != nil && a.diffStage.change.Path == change.Path &&
		a.diffStage.change.Area == change.Area &&
		filepath.Clean(a.diffStage.project.Path) == filepath.Clean(repo.project.Path)

	row := ui.Row().Key("wb:"+repo.key()+":"+fmt.Sprintf("%d:%s", change.Area, change.Path)).
		Style(s.Height(wbRowHeight), s.PaddingStart(wbTreePad(depth)), s.PaddingEnd(4), s.Gap(wbTreeGap), s.Radius(panelRowRadius), s.Align(s.Center))
	hovered := ui.NewSignal(false)
	row.OnHover(func(in bool) { hovered.Set(in) })
	styleDrawerRow(row, p, selected)
	actionClicked := false
	row.Children(func() {
		wbTreeLeafSpacer()
		if change.Area == protocol.GitAreaConflicted {
			ui.Text("!").Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Red), s.Width(16), s.TextAlign(s.Center))
		} else {
			box := ui.Checkbox(ui.NewSignal(staged), "")
			box.OnChange(func() {
				actionClicked = true
				if !staged {
					a.wbStage(repo, change)
				} else {
					a.wbUnstage(repo, change)
				}
			})
		}
		ui.Text(markOf(change)).Style(s.FontSize(badgeFont), s.FontWeight(s.Bold), s.TextColor(colorOf(p, change)), s.Width(11), s.TextAlign(s.Center))
		a.studioFileGlyph(change.Path, false, false, 14)
		ui.Text(filepath.Base(change.Path)).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…")).Tooltip(change.Path)
		if !nested {
			if dir := filepath.Dir(change.Path); dir != "." && dir != "" {
				ui.Text(dir).Style(s.FontSize(badgeFont), s.TextColor(p.Faint), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
			} else {
				ui.Spacer()
			}
		} else {
			ui.Spacer()
		}
		ui.Dynamic(func() {
			if hovered.Get() && change.Area != protocol.GitAreaConflicted {
				tip := t("丢弃改动…", "Discard…")
				if change.Area == protocol.GitAreaUntracked {
					tip = t("删除未跟踪文件…", "Delete untracked…")
				}
				a.iconButton("trash", tip, func() {
					actionClicked = true
					a.discardOne(repo.project, change)
				})
				a.iconButton("columns", t("在新标签打开全屏差异", "Open full diff tab"), func() {
					actionClicked = true
					a.wbSelectRepo(repo)
					a.openDiffWithChain(repo.project, change)
				})
			} else if change.Added != nil || change.Removed != nil {
				ui.Text(counts(change)).Style(s.FontSize(badgeFont), s.TextColor(p.Faint))
			}
		})
	})
	row.ContextMenu(func(m *ui.Menu) { a.wbChangeMenu(m, repo, change) })
	row.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress || ev.Button != 0 {
			return
		}
		// A primary press starts a fresh gesture; child actions (checkbox or
		// hover buttons) mark it clicked during this same gesture.
		actionClicked = false
		if ev.Clicks == 2 {
			actionClicked = true
			a.wbSelectRepo(repo)
			a.openDiffWithChain(repo.project, change)
			return
		}
	})
	row.OnClick(func() {
		if !actionClicked {
			a.wbSelectRepo(repo)
			a.openWBPreviewDiff(repo.project, change)
		}
	})
}

// wbDetailsPane is the right column when no commit is selected or in fallback views.
func (a *App) wbDetailsPane() {
	p := a.palette
	repo := a.wbActiveRepo()
	detailsScrollKey := "wb-details"
	if repo != nil {
		detailsScrollKey += ":" + repo.key()
	}
	if log := a.workbench.log; log != nil && log.selected >= 0 && log.selected < len(log.entries) {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(s.Height(34), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(t("提交详情", "Commit")).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(p.Ink))
				ui.Spacer()
			})
			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			a.wbCommitDetails(log)
		})
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Height(34), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(t("详情", "Details")).Style(s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(p.Ink))
			ui.Spacer()
		})
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		ui.ScrollView().TrackScroll(a.scrollState(detailsScrollKey)).Style(s.Grow(1), s.MinHeight(0), s.Padding(10, 12)).Children(func() {
			if repo == nil {
				ui.Text(t("选一个仓库。", "Choose a repository.")).Style(s.FontSize(11), s.TextColor(p.Faint))
				return
			}
			ui.Column().Style(s.Gap(10)).Children(func() {
				ui.Text(repo.displayName()).Style(panelTitle(p.Ink), s.MaxLines(2))
				if repo.branch != "" {
					ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
						if svg := Chrome("git-branch"); svg != nil {
							ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
						}
						ui.Text(repo.branch).Style(s.FontSize(11), s.TextColor(p.Muted))
					})
				}
				ui.Text(shorten(repo.project.Path)).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(3), s.Ellipsis("…"))
				ui.Box().Style(s.Height(1), s.Background(p.Separator))
				staged, changed, untracked := wbAreaCounts(repo.changes)
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text(t("变更", "Changes")).Style(s.FontSize(metaFont), s.LetterSpacing(0.4), s.TextColor(p.Muted))
					a.wbCountRow(t("已暂存", "Staged"), staged, p.Green)
					a.wbCountRow(t("未暂存", "Changes"), changed, p.Amber)
					a.wbCountRow(t("未跟踪", "Untracked"), untracked, p.Cyan)
				})
				ui.Box().Style(s.Height(1), s.Background(p.Separator))
				ui.Text(t("快捷键", "Shortcuts")).Style(s.FontSize(metaFont), s.LetterSpacing(0.4), s.TextColor(p.Muted))
				ui.Text("⌘Enter  "+t("核对暂存提交", "Review staged changes")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				ui.Text("⌘⇧K  "+t("推送预览弹窗", "Push Commits dialog")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				ui.Text("⌘T  "+t("更新项目 (多仓拉取)", "Update Project (Pull)")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
			})
		})
	})
}

func (a *App) wbCountRow(label string, count int, color s.Color) {
	p := a.palette
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(color))
		ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1))
		ui.Textf("%d", count).Style(s.FontSize(11), s.TextColor(p.Ink))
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
	staged := a.wbStagedRepos()
	if st.amend && len(staged) == 0 && len(st.failedRepos) == 0 {
		if repo := a.wbActiveRepo(); repo != nil {
			return []*wbRepo{repo}
		}
	}
	targets := staged[:0]
	for _, repo := range staged {
		if st.reviewSelected(repo) {
			targets = append(targets, repo)
		}
	}
	return targets
}

// wbRepoPicker is kept for contexts that pick a single active repository.
func (a *App) wbRepoPicker() {
	repo := a.wbActiveRepo()
	name, branch := t("没有仓库", "No repository"), ""
	if repo != nil {
		name, branch = repo.displayName(), repo.branch
	}
	ui.Row().Style(s.Padding(2, railGutter)).Children(func() {
		a.wbRepoPickerRow(name, branch)
	})
}

func (a *App) wbRepoPickerRow(name, branch string) {
	p := a.palette
	st := a.workbench
	button := ui.Row().Style(s.Height(panelToolHeight), s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 8), s.Gap(6), s.Radius(panelRowRadius), s.Align(s.Center), s.Background(p.Chip)).Label(name)
	button.Style(s.Hover(s.Background(p.ChipHover)))
	button.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
		}
		ui.Text(name).Style(s.FontSize(11), s.TextColor(p.Muted), s.NoShrink(true), s.MaxLines(1))
		ui.Text("·").Style(s.FontSize(11), s.TextColor(p.Faint))
		if branch != "" {
			ui.Text(branch).Style(s.Font(homeMonoFont), s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		} else {
			ui.Text(t("无分支", "No branch")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Grow(1), s.MaxLines(1))
		}
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.Faint))
		}
	})
	button.OnClick(func() {
		st.repoMenuOpen = !st.repoMenuOpen
	})
	ui.Popover(button, bindUI(&st.repoMenuOpen), func(ui.Element) {
		pp := a.popoverPalette()
		ui.ScrollView().TrackScroll(a.scrollState("wb-repo-picker")).Style(s.MaxHeight(320)).Children(func() {
			ui.Column().Style(s.Padding(6), s.Gap(2), s.MinWidth(220)).Children(func() {
				for _, item := range st.repos {
					r := item
					row := ui.Row().Style(s.Height(panelToolHeight), s.Padding(0, 6), s.Gap(6), s.Radius(panelRowRadius), s.Align(s.Center)).Label(r.displayName())
					switch {
					case filepath.Clean(r.project.Path) == st.active:
						row.Style(s.Background(pp.SelectedRow))
					default:
						row.Style(s.Hover(s.Background(pp.Hover)))
					}
					row.Children(func() {
						ui.Text(r.displayName()).Style(s.FontSize(listItemFont), s.TextColor(pp.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
						if r.branch != "" {
							ui.Text(r.branch).Style(s.FontSize(metaFont), s.TextColor(pp.Faint), s.MaxLines(1), s.Ellipsis("…"))
						}
						if n := len(r.changes); n > 0 {
							ui.Textf("%d", n).Style(s.FontSize(metaFont), s.TextColor(pp.Muted))
						}
					})
					row.OnClick(func() {
						st.repoMenuOpen = false
						a.wbSelectRepo(r)
					})
				}
			})
		})
	})
}

func wbAreaCounts(changes []protocol.GitFileChange) (staged, changed, untracked int) {
	for _, change := range changes {
		switch change.Area {
		case protocol.GitAreaStaged:
			staged++
		case protocol.GitAreaUnstaged:
			changed++
		case protocol.GitAreaUntracked:
			untracked++
		}
	}
	return staged, changed, untracked
}

func wbStagedCount(repos []*wbRepo) int {
	count := 0
	for _, repo := range repos {
		for _, change := range repo.changes {
			if change.Area == protocol.GitAreaStaged {
				count++
			}
		}
	}
	return count
}

func wbPathsOf(changes []protocol.GitFileChange) []string {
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

func wbChangePathKey(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// wbApplyOptimisticStage optimistically stages (stage=true) or unstages (stage=false)
// the matching paths in a repository's change list without touching git, so
// checkbox clicks render immediately while the serialized write catches up.
func wbApplyOptimisticStage(changes []protocol.GitFileChange, paths []string, stage bool) []protocol.GitFileChange {
	if len(changes) == 0 || len(paths) == 0 {
		return changes
	}
	wanted := make(map[string]bool, len(paths))
	for _, p := range paths {
		if key := wbChangePathKey(p); key != "" {
			wanted[key] = true
		}
	}
	if len(wanted) == 0 {
		return changes
	}
	out := make([]protocol.GitFileChange, 0, len(changes))
	if stage {
		staged := make(map[string]bool)
		for _, ch := range changes {
			if ch.Area == protocol.GitAreaStaged {
				staged[wbChangePathKey(ch.Path)] = true
			}
		}
		for _, ch := range changes {
			key := wbChangePathKey(ch.Path)
			if !wanted[key] || ch.Area == protocol.GitAreaConflicted || ch.Area == protocol.GitAreaStaged {
				out = append(out, ch)
				continue
			}
			if staged[key] {
				// The path already has a staged row (partially staged file):
				// staging the remainder collapses into that single row.
				continue
			}
			moved := ch
			moved.Area = protocol.GitAreaStaged
			if moved.Kind == protocol.GitChangeUntracked {
				moved.Kind = protocol.GitChangeAdded
			}
			staged[key] = true
			out = append(out, moved)
		}
		return out
	}
	unstaged := make(map[string]bool)
	for _, ch := range changes {
		if ch.Area == protocol.GitAreaUnstaged {
			unstaged[wbChangePathKey(ch.Path)] = true
		}
	}
	for _, ch := range changes {
		key := wbChangePathKey(ch.Path)
		if ch.Area != protocol.GitAreaStaged || !wanted[key] {
			out = append(out, ch)
			continue
		}
		if unstaged[key] {
			// An unstaged row for the path already exists; drop the staged
			// duplicate rather than drawing the same path twice.
			continue
		}
		moved := ch
		moved.Area = protocol.GitAreaUnstaged
		unstaged[key] = true
		out = append(out, moved)
	}
	return out
}

func (a *App) wbStage(repo *wbRepo, change protocol.GitFileChange) {
	a.wbStagePaths(repo, []string{change.Path})
}

func (a *App) wbUnstage(repo *wbRepo, change protocol.GitFileChange) {
	a.wbUnstagePaths(repo, []string{change.Path})
}

func (a *App) wbStagePaths(repo *wbRepo, paths []string) {
	if len(paths) == 0 {
		return
	}
	a.wbStageOp(repo, paths, true)
}

func (a *App) wbUnstagePaths(repo *wbRepo, paths []string) {
	if len(paths) == 0 {
		return
	}
	a.wbStageOp(repo, paths, false)
}

func (a *App) wbStageAll(repo *wbRepo, area protocol.GitArea) {
	paths := wbPathsInArea(wbFilterChanges(repo.changes, repo.displayName(), a.gitQuery()), area)
	a.wbStagePaths(repo, paths)
}

func (a *App) wbUnstageAll(repo *wbRepo) {
	paths := wbBatchPaths(repo, false, a.gitQuery())
	a.wbUnstagePaths(repo, paths)
}

type wbStageTask struct {
	repo  *wbRepo
	paths []string
	seq   uint64
}

type wbStageResult struct {
	repo    *wbRepo
	seq     uint64
	status  protocol.GitStatus
	readErr error
	opErr   error
}

// wbStartStageTask applies an optimistic stage/unstage on the UI thread and
// reserves the repo's next sequence number.
func wbStartStageTask(repo *wbRepo, paths []string, stage bool) wbStageTask {
	opPaths := append([]string(nil), paths...)
	repo.changes = wbApplyOptimisticStage(repo.changes, opPaths, stage)
	repo.stageSeq++
	return wbStageTask{repo: repo, paths: opPaths, seq: repo.stageSeq}
}

// wbExecStageTask runs the write and the single-repo status re-read while the
// workbench stageMu serializes background index operations.
func (a *App) wbExecStageTask(task wbStageTask, stage bool) wbStageResult {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res := wbStageResult{repo: task.repo, seq: task.seq}
	gateway := a.gitForProject(task.repo.project)
	var err error
	if stage {
		err = gateway.Stage(ctx, task.repo.project.Path, task.paths)
	} else {
		err = gateway.Unstage(ctx, task.repo.project.Path, task.paths)
	}
	res.opErr = err
	res.status, res.readErr = gateway.ReadStatus(ctx, task.repo.project.Path)
	return res
}

func (a *App) wbApplyStageResults(st *workbench, results []wbStageResult, stage bool) {
	var firstErr error
	for _, res := range results {
		if res.repo == nil {
			continue
		}
		if res.readErr == nil {
			if res.seq == res.repo.stageSeq {
				res.repo.changes = res.status.Changes
			}
			res.repo.branch = res.status.Branch
			res.repo.root = res.status.RepositoryRoot
		}
		if res.opErr != nil && firstErr == nil {
			firstErr = res.opErr
		}
	}
	if firstErr != nil {
		failure := t("暂存失败", "Staging failed")
		if !stage {
			failure = t("取消暂存失败", "Unstaging failed")
		}
		a.logBgEventNow(bgEventError, "Git", failure, firstErr.Error())
		st.status = ""
		st.statusErr = false
		return
	}
	st.status = ""
	st.statusErr = false
}

// wbStageOp optimistically toggles one repository's rows on the UI thread and
// serializes the real git write plus single-repo status re-read in the
// background, never setting st.busy or rescanning the whole workbench.
func (a *App) wbStageOp(repo *wbRepo, paths []string, stage bool) {
	st := a.workbench
	if st == nil || st.busy || repo == nil || len(paths) == 0 {
		return
	}
	st.stagePending++
	task := wbStartStageTask(repo, paths, stage)
	st.treeRevision++
	st.status = ""
	st.statusErr = false
	a.refreshModel()
	go func(task wbStageTask) {
		st.stageMu.Lock()
		defer st.stageMu.Unlock()
		res := a.wbExecStageTask(task, stage)
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.stagePending--
			a.wbApplyStageResults(st, []wbStageResult{res}, stage)
			st.treeRevision++
			a.refreshModel()
		})
	}(task)
}

func (a *App) wbStageAllReposOp(stage bool) {
	a.wbStageBatch(stage, a.gitQuery())
}

func (a *App) wbStageBatch(stage bool, query string) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	var tasks []wbStageTask
	for _, repo := range st.repos {
		paths := wbBatchPaths(repo, stage, query)
		if len(paths) == 0 {
			continue
		}
		tasks = append(tasks, wbStartStageTask(repo, paths, stage))
	}
	if len(tasks) == 0 {
		return
	}
	st.stagePending++
	st.treeRevision++
	st.status = ""
	st.statusErr = false
	a.refreshModel()
	go func(tasks []wbStageTask) {
		st.stageMu.Lock()
		defer st.stageMu.Unlock()
		results := make([]wbStageResult, 0, len(tasks))
		for _, task := range tasks {
			results = append(results, a.wbExecStageTask(task, stage))
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.stagePending--
			a.wbApplyStageResults(st, results, stage)
			st.treeRevision++
			a.refreshModel()
		})
	}(tasks)
}

// wbStageAllRepos stages all unstaged and untracked files across every repo in scope.
func (a *App) wbStageAllRepos() {
	a.wbStageAllReposOp(true)
}

// wbUnstageAllRepos unstages all staged files across every repo in scope.
func (a *App) wbUnstageAllRepos() {
	a.wbStageAllReposOp(false)
}

// wbOperationBanner is the strip a paused merge, rebase, cherry-pick or revert
// puts above its repository's files.
func (a *App) wbOperationBanner(repo *wbRepo) {
	p := a.palette
	op := repo.op
	ui.Row().Style(s.MinHeight(32), s.Padding(4, 8), s.Gap(6), s.Wrap(true), s.Radius(panelControlRadius), s.Background(hexaAlpha(p.Amber, 0.14)), s.Align(s.Center)).Children(func() {
		title := repo.displayName() + " · " + wbOperationTitle(op)
		ui.Text(title).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Amber), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		ui.Button(t("继续", "Continue")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
			a.workbench.abortAt = ""
			a.wbOperation(repo, "continue")
		})
		if op.Kind != protocol.GitOperationMerge {
			ui.Button(t("跳过", "Skip")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
				a.workbench.abortAt = ""
				a.wbOperation(repo, "skip")
			})
		}
		key := repo.key()
		label := t("中止", "Abort")
		if a.workbench.abortAt == key {
			label = t("确认中止", "Confirm")
		}
		ui.Button(label).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
			if a.workbench.abortAt != key {
				a.workbench.abortAt = key
				a.workbench.status = t("再点一次中止，操作中的进度会丢失。", "Click Abort again; the operation's progress will be lost.")
				a.workbench.statusErr = true
				return
			}
			a.workbench.abortAt = ""
			a.wbOperation(repo, "abort")
		})
	})
}

func wbOperationTitle(op protocol.GitOperation) string {
	var label string
	switch op.Kind {
	case protocol.GitOperationMerge:
		label = t("合并中", "Merging")
	case protocol.GitOperationRebase:
		label = t("变基中", "Rebasing")
	case protocol.GitOperationCherryPick:
		label = t("拣选中", "Cherry-picking")
	case protocol.GitOperationRevert:
		label = t("还原中", "Reverting")
	default:
		return t("操作中", "In progress")
	}
	if op.Kind == protocol.GitOperationRebase && op.Total > 0 {
		label += fmt.Sprintf(" %d/%d", op.Step, op.Total)
	}
	return label
}

func (a *App) wbOperation(repo *wbRepo, step string) {
	if repo.op.Kind == "" {
		return
	}
	failure := t("操作失败", "Operation failed")
	a.wbWrite(repo, failure, func(ctx context.Context, writer *gitGateway) error {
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

func (a *App) wbChangeMenu(m *ui.Menu, repo *wbRepo, change protocol.GitFileChange) {
	if change.Area == protocol.GitAreaConflicted {
		m.Item(t("三方合并对比…", "3-Way Merge…")).OnClick(func() {
			a.openWBConflictModal(repo, change)
		})
		m.Item(t("保留我方版本", "Keep Ours")).OnClick(func() {
			a.wbResolve(repo, change, protocol.GitConflictOurs)
		})
		m.Item(t("保留对方版本", "Keep Theirs")).OnClick(func() {
			a.wbResolve(repo, change, protocol.GitConflictTheirs)
		})
		m.Item(t("标记为已解决", "Mark Resolved")).OnClick(func() {
			a.wbStage(repo, change)
		})
		return
	}
	m.Item(t("在右侧预览差异", "Preview Diff")).OnClick(func() {
		a.wbSelectRepo(repo)
		a.openWBPreviewDiff(repo.project, change)
	})
	m.Item(t("在新标签打开全屏差异", "Open Full Diff Tab")).OnClick(func() {
		a.wbSelectRepo(repo)
		a.openDiffWithChain(repo.project, change)
	})
	if a.canOpenChangeSource(repo.project, change) {
		m.Item(t("跳转源文件", "Jump to Source")).OnClick(func() {
			a.openPreviewAt(repo.project.ID, a.projectRelPath(repo.project, change.Path), 0)
		})
	}
	m.Item(t("复制路径", "Copy Path")).OnClick(func() {
		a.copyEntryPath(repo.project, change.Path, false)
	})
	if repo.project.Remote == "" {
		full := filepath.Join(repo.project.Path, change.Path)
		m.Item(t("在文件管理器中显示", "Reveal in File Manager")).OnClick(func() {
			mygo.Shell.ShowItemInFolder(full)
		})
	}
	m.Separator()
	if change.Area == protocol.GitAreaStaged {
		m.Item(t("取消暂存", "Unstage")).OnClick(func() {
			a.wbUnstage(repo, change)
		})
	} else {
		m.Item(t("暂存", "Stage")).OnClick(func() {
			a.wbStage(repo, change)
		})
	}
	m.Item(t("贮藏此仓库改动…", "Stash Repo Changes…")).OnClick(func() {
		a.openWBStashModalFor(repo)
	})
	m.Separator()
	switch change.Area {
	case protocol.GitAreaUntracked:
		m.Item(t("删除未跟踪文件…", "Delete Untracked File…")).Danger().OnClick(func() {
			a.discardOne(repo.project, change)
		})
	case protocol.GitAreaStaged:
		m.Item(t("丢弃暂存的改动…", "Discard Staged Changes…")).Danger().OnClick(func() {
			a.discardOne(repo.project, change)
		})
	default:
		m.Item(t("丢弃改动…", "Discard Changes…")).Danger().OnClick(func() {
			a.discardOne(repo.project, change)
		})
	}
}

func (a *App) wbResolve(repo *wbRepo, change protocol.GitFileChange, side protocol.GitConflictSide) {
	a.wbWrite(repo, t("解决冲突失败", "Resolving the conflict failed"), func(ctx context.Context, writer *gitGateway) error {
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
	st.status = ""
	st.statusErr = false
	total := len(repos)
	a.notifyProgressToast("wb-fetch", fmt.Sprintf(t("正在抓取仓库 (0/%d)…", "Fetching repositories (0/%d)…"), total), "")
	timeout := a.wbNetworkTimeout()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	taskID := a.startBgTask(
		t("抓取全部仓库", "Fetch All Repositories"),
		fmt.Sprintf(t("准备抓取 %d 个仓库", "Preparing to fetch %d repositories"), total),
		total, cancel,
	)
	go func() {
		defer cancel()
		var failed []string
		var firstErr error
		sem := make(chan struct{}, 4)
		var mu sync.Mutex
		var wg sync.WaitGroup
		doneCount := 0
		for _, repo := range repos {
			wg.Add(1)
			go func(r *wbRepo) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				ferr := a.gitForProject(r.project).FetchAll(ctx, r.project.Path)
				mu.Lock()
				if ferr != nil {
					failed = append(failed, r.displayName())
					if firstErr == nil {
						firstErr = ferr
					}
				}
				doneCount++
				cur := doneCount
				mu.Unlock()
				name := r.displayName()
				if ferr != nil {
					a.updateBgTask(taskID, name, cur, total, fmt.Sprintf("[%s] ✗ %s", name, wbNetworkError(ferr)))
				} else {
					a.updateBgTask(taskID, name, cur, total, fmt.Sprintf("[%s] ✓ %s", name, t("已抓取", "Fetched")))
				}
				a.post(func() {
					if a.workbench != st {
						return
					}
					a.notifyProgressToast("wb-fetch", fmt.Sprintf(t("正在抓取仓库 (%d/%d)…", "Fetching repositories (%d/%d)…"), cur, total), name)
				})
			}(repo)
		}
		wg.Wait()
		status := bgTaskDone
		summary, errText := "", ""
		switch {
		case ctx.Err() == context.Canceled:
			status = bgTaskCanceled
			summary = t("已取消抓取。", "Fetch canceled.")
		case firstErr != nil:
			status = bgTaskFailed
			desc := wbNetworkError(firstErr)
			if len(failed) > 0 {
				desc += " (" + strings.Join(failed, ", ") + ")"
			}
			errText = desc
		default:
			summary = fmt.Sprintf(t("已完成 %d 个仓库的抓取", "Fetched %d repositories"), total)
		}
		a.finishBgTask(taskID, status, summary, errText)
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			st.status = ""
			st.statusErr = false
			if firstErr != nil {
				desc := wbNetworkError(firstErr)
				if len(failed) > 0 {
					desc += " (" + strings.Join(failed, ", ") + ")"
				}
				a.notifyToast(ui.Toast{ID: "wb-fetch", Title: t("抓取失败", "Fetch failed"), Description: desc, Type: "error", Timeout: 6 * time.Second})
			} else {
				a.notifyToast(ui.Toast{ID: "wb-fetch", Title: fmt.Sprintf(t("已完成 %d 个仓库的抓取", "Fetched %d repositories"), total), Type: "success", Timeout: 3 * time.Second})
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
	switch gitReason(err) {
	case protocol.GitReasonNoUpstream:
		return t("当前分支没有上游，先发布分支。", "This branch has no upstream; publish it first.")
	case protocol.GitReasonNonFastForward:
		return t("远程有本地没有的提交，先拉取。", "The remote has commits you do not; pull first.")
	case protocol.GitReasonAuthFailed:
		return t("认证失败，检查凭据或 SSH 密钥。", "Authentication failed; check credentials or the SSH key.")
	case protocol.GitReasonNetwork:
		return t("网络不可达，稍后重试。", "The remote is unreachable; try again later.")
	case protocol.GitReasonDirtyWorktree:
		return t("工作区有未提交的改动，先提交或开启 Autostash。", "Commit your changes or enable Autostash.")
	}
	return err.Error()
}

func wbPathsInArea(changes []protocol.GitFileChange, area protocol.GitArea) []string {
	var paths []string
	for _, change := range changes {
		if change.Area == area {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// refreshWorkbenchAfterChange optimistically drops the changed path from the
// matching workbench repo and refreshes only that repository in the background
// instead of rescanning all 64+ repos.
func (a *App) refreshWorkbenchAfterChange(project projects.Project, changedPath string) {
	st := a.workbench
	if st == nil {
		return
	}
	targetKey := filepath.Clean(project.Path)
	if project.Remote != "" {
		targetKey = project.Remote + ":" + targetKey
	}
	var target *wbRepo
	for _, r := range st.repos {
		if r != nil && r.key() == targetKey {
			target = r
			break
		}
	}
	if target == nil {
		a.refreshWorkbench()
		return
	}
	norm := func(p string) string {
		return strings.TrimRight(filepath.ToSlash(filepath.Clean(strings.TrimSpace(p))), "/")
	}
	want := norm(changedPath)
	kept := make([]protocol.GitFileChange, 0, len(target.changes))
	for _, ch := range target.changes {
		got := norm(ch.Path)
		if got == want || (want != "" && strings.HasPrefix(got, want+"/")) {
			continue
		}
		kept = append(kept, ch)
	}
	target.changes = kept
	if a.diffStage != nil && st.mainView == wbViewPreviewDiff {
		dp := norm(a.diffStage.change.Path)
		if a.diffStage.project.Remote == project.Remote &&
			filepath.Clean(a.diffStage.project.Path) == filepath.Clean(project.Path) &&
			(dp == want || (want != "" && strings.HasPrefix(dp, want+"/"))) {
			a.resetDiff()
			st.mainView = wbViewPreviewDiff
		}
	}
	seeds := a.wbRepoProjects()
	hasRemote := wbSeedsHaveRemote(seeds)
	reposCacheKey := wbReposCacheKey(wbScopeWorkspace, seeds)
	if hasRemote {
		source := st.allRepos
		if source == nil {
			source = st.repos
		}
		a.wbSaveCachedRepos(reposCacheKey, source)
	}
	a.refreshModel()

	go func(repo *wbRepo, proj projects.Project) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		gateway := a.gitForProject(proj)
		status, err := gateway.ReadStatus(ctx, proj.Path)
		if err != nil {
			return
		}
		op, opErr := gateway.Operation(ctx, proj.Path)
		remotes, remErr := gateway.Remotes(ctx, status.RepositoryRoot)
		stashes, sErr := gateway.StashList(ctx, status.RepositoryRoot)
		a.post(func() {
			if a.workbench != st {
				return
			}
			repo.root = status.RepositoryRoot
			repo.branch = status.Branch
			repo.detachedOID = status.DetachedOID
			repo.upstream = status.Upstream
			repo.ahead = status.Ahead
			repo.behind = status.Behind
			repo.changes = status.Changes
			if opErr == nil {
				repo.op = op
			}
			if remErr == nil {
				repo.remotes = remotes
			}
			if sErr == nil {
				repo.stashes = stashes
			}
			repo.err = ""
			if hasRemote {
				a.wbSaveCachedRepos(reposCacheKey, st.repos)
			}
			a.refreshModel()
		})
	}(target, project)
}

func (a *App) wbWrite(repo *wbRepo, failure string, run func(context.Context, *gitGateway) error) {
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
		err := run(ctx, a.gitForProject(repo.project))
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				a.logBgEventNow(bgEventError, "Git", failure, err.Error())
				st.status = ""
				st.statusErr = false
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
	if st == nil || st.busy || st.stagePending > 0 {
		return
	}
	if len(targets) == 0 || (st.amend && len(targets) != 1) {
		st.status = t("请选择要提交的仓库。", "Select a repository to commit.")
		st.statusErr = true
		return
	}
	messages := map[string]string{}
	for _, repo := range targets {
		messages[repo.key()] = st.commitMessage(repo)
		if messages[repo.key()] == "" {
			st.status = t("先写提交信息。", "Write a commit message first.")
			st.statusErr = true
			return
		}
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
	amend, signOff, scope := st.amend, st.signOff, st.scopeKey

	go func(targets []*wbRepo) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		var committedKeys []string
		var committedLabels []string
		var failed []*wbRepo
		var failedNames []string
		var firstErr error

		for _, repo := range targets {
			res, commitErr := a.gitForProject(repo.project).CommitWith(ctx, repo.project.Path, protocol.GitCommitOptions{
				Message: messages[repo.key()],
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

		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if st.scopeKey != scope {
				return
			}
			// Keep only successful messages in history.
			for _, key := range committedKeys {
				message := messages[key]
				nextHist := []string{message}
				for _, prev := range st.commitHistory {
					if prev != message && len(nextHist) < 20 {
						nextHist = append(nextHist, prev)
					}
				}
				st.commitHistory = nextHist
			}
			if len(failed) > 0 {
				st.failedRepos = map[string]bool{}
				st.review = map[string]*wbReviewEntry{}
				for _, repo := range failed {
					key := repo.key()
					st.failedRepos[key] = true
					entry := &wbReviewEntry{selected: true}
					if messages[key] != strings.TrimSpace(st.draft) {
						entry.message = messages[key]
					}
					st.review[key] = entry
				}
				st.failedMsg = fmt.Sprintf(t("%d 个仓库已提交，%d 个失败（%s）：%s",
					"%d committed, %d failed (%s): %s"),
					len(committedKeys), len(failed), strings.Join(failedNames, ", "), firstErr.Error())
			}
			switch {
			case len(failed) == 0:
				st.commitReviewOpen = false
				st.clearCommitReview()
				st.draft = ""
				st.amend = false
				st.status = t("已提交：", "Committed: ") + strings.Join(committedLabels, " · ")
				st.statusErr = false
			case len(committedKeys) == 0:
				a.logBgEventNow(bgEventError, "Git", t("提交失败", "Commit failed"), firstErr.Error())
				st.status = ""
				st.statusErr = false
			default:
				st.status = ""
				st.statusErr = false
				a.logBgEventNow(bgEventError, "Git", t("部分提交失败", "Partial commit failure"), st.failedMsg)
			}
			a.refreshWorkbench()
			if andPush && len(committedKeys) > 0 {
				st.commitReviewOpen = false
				a.openWBPushModal(committedKeys)
			}
		})
	}(targets)
}

// Track independent surfaces so a log selection does not reset the commit editor.
type wbSidebarKey struct {
	generation, scope                             int
	folderGroup, singleRepo                       string
	loading, busy, tree, amend, aiBusy, statusErr bool
	status, active, abortAt, failedMsg            string
}

func (st *workbench) sidebarKey() wbSidebarKey {
	return wbSidebarKey{
		generation:  st.generation,
		scope:       st.scope,
		folderGroup: st.folderGroup, singleRepo: st.singleRepo,
		loading:   st.loading,
		busy:      st.busy,
		tree:      st.treeMode,
		amend:     st.amend,
		aiBusy:    st.aiBusy,
		statusErr: st.statusErr,
		status:    st.status,
		active:    st.active,
		abortAt:   st.abortAt,
		failedMsg: st.failedMsg,
	}
}

type wbMainKey struct {
	view, generation, logGeneration, stashCount                    int
	loading, busy, logLoading, branches, details, regex, matchCase bool
	active, stash, stashDrop, folderGroup, singleRepo              string
	log                                                            *wbLog
}

func (a *App) wbMainKey() wbMainKey {
	st := a.workbench
	if st == nil {
		return wbMainKey{}
	}
	k := wbMainKey{view: st.mainView, generation: st.generation, logGeneration: st.logGeneration, loading: st.loading, busy: st.busy, active: st.active, stash: st.stashSelected, stashDrop: st.stashDrop, folderGroup: st.folderGroup, singleRepo: st.singleRepo, stashCount: len(st.stashFiles), log: st.log}
	if log := st.log; log != nil {
		k.logLoading = log.loading
		k.branches = log.showBranches
		k.details = log.showDetails
		k.regex = log.regex
		k.matchCase = log.caseSensitive
	}
	return k
}

func (a *App) studioCommitBar() {
	st := a.workbench
	if st == nil {
		return
	}
	p := a.palette
	watchModel(a, func() wbCommitFormState { return a.wbCommitFormSnapshot(st) }, func(state wbCommitFormState) {
		ui.Row().Style(s.Height(44), s.Padding(0, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(fmt.Sprintf(t("暂存 %d · %d 仓库", "%d staged · %d repos"), state.stagedFiles, state.repos)).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
			panelPrimaryButton(t("核对提交", "Review commit")).Style(s.FontSize(12), s.Height(29), s.Radius(7)).Disabled(state.busy).OnClick(a.wbOpenReview)
		})
	})
	panelDialog(bindUI(&st.commitReviewOpen), func(panel ui.Element) {
		panelForm(510).Children(func() {
			a.desktopDialogHeader(t("核对提交", "Review commit"), t("关闭", "Close"), func() { st.commitReviewOpen = false })
			a.wbCommitForm()
		})
	})
}
