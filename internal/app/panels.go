package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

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
	changes   []gitread.FileChange
	worktrees []gitread.Worktree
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
	lazyGeneration uint64
	// fullBusy guards the single whole-tree fetch the picker and @ mentions
	// need, which match across every folder at once.
	fullBusy bool
	err      string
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
	Root         string               `json:"root"`
	Branch       string               `json:"branch"`
	Changes      []gitread.FileChange `json:"changes"`
	Worktrees    []gitread.Worktree   `json:"worktrees"`
	Repos        []string             `json:"repos"`
	RepoBranches map[string]string    `json:"repoBranches"`
	RootEntries  []files.Entry        `json:"rootEntries,omitempty"`
}

func (a *App) ensurePanels(project projects.Project) {
	data := a.panelsFor(project.ID)
	if data.loading || (data.loaded && !data.cached) {
		return
	}
	// Stale-while-revalidate: the cached tree and git facts show at once,
	// the goroutine below replaces them with the server's current answer.
	if !data.loaded && project.Remote != "" {
		if raw, ok := a.remoteCache.Get("panels", project.ID); ok {
			var cp cachePanel
			if json.Unmarshal([]byte(raw), &cp) == nil {
				var lazy map[string][]files.Entry
				if cp.RootEntries != nil {
					lazy = map[string][]files.Entry{"": cp.RootEntries}
					for dir, open := range a.openDirs {
						if !open || dir == "" {
							continue
						}
						if dRaw, dOk := a.remoteCache.Get("dir", project.ID+":"+dir); dOk {
							var entries []files.Entry
							if json.Unmarshal([]byte(dRaw), &entries) == nil {
								lazy[dir] = entries
							}
						}
					}
				}
				var cachedFiles []string
				if fRaw, fOk := a.remoteCache.Get("files_list", project.ID); fOk {
					_ = json.Unmarshal([]byte(fRaw), &cachedFiles)
				}
				// Keep the existing pointer: mounted file views hold it.
				*data = panelData{
					loading: true, loaded: true, cached: true,
					root: cp.Root, branch: cp.Branch, changes: cp.Changes,
					worktrees: cp.Worktrees, repos: cp.Repos,
					repoBranches: cp.RepoBranches,
					lazy:         lazy,
					files:        cachedFiles,
				}
			}
		}
	}
	data.loading = true
	// Read on the main thread: the project list is only safe to touch here.
	children := a.worktreeGroupChildren(project)
	go func(children []projects.Project) {
		if project.Remote != "" {
			if _, err := a.ensureRemoteBackend(project.Remote); err != nil {
				a.post(func() {
					data.loading = false
					data.err = err.Error()
				})
				return
			}
		}
		// The backend must exist before the service is picked: asking first
		// handed the reader an empty transport on the very first open.
		filesService := a.filesForProject(project)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		result := &panelData{loaded: true}
		// One level at a time for both local and remote projects: large
		// multi-repo workspaces never get truncated and empty dirs stay visible.
		if entries, err := filesService.ListDir(ctx, project.Path, ""); err == nil {
			result.lazy = map[string][]files.Entry{"": entries}
		} else {
			result.err = err.Error()
		}
		if reader, err := a.gitReader(); err == nil {
			if status, err := reader.ReadStatus(ctx, project.Path); err == nil {
				result.branch = status.Branch
				result.root = status.RepositoryRoot
				result.changes = status.Changes
				if result.root != "" {
					result.worktrees, _ = reader.Worktrees(ctx, result.root)
				}
			}
			// A folder is not a repository: the worktrees worth listing are
			// its members', which is what a group's checkouts are.
			for _, child := range children {
				result.repos = append(result.repos, child.Path)
				worktrees, err := reader.Worktrees(ctx, child.Path)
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
				branches := map[string]string{}
				for _, rp := range repos {
					wg.Add(1)
					go func(rp projects.Project) {
						defer wg.Done()
						if st, serr := reader.ReadStatus(ctx, rp.Path); serr == nil {
							mu.Lock()
							branches[filepath.Clean(rp.Path)] = st.Branch
							mu.Unlock()
						}
					}(rp)
				}
				wg.Wait()
				result.repoBranches = branches
			}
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
	a.ensurePanels(project)
}

// refreshRemoteExplorer reloads the tree at once, then re-ships an older
// server daemon in the background: the browse never waits on the transfer,
// and a replaced daemon earns one more silent reload.
func (a *App) refreshRemoteExplorer(project projects.Project) {
	a.refreshPanels(project)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		replaced, err := a.syncRemoteDaemon(ctx, project.Remote)
		if err != nil {
			a.post(func() { a.status = err.Error() })
		}
		if replaced {
			a.post(func() { a.refreshPanels(project) })
		}
	}()
}

// ensureLazyDir fetches one directory level once, when a folder opens.
// Remote folders hydrate from remoteCache immediately while revalidating.
func (a *App) ensureLazyDir(project projects.Project, data *panelData, dir string) {
	if data.lazy[dir] != nil || data.lazyBusy[dir] {
		return
	}
	if project.Remote != "" && dir != "" {
		if raw, ok := a.remoteCache.Get("dir", project.ID+":"+dir); ok {
			var entries []files.Entry
			if json.Unmarshal([]byte(raw), &entries) == nil {
				if data.lazy == nil {
					data.lazy = map[string][]files.Entry{}
				}
				data.lazy[dir] = entries
			}
		}
	}
	a.fetchLazyDir(project, data, dir)
}

// fetchLazyDir transfers one level regardless of what is cached, so a refresh
// can re-ship a level the tree already shows.
func (a *App) fetchLazyDir(project projects.Project, data *panelData, dir string) {
	if data.lazyBusy == nil {
		data.lazyBusy = map[string]bool{}
	}
	generation := data.lazyGeneration
	data.lazyBusy[dir] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var entries []files.Entry
		var err error
		if project.Remote == "" {
			entries, err = a.filesForProject(project).ListDir(ctx, project.Path, dir)
		} else if _, err = a.ensureRemoteBackend(project.Remote); err == nil {
			entries, err = a.filesForProject(project).ListDir(ctx, project.Path, dir)
		}
		if err != nil {
			entries = nil
		} else if project.Remote != "" {
			if raw, mErr := json.Marshal(entries); mErr == nil {
				a.remoteCache.Put("dir", project.ID+":"+dir, string(raw))
			}
		}
		a.post(func() {
			// A panel refresh replaces both maps while a request can still be in flight.
			if generation != data.lazyGeneration {
				return
			}
			delete(data.lazyBusy, dir)
			if data.lazy == nil {
				data.lazy = map[string][]files.Entry{}
			}
			if entries == nil {
				entries = []files.Entry{}
			}
			data.lazy[dir] = entries
		})
	}()
}

// ensureFullFiles fetches the whole tree once for the picker and @ mentions,
// which match across every folder; the explorer itself stays level-by-level.
// The loading guard lets a silent refresh finish first: the picker waits one
// reload rather than racing it, and retries on the next frame.
func (a *App) ensureFullFiles(project projects.Project, data *panelData) {
	if data.files != nil || data.fullBusy || data.loading {
		return
	}
	if project.Remote != "" {
		if raw, ok := a.remoteCache.Get("files_list", project.ID); ok {
			var cached []string
			if json.Unmarshal([]byte(raw), &cached) == nil && len(cached) > 0 {
				data.files = cached
			}
		}
	}
	data.fullBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		tree, err := a.filesForProject(project).List(ctx, project.Path)
		if err == nil && project.Remote != "" {
			if raw, mErr := json.Marshal(tree.Paths); mErr == nil {
				a.remoteCache.Put("files_list", project.ID, string(raw))
			}
		}
		a.post(func() {
			data.fullBusy = false
			if err == nil {
				data.files = tree.Paths
			}
		})
	}()
}
