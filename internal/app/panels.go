package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type lazyDirRequest struct{ cancel context.CancelFunc }

// panelData is what the right dock shows of one project, loaded off the main
// thread and cached until the project changes.
type panelData struct {
	loading bool
	loaded  bool
	// cached marks a stale-while-revalidate fill: shown at once, refreshed
	// in the background even though loaded is already true.
	cached bool
	// stale marks a refresh asked while a load ran: that load predates the
	// change, so the swap owes one more reload.
	stale     bool
	root      string
	branch    string
	changes   []protocol.GitFileChange
	worktrees []protocol.GitWorktree
	// repos are the child repositories of a workspace folder: its group
	// members, whose checkouts the face lists beside the folder's own.
	repos []string
	files []string
	// repoBranches maps each top-level checkout to its branch, so the
	// explorer wears branches instead of file counts.
	repoBranches map[string]string
	// lazy holds one transferred directory level per opened folder on a
	// remote project: the explorer ships the level the user opens, never the
	// whole tree. nil means "not fetched yet", empty means "read as empty".
	lazy           map[string][]files.Entry
	lazyBusy       map[string]bool
	lazyRequests   map[string]*lazyDirRequest
	lazyErrors     map[string]*hostFailure
	lazyGeneration uint64
	// fullBusy guards the single whole-tree fetch the picker and @ mentions
	// need, which match across every folder at once.
	fullBusy    bool
	fullRetryAt time.Time
	err         string
	errReason   string
	retryAt     time.Time
	fullVersion uint64
}

func (a *App) panelsFor(projectID string) *panelData {
	if a.panels == nil {
		a.panels = map[string]*panelData{}
	}
	if data, ok := a.panels[projectID]; ok {
		return data
	}
	data := &panelData{}
	a.panels[projectID] = data
	return data
}

// ensurePanels loads a project's git facts and file tree once.
// cachePanel is the exported mirror of panelData the local cache stores.
type cachePanel struct {
	Root         string                   `json:"root"`
	Branch       string                   `json:"branch"`
	Changes      []protocol.GitFileChange `json:"changes"`
	Worktrees    []protocol.GitWorktree   `json:"worktrees"`
	Repos        []string                 `json:"repos"`
	RepoBranches map[string]string        `json:"repoBranches"`
	RootEntries  []files.Entry            `json:"rootEntries,omitempty"`
}

func (a *App) ensurePanels(project projects.Project) {
	if a.machineUnavailable(project.Remote) {
		return
	}
	data := a.panelsFor(project.ID)
	if data.loading {
		return
	}
	if data.err != "" && (project.Remote == "" || a.remoteBackendFor(project.Remote) == nil || time.Now().Before(data.retryAt)) {
		return
	}
	if data.loaded && !data.cached && data.err == "" {
		return
	}
	// Snapshot UI-owned data, then hydrate the cache and contact the executor off the window thread.
	hydrate := !data.loaded && project.Remote != ""
	data.loading = true
	children := a.worktreeGroupChildren(project)
	opened := make([]string, 0, len(a.openDirs))
	for dir, open := range a.openDirs {
		if open && dir != "" {
			opened = append(opened, dir)
		}
	}
	go func(children []projects.Project) {
		if hydrate {
			if raw, ok := a.remoteCache.Get("panels", project.ID); ok {
				var cp cachePanel
				if json.Unmarshal([]byte(raw), &cp) == nil {
					lazy := map[string][]files.Entry{}
					if cp.RootEntries != nil {
						lazy[""] = cp.RootEntries
					}
					// Root first. Expanded/cached children remain independently lazy;
					// a slow cache key must not hold the top-level explorer hostage.
					result := panelData{loading: true, loaded: true, cached: true, root: cp.Root, branch: cp.Branch, changes: cp.Changes, worktrees: cp.Worktrees, repos: cp.Repos, repoBranches: cp.RepoBranches, lazy: lazy}
					a.post(func() {
						if a.panels[project.ID] != data || !data.loading {
							return
						}
						stale := data.stale
						generation := data.lazyGeneration
						data.cancelLazyDirs("", true)
						*data = result
						data.stale = stale
						data.lazyGeneration = generation
					})
					for _, dir := range opened {
						if raw, ok := a.remoteCache.Peek("dir", project.ID+":"+dir); ok {
							var entries []files.Entry
							if json.Unmarshal([]byte(raw), &entries) == nil {
								a.post(func() {
									if a.panels[project.ID] == data && data.loading && data.lazy[dir] == nil {
										data.lazy[dir] = entries
									}
								})
							}
						}
					}
					if raw, ok := a.remoteCache.Peek("files_list", project.ID); ok {
						var cached []string
						if json.Unmarshal([]byte(raw), &cached) == nil {
							a.post(func() {
								if a.panels[project.ID] == data && data.loading {
									data.files = cached
									data.fullVersion++
								}
							})
						}
					}
				}
			}
		}
		// File browsing uses the daemon-owned SSH data plane; remote execution readiness is independent.
		filesService := a.filesForProject(project)
		ctx, cancel := context.WithTimeout(backgroundGit(context.Background()), 20*time.Second)
		defer cancel()
		result := &panelData{loaded: true}
		// One level at a time for both local and remote projects: large
		// multi-repo workspaces never get truncated and empty dirs stay visible.
		if entries, err := filesService.ListDir(ctx, project.Path, ""); err == nil {
			if entries == nil {
				entries = []files.Entry{}
			}
			result.lazy = map[string][]files.Entry{"": entries}
			a.post(func() {
				if a.panels[project.ID] != data || !data.loading {
					return
				}
				if data.lazy == nil {
					data.lazy = map[string][]files.Entry{}
				}
				data.cancelLazyDirs("", true)
				data.lazy[""] = entries
				data.loaded = true
				data.lazyGeneration++
			})
		} else {
			result.err = err.Error()
			if project.Remote != "" {
				result.errReason = hostOperationReason(err)
			}
		}
		if result.err != "" {
			a.post(func() {
				if a.panels[project.ID] == data {
					data.loading = false
					data.loaded = true
					data.retryAt = time.Now().Add(15 * time.Second)
					data.err = result.err
					data.errReason = result.errReason
				}
			})
			return
		}
		gateway := a.gitForProject(project)
		if status, err := gateway.ReadStatus(ctx, project.Path); err == nil {
			result.branch = status.Branch
			result.root = status.RepositoryRoot
			result.changes = status.Changes
			if result.root != "" {
				result.worktrees, _ = gateway.Worktrees(ctx, result.root)
			}
		}
		// A folder is not a repository: the worktrees worth listing are
		// its members', which is what a group's checkouts are.
		for _, child := range children {
			result.repos = append(result.repos, child.Path)
			worktrees, err := gateway.Worktrees(ctx, child.Path)
			if err != nil {
				continue
			}
			for _, worktree := range worktrees {
				if filepath.Clean(worktree.Path) == filepath.Clean(child.Path) {
					continue
				}
				result.worktrees = append(result.worktrees, worktree)
			}
		}
		// Branches for the explorer: each top-level checkout wears its
		// branch instead of a file count. Parallel, like the workbench.
		if repos, derr := a.wbDiscoverRepos(ctx, project); derr == nil {
			var mu sync.Mutex
			var wg sync.WaitGroup
			failed := false
			branches := map[string]string{}
			sem := make(chan struct{}, 4)
			for _, rp := range repos {
				wg.Add(1)
				go func(rp projects.Project) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
					case <-ctx.Done():
						return
					}
					defer func() { <-sem }()
					mu.Lock()
					stop := failed
					mu.Unlock()
					if stop {
						return
					}
					if st, serr := a.gitForProject(rp).ReadStatus(ctx, rp.Path); serr == nil {
						mu.Lock()
						branches[filepath.Clean(rp.Path)] = st.Branch
						mu.Unlock()
					} else if hostScanUnavailable(serr) {
						mu.Lock()
						failed = true
						mu.Unlock()
					}
				}(rp)
			}
			wg.Wait()
			result.repoBranches = branches
		}
		if project.Remote != "" && result.err == "" {
			if raw, err := json.Marshal(cachePanel{
				Root: result.root, Branch: result.branch, Changes: result.changes,
				Worktrees: result.worktrees, Repos: result.repos,
				RepoBranches: result.repoBranches,
				RootEntries:  result.lazy[""],
			}); err == nil {
				a.remoteCache.Put("panels", project.ID, string(raw))
			}
		}
		a.post(func() {
			if a.panels[project.ID] != data {
				return
			}
			// Open folders keep their old rows while the fresh levels ship: the
			// swap carries them over, then re-fetches each in the background.
			// openDirs is app-wide, so only levels this project already holds
			// qualify.
			old := data
			if old != nil && result.lazy != nil {
				for dir, entries := range old.lazy {
					if dir != "" && entries != nil && a.openDirs[dir] {
						result.lazy[dir] = entries
					}
				}
			}
			stale := old != nil && old.stale
			// Replace the contents in place: mounted views bind to this pointer.
			result.lazyGeneration = data.lazyGeneration + 1
			result.files = data.files
			result.fullVersion = data.fullVersion
			result.fullBusy = data.fullBusy
			result.fullRetryAt = data.fullRetryAt
			data.cancelLazyDirs("", true)
			*data = *result
			for dir := range data.lazy {
				if dir != "" {
					a.fetchLazyDir(project, data, dir)
				}
			}
			if stale {
				a.refreshPanels(project)
			}
		})
	}(children)
}

// refreshPanels reloads a project's facts without blanking what is shown: the
// loaded tree stays on screen (stale-while-revalidate) until the fresh answer
// swaps in, so a manual refresh or a file op never flashes the whole tree.
func (a *App) refreshPanels(project projects.Project) {
	data := a.panelsFor(project.ID)
	if data.loading {
		// The running load predates whatever just changed; ask for one more
		// round after it swaps instead of dropping the refresh.
		data.stale = true
		return
	}
	if data.loaded {
		data.cached = true
	}
	data.err = ""
	data.errReason = ""
	data.retryAt = time.Time{}
	a.ensurePanels(project)
}

// refreshRemoteExplorer reloads the tree at once, then asks the host router
// for a live tunnel in the background: the browse never waits on a reconnect,
// and a recovered tunnel earns one more silent reload.
func (a *App) refreshRemoteExplorer(project projects.Project) {
	// ensurePanels owns the single cache/connection/tree load. Do not start a
	// second connection and refresh behind the same explicit action.
	a.refreshPanels(project)
}

// ensureLazyDir fetches one directory level once, when a folder opens.
// Remote folders hydrate from remoteCache immediately while revalidating.
func (a *App) ensureLazyDir(project projects.Project, data *panelData, dir string) {
	if data.lazy[dir] != nil || data.lazyBusy[dir] || data.lazyErrors[dir] != nil {
		return
	}

	a.fetchLazyDir(project, data, dir)
}

// cancelLazyDirs cancels only outstanding reads in the collapsed subtree. A
// request identity prevents a late response from replacing its next retry.
func (data *panelData) cancelLazyDirs(prefix string, includeRoot bool) {
	for dir, req := range data.lazyRequests {
		if dir == "" && !includeRoot {
			continue
		}
		if prefix == "" || dir == prefix || strings.HasPrefix(dir, prefix+"/") {
			req.cancel()
			delete(data.lazyRequests, dir)
			delete(data.lazyBusy, dir)
		}
	}
}

// fetchLazyDir transfers one level regardless of what is cached, so a refresh
// can re-ship a level the tree already shows.
func (a *App) fetchLazyDir(project projects.Project, data *panelData, dir string) {
	if data.lazyBusy[dir] {
		return
	}
	if data.lazyBusy == nil {
		data.lazyBusy = map[string]bool{}
	}
	if data.lazyRequests == nil {
		data.lazyRequests = map[string]*lazyDirRequest{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	req := &lazyDirRequest{cancel: cancel}
	generation := data.lazyGeneration
	data.lazyBusy[dir] = true
	data.lazyRequests[dir] = req
	delete(data.lazyErrors, dir)
	current := func() bool {
		return generation == data.lazyGeneration && a.panels[project.ID] == data && data.lazyRequests[dir] == req
	}
	go func() {
		defer cancel()
		if project.Remote != "" && dir != "" {
			if raw, ok := a.remoteCache.Get("dir", project.ID+":"+dir); ok {
				var cached []files.Entry
				if json.Unmarshal([]byte(raw), &cached) == nil && cached != nil {
					a.post(func() {
						if current() && data.lazy[dir] == nil {
							if data.lazy == nil {
								data.lazy = map[string][]files.Entry{}
							}
							data.lazy[dir] = cached
						}
					})
				}
			}
		}
		var entries []files.Entry
		err := ctx.Err()
		if err == nil {
			entries, err = a.filesForProject(project).ListDir(ctx, project.Path, dir)
		}
		if err == nil && entries == nil {
			entries = []files.Entry{}
		}
		var cached string
		if err == nil && project.Remote != "" {
			if raw, mErr := json.Marshal(entries); mErr == nil {
				cached = string(raw)
			}
		}
		// A cancelled or superseded request must not overwrite the next attempt's cache.
		a.post(func() {
			if !current() {
				return
			}
			delete(data.lazyBusy, dir)
			delete(data.lazyRequests, dir)
			if err != nil {
				if data.lazyErrors == nil {
					data.lazyErrors = map[string]*hostFailure{}
				}
				data.lazyErrors[dir] = hostFailureFromError(err)
				return
			}
			if entries == nil {
				entries = []files.Entry{}
			}
			if data.lazy == nil {
				data.lazy = map[string][]files.Entry{}
			}
			data.lazy[dir] = entries
			// Enqueue accepted cache writes in UI order; the production cache
			// persists them asynchronously and does not perform IPC here.
			if cached != "" {
				a.remoteCache.Put("dir", project.ID+":"+dir, cached)
			}
		})
	}()
}

// ensureFullFiles fetches the whole tree once for the picker and @ mentions,
// which match across every folder; the explorer itself stays level-by-level.
// The loading guard lets a silent refresh finish first: the picker waits one
// reload rather than racing it, and retries on the next frame.
func (a *App) ensureFullFiles(project projects.Project, data *panelData) {
	if data.files != nil || data.fullBusy || time.Now().Before(data.fullRetryAt) {
		return
	}

	data.fullBusy = true
	go func() {
		if project.Remote != "" {
			if raw, ok := a.remoteCache.Get("files_list", project.ID); ok {
				var cached []string
				if json.Unmarshal([]byte(raw), &cached) == nil && len(cached) > 0 {
					a.post(func() {
						if a.panels[project.ID] == data && data.files == nil {
							data.files = cached
							data.fullVersion++
						}
					})
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var tree files.Tree
		var err error
		if project.Remote != "" {
			_, err = a.ensureRemoteBackendContext(ctx, project.Remote)
		}
		if err == nil {
			tree, err = a.filesForProject(project).List(ctx, project.Path)
		}
		if err == nil && project.Remote != "" {
			if raw, mErr := json.Marshal(tree.Paths); mErr == nil {
				a.remoteCache.Put("files_list", project.ID, string(raw))
			}
		}
		a.post(func() {
			if a.panels[project.ID] != data {
				return
			}
			data.fullBusy = false
			if err == nil {
				data.files = tree.Paths
				data.fullVersion++
				data.fullRetryAt = time.Time{}
			} else {
				data.fullRetryAt = time.Now().Add(15 * time.Second)
			}
		})
	}()
}

func (data *panelData) errorSummary() string {
	if data.errReason != "" {
		return hostErrorReasonText(data.errReason, data.err)
	}
	return data.err
}
func (data *panelData) errorDetail() string {
	if data.errReason != "" {
		return hostErrorDetail(data.errReason, data.err)
	}
	return data.err
}
