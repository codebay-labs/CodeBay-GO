package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
	mu   sync.Mutex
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

// wbDiscoverRepos lists the checkouts under a project directory: itself when
// it is one, else its immediate repo children — one folder, many projects,
// each with its own git. Locally by stat, remotely by the server's git.repos.
func (a *App) wbDiscoverRepos(ctx context.Context, project projects.Project) ([]projects.Project, error) {
	if host := a.remoteRoots.hostFor(project.Path); host != "" {
		b, err := a.ensureRemoteBackend(host)
		if err != nil {
			return nil, err
		}
		var out struct {
			Repos []struct {
				Path string `json:"path"`
				Name string `json:"name"`
			} `json:"repos"`
		}
		if err := b.transport.rpc(ctx, "git.repos", map[string]any{"directory": project.Path}, &out); err != nil {
			return nil, err
		}
		list := make([]projects.Project, 0, len(out.Repos))
		for _, r := range out.Repos {
			list = append(list, projects.Project{ID: project.ID, Name: r.Name, Path: r.Path, Remote: host})
		}
		return list, nil
	}
	isRepo := func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git"))
		return err == nil
	}
	if isRepo(project.Path) {
		return []projects.Project{project}, nil
	}
	list := []projects.Project{}
	// ponytail: one level deep, like openidea's workspace folder; a recursive
	// scan is the upgrade if nested groups ever matter.
	if kids, err := os.ReadDir(project.Path); err == nil {
		for _, k := range kids {
			if !k.IsDir() || strings.HasPrefix(k.Name(), ".") {
				continue
			}
			child := filepath.Join(project.Path, k.Name())
			if isRepo(child) {
				list = append(list, projects.Project{ID: project.ID, Name: k.Name(), Path: child})
			}
		}
	}
	if len(list) == 0 {
		return []projects.Project{project}, nil
	}
	return list, nil
}
