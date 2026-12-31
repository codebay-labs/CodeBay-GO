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
	if !isBackgroundGit(ctx) {
		return a.wbDiscoverReposFresh(ctx, project)
	}
	key := gitReposCacheKey(project.Remote, project.Path, a.gitScanMaxDepth(), project.GitRepos) + "|" + strings.Join(settingsRuleList(a.settingsValues), "\x00")
	return a.repoDiscovery.do(ctx, key, func() ([]projects.Project, error) { return a.wbDiscoverReposFresh(ctx, project) })
}

func (a *App) wbDiscoverReposFresh(ctx context.Context, project projects.Project) ([]projects.Project, error) {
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
		if !isBackgroundGit(ctx) {
			if raw, ok := a.remoteCache.Get("repos", key); ok {
				var cached []projects.Project
				if json.Unmarshal([]byte(raw), &cached) == nil && len(cached) > 0 {
					return cached, nil
				}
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

type repoDiscoveryFlight struct {
	done  chan struct{}
	repos []projects.Project
	err   error
	at    time.Time
}
type repoDiscoveryFlights struct {
	mu      sync.Mutex
	entries map[string]*repoDiscoveryFlight
}

// Merge overlapping discovery from Explorer and Git for the same host/path/options.
func (f *repoDiscoveryFlights) do(ctx context.Context, key string, fn func() ([]projects.Project, error)) ([]projects.Project, error) {
	f.mu.Lock()
	if f.entries == nil {
		f.entries = map[string]*repoDiscoveryFlight{}
	}
	for k, e := range f.entries {
		if !e.at.IsZero() && time.Since(e.at) > 3*time.Second {
			delete(f.entries, k)
		}
	}
	if call := f.entries[key]; call != nil {
		f.mu.Unlock()
		select {
		case <-call.done:
			return append([]projects.Project(nil), call.repos...), call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &repoDiscoveryFlight{done: make(chan struct{})}
	f.entries[key] = call
	f.mu.Unlock()
	call.repos, call.err = fn()
	f.mu.Lock()
	call.at = time.Now()
	if call.err != nil && !hostScanUnavailable(call.err) {
		delete(f.entries, key)
	}
	close(call.done)
	f.mu.Unlock()
	return append([]projects.Project(nil), call.repos...), call.err
}
