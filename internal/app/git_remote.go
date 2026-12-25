package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/projects"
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

// gitRunner binds a runner that answers per query on the machine owning the
// directory: local exec, or the server daemon over the exec transport. Every
// gitread/gitwrite/gitlog parser above it stays identical for both.
func (a *App) gitRunner() (gitx.Runner, error) {
	inner := gitx.Runner{}
	if local, err := gitx.NewRunner(); err == nil {
		inner = *local
	}
	return gitx.Runner{Remote: func(ctx context.Context, opts gitx.Options) (gitx.Output, error) {
		if host := a.remoteRoots.hostFor(opts.Dir); host != "" {
			b, err := a.ensureRemoteBackend(host)
			if err != nil {
				return gitx.Output{}, err
			}
			var out gitx.Output
			err = b.transport.rpc(ctx, "git.run", opts, &out)
			return out, err
		}
		return inner.Run(ctx, opts)
	}}, nil
}

func (a *App) gitReader() (gitread.Reader, error) {
	r, err := a.gitRunner()
	return gitread.Reader{Runner: r}, err
}

func (a *App) gitWriter() (*gitwrite.Writer, error) {
	r, err := a.gitRunner()
	if err != nil {
		return nil, err
	}
	return &gitwrite.Writer{Runner: r}, nil
}

func (a *App) gitLog() (*gitlog.Reader, error) {
	r, err := a.gitRunner()
	if err != nil {
		return nil, err
	}
	return &gitlog.Reader{Runner: r}, nil
}

func (a *App) gitScanMaxDepth() int {
	return gitread.NormalizeRepoScanDepth(settingsInt(a.settingsValues, gitread.DefaultRepoScanDepth, "git", "scanMaxDepth"))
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
// nested checkouts up to git.scanMaxDepth (default 2). Locally via
// gitread.DiscoverRepos, remotely by the server's git.repos.
func (a *App) wbDiscoverRepos(ctx context.Context, project projects.Project) ([]projects.Project, error) {
	maxDepth := a.gitScanMaxDepth()
	ignore := settingsRuleList(a.settingsValues)
	custom := project.GitRepos
	if host := a.remoteRoots.hostFor(project.Path); host != "" {
		// The cached list answers at once, so a reopened folder does not wait
		// on a round trip; the live query below replaces it either way.
		key := gitReposCacheKey(host, project.Path, maxDepth, custom)
		if raw, ok := a.remoteCache.Get("repos", key); ok {
			var cached []projects.Project
			if json.Unmarshal([]byte(raw), &cached) == nil && len(cached) > 0 {
				go a.refreshRemoteRepos(host, project, key, maxDepth, custom, ignore)
				return cached, nil
			}
		}
		b, err := a.ensureRemoteBackend(host)
		if err != nil {
			return nil, err
		}
		var out struct {
			Repos []gitread.DiscoveredRepo `json:"repos"`
		}
		if err := b.transport.rpc(ctx, "git.repos", gitReposRPCParams(project.Path, maxDepth, custom, ignore), &out); err != nil {
			return nil, err
		}
		list := make([]projects.Project, 0, len(out.Repos))
		for _, r := range out.Repos {
			list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path, Remote: host})
		}
		a.putRemoteRepos(key, list)
		return list, nil
	}
	found := gitread.DiscoverRepos(project.Path, maxDepth, custom, ignore)
	if len(found) == 0 {
		if len(custom) > 0 {
			return []projects.Project{}, nil
		}
		return []projects.Project{project}, nil
	}
	list := make([]projects.Project, 0, len(found))
	for _, r := range found {
		list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path})
	}
	return list, nil
}

// putRemoteRepos remembers one directory's remote checkouts; an empty list is
// not worth storing — it probably means the server was mid-boot.
func (a *App) putRemoteRepos(key string, list []projects.Project) {
	if len(list) == 0 {
		return
	}
	if raw, err := json.Marshal(list); err == nil {
		a.remoteCache.Put("repos", key, string(raw))
	}
}

// refreshRemoteRepos rewrites the cache in the background after a cached
// answer was used, so the next open is current.
func (a *App) refreshRemoteRepos(host string, project projects.Project, key string, maxDepth int, custom, ignore []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := a.ensureRemoteBackend(host)
	if err != nil {
		return
	}
	var out struct {
		Repos []gitread.DiscoveredRepo `json:"repos"`
	}
	if err := b.transport.rpc(ctx, "git.repos", gitReposRPCParams(project.Path, maxDepth, custom, ignore), &out); err != nil {
		return
	}
	list := make([]projects.Project, 0, len(out.Repos))
	for _, r := range out.Repos {
		list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path, Remote: host})
	}
	a.putRemoteRepos(key, list)
}
