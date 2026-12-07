package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"time"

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
	cached    bool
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
	// truncated marks a tree the entry ceiling cut, so the explorer can say
	// "20000+" instead of pretending the list ended.
	truncated bool
	err       string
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
	Files        []string             `json:"files"`
	RepoBranches map[string]string    `json:"repoBranches"`
	Truncated    bool                 `json:"truncated"`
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
				data = &panelData{
					loading: true, loaded: true, cached: true,
					root: cp.Root, branch: cp.Branch, changes: cp.Changes,
					worktrees: cp.Worktrees, repos: cp.Repos, files: cp.Files,
					repoBranches: cp.RepoBranches, truncated: cp.Truncated,
				}
				a.panels[project.ID] = data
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
		if tree, err := filesService.List(ctx, project.Path); err == nil {
			result.files = tree.Paths
			result.truncated = tree.Truncated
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
				Worktrees: result.worktrees, Repos: result.repos, Files: result.files,
				RepoBranches: result.repoBranches, Truncated: result.truncated,
			}); err == nil {
				a.remoteCache.Put("panels", project.ID, string(raw))
			}
		}
		a.post(func() {
			a.panels[project.ID] = result
		})
	}(children)
}

// refreshPanels drops the cache for a project and loads it again.
func (a *App) refreshPanels(project projects.Project) {
	a.panels[project.ID] = &panelData{}
	a.ensurePanels(project)
}
