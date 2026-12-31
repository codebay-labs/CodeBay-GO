package app

import (
	"context"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// branchCache holds each checkout's HEAD branch. The rail and footer draw every
// frame, so reads only touch this cache; a miss starts one background
// git.currentBranch RPC and the view picks the answer up on its next frame.
var branchCache sync.Map // checkout path -> branchCacheEntry

// branchLoading dedupes background currentBranch lookups per path.
var branchLoading sync.Map // checkout path -> struct{}

type branchCacheEntry struct {
	branch string
	// retryAt is when a failed or non-repository miss may be asked again.
	retryAt time.Time
}

// branchOfProject is the branch shown at the end of a project row.
func (a *App) branchOfProject(project projects.Project) string {
	return a.cachedBranchOf(project.Path, project.Remote)
}

// cachedBranchOf returns the cached branch for a checkout, starting an async
// lookup on a miss. host is optional: when empty the gateway resolves the
// owning remote from the path.
func (a *App) cachedBranchOf(path, host string) string {
	if path == "" {
		return ""
	}
	if value, ok := branchCache.Load(path); ok {
		entry := value.(branchCacheEntry)
		if entry.retryAt.IsZero() || time.Now().Before(entry.retryAt) {
			return entry.branch
		}
	}
	a.refreshBranch(path, host)
	return ""
}

// refreshBranch loads one checkout's branch on a worker goroutine and stores it
// back on the UI thread. Concurrent calls for the same path collapse.
func (a *App) refreshBranch(path, host string) {
	if path == "" {
		return
	}
	if _, busy := branchLoading.LoadOrStore(path, struct{}{}); busy {
		return
	}
	go func() {
		defer branchLoading.Delete(path)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		gateway := a.gitForHost(host)
		if gateway == nil {
			gateway = a.git()
		}
		branch, ok, err := gateway.CurrentBranch(ctx, path)
		now := time.Now()
		switch {
		case err != nil:
			a.post(func() { branchCache.Store(path, branchCacheEntry{retryAt: now.Add(10 * time.Second)}) })
		case !ok:
			// A plain directory is not a repository yet; check again later in
			// case it is initialised while the window stays open.
			a.post(func() { branchCache.Store(path, branchCacheEntry{retryAt: now.Add(30 * time.Second)}) })
		default:
			a.post(func() { branchCache.Store(path, branchCacheEntry{branch: branch}) })
		}
	}()
}

// forgetBranch drops a cached branch after a checkout or worktree change so the
// next read asks the daemon again.
func forgetBranch(path string) {
	if path != "" {
		branchCache.Delete(path)
	}
}
