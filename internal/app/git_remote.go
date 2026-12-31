package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// remoteRoots maps remote project paths to their SSH destination, rebuilt on
// the main thread whenever the project list reloads; git queries arrive on
// worker goroutines and only read this snapshot.
type remoteRoots struct {
	mu     sync.Mutex
	byPath map[string]string
}

func (r *remoteRoots) rebuild(list []projects.Project) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byPath = map[string]string{}
	for _, p := range list {
		if p.Remote != "" {
			r.byPath[filepath.Clean(p.Path)] = p.Remote
		}
	}
}

// hostFor is the innermost remote project containing dir, empty when local.
func (r *remoteRoots) hostFor(dir string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	clean := filepath.Clean(dir)
	best, bestLen := "", -1
	for root, host := range r.byPath {
		if clean != root && !strings.HasPrefix(clean, root+string(filepath.Separator)) {
			continue
		}
		if len(root) > bestLen {
			best, bestLen = host, len(root)
		}
	}
	return best
}

// gitForProject returns a gateway bound to the project's execution host.
func (a *App) gitForProject(p projects.Project) *gitGateway {
	host := p.Remote
	if host == "" {
		host = a.remoteRoots.hostFor(p.Path)
	}
	return &gitGateway{a: a, host: host}
}

func (a *App) gitScanMaxDepth() int {
	return protocol.NormalizeRepoScanDepth(settingsInt(a.settingsValues, protocol.DefaultRepoScanDepth, "git", "scanMaxDepth"))
}

func gitReposCacheKey(host, path string, maxDepth int, custom []string) string {
	return fmt.Sprintf("%s:%s:d=%d:r=%s", host, path, maxDepth, strings.Join(custom, ","))
}

func gitReposRPCParams(directory string, maxDepth int, custom, ignore []string) map[string]any {
	params := map[string]any{
		"directory": directory,
		"maxDepth":  maxDepth,
	}
	if len(custom) > 0 {
		params["repos"] = custom
	}
	if len(ignore) > 0 {
		params["ignore"] = ignore
	}
	return params
}

// wbDiscoverRepos lists the checkouts under a project directory: explicit
// user-specified repos when configured, else itself when it is a checkout, or
// nested checkouts up to git.scanMaxDepth (default 2). The daemon's git.repos
// scans both local and remote projects.
func (a *App) wbDiscoverRepos(ctx context.Context, project projects.Project) ([]projects.Project, error) {
	maxDepth := a.gitScanMaxDepth()
	ignore := settingsRuleList(a.settingsValues)
	custom := project.GitRepos
	host := project.Remote
	if host == "" {
		host = a.remoteRoots.hostFor(project.Path)
	}
	gateway := a.gitForProject(project)
	if host != "" && a.remoteCache != nil {
		// The cached list answers at once, so a reopened folder does not wait
		// on a round trip; the live query below replaces it either way.
		key := gitReposCacheKey(host, project.Path, maxDepth, custom)
		if raw, ok := a.remoteCache.Get("repos", key); ok {
			var cached []projects.Project
			if json.Unmarshal([]byte(raw), &cached) == nil && len(cached) > 0 {
				go a.refreshRemoteRepos(project, key, maxDepth, custom, ignore)
				return cached, nil
			}
		}
		found, err := gateway.Repos(ctx, project.Path, maxDepth, custom, ignore)
		if err != nil {
			return nil, err
		}
		list := make([]projects.Project, 0, len(found))
		for _, r := range found {
			list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path, Remote: host})
		}
		a.putRemoteRepos(key, list)
		return list, nil
	}
	found, err := gateway.Repos(ctx, project.Path, maxDepth, custom, ignore)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		if len(custom) > 0 {
			return []projects.Project{}, nil
		}
		return []projects.Project{project}, nil
	}
	list := make([]projects.Project, 0, len(found))
	for _, r := range found {
		list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path, Remote: host})
	}
	return list, nil
}

// putRemoteRepos remembers one directory's remote checkouts; an empty list is
// not worth storing — it probably means the server was mid-boot.
func (a *App) putRemoteRepos(key string, list []projects.Project) {
	if len(list) == 0 || a.remoteCache == nil {
		return
	}
	if raw, err := json.Marshal(list); err == nil {
		a.remoteCache.Put("repos", key, string(raw))
	}
}

// refreshRemoteRepos rewrites the cache in the background after a cached
// answer was used, so the next open is current.
func (a *App) refreshRemoteRepos(project projects.Project, key string, maxDepth int, custom, ignore []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	found, err := a.gitForProject(project).Repos(ctx, project.Path, maxDepth, custom, ignore)
	if err != nil {
		return
	}
	host := project.Remote
	if host == "" {
		host = a.remoteRoots.hostFor(project.Path)
	}
	list := make([]projects.Project, 0, len(found))
	for _, r := range found {
		list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path, Remote: host})
	}
	a.putRemoteRepos(key, list)
}
