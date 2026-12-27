package app

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
)

func TestRemotePanelsDirAndFilesCacheRoundTrip(tst *testing.T) {
	cachePath := filepath.Join(tst.TempDir(), "remote-cache.sqlite")
	store, err := remotecache.Open(cachePath)
	if err != nil {
		tst.Fatal(err)
	}
	tst.Cleanup(func() { _ = store.Close() })

	proj := projects.Project{ID: "rem-p1", Name: "CC远程", Path: "/home/dev/ws", Remote: "devbox"}
	rootEntries := []files.Entry{
		{Name: "docs", Dir: true},
		{Name: "AGENT.md", Dir: false},
	}
	subEntries := []files.Entry{
		{Name: "guide.md", Dir: false},
	}
	fullList := []string{"AGENT.md", "docs/guide.md"}

	panelRaw, _ := json.Marshal(cachePanel{
		Root:         proj.Path,
		Branch:       "main",
		RootEntries:  rootEntries,
		RepoBranches: map[string]string{filepath.Clean(proj.Path + "/docs"): "feature/doc"},
	})
	store.Put("panels", proj.ID, string(panelRaw))
	subRaw, _ := json.Marshal(subEntries)
	store.Put("dir", proj.ID+":docs", string(subRaw))
	fullRaw, _ := json.Marshal(fullList)
	store.Put("files_list", proj.ID, string(fullRaw))

	// Fresh App instance simulates restarting the app with warm remoteCache.
	a := &App{
		palette:     Light(),
		remoteCache: store,
		openDirs:    map[string]bool{"docs": true},
		projectList: []projects.Project{proj},
	}
	a.ensurePanels(proj)
	data := a.panelsFor(proj.ID)
	if !data.loaded || !data.cached {
		tst.Fatalf("expected panel hydrated from cache, loaded=%v cached=%v", data.loaded, data.cached)
	}
	if len(data.lazy[""]) != 2 || data.lazy[""][0].Name != "docs" {
		tst.Fatalf("expected cached root entries immediately, got %+v", data.lazy[""])
	}
	if len(data.lazy["docs"]) != 1 || data.lazy["docs"][0].Name != "guide.md" {
		tst.Fatalf("expected cached expanded subdir immediately, got %+v", data.lazy["docs"])
	}
	if len(data.files) != 2 || data.files[1] != "docs/guide.md" {
		tst.Fatalf("expected cached full file list immediately, got %+v", data.files)
	}

	// Expanding an unhydrated directory reads from dir cache synchronously.
	sub2Raw, _ := json.Marshal([]files.Entry{{Name: "main.go", Dir: false}})
	store.Put("dir", proj.ID+":cmd", string(sub2Raw))
	a.ensureLazyDir(proj, data, "cmd")
	if len(data.lazy["cmd"]) != 1 || data.lazy["cmd"][0].Name != "main.go" {
		tst.Fatalf("expected ensureLazyDir to hydrate cmd from cache, got %+v", data.lazy["cmd"])
	}
	// Let background goroutine exit cleanly so temp dir cleanup never races.
	time.Sleep(30 * time.Millisecond)
}

func TestRemoteWorkbenchReposAndLogCacheRoundTrip(tst *testing.T) {
	cachePath := filepath.Join(tst.TempDir(), "remote-cache.sqlite")
	store, err := remotecache.Open(cachePath)
	if err != nil {
		tst.Fatal(err)
	}
	tst.Cleanup(func() { _ = store.Close() })

	p1 := projects.Project{ID: "rem-1", Name: "sdk-common", Path: "/srv/ws/sdk-common", Remote: "devbox"}
	p2 := projects.Project{ID: "rem-2", Name: "sdk-dy", Path: "/srv/ws/sdk-dy", Remote: "devbox"}
	r1 := &wbRepo{
		project: p1, root: p1.Path, branch: "feature-sched", upstream: "origin/feature-sched",
		ahead: 1, behind: 2, loaded: true,
		changes: []gitread.FileChange{{Path: "docs/a.md", Kind: gitread.Untracked, Area: gitread.UntrackedArea}},
	}
	r2 := &wbRepo{
		project: p2, root: p2.Path, branch: "main", upstream: "origin/main",
		behind: 5, loaded: true,
	}

	a1 := &App{palette: Light(), remoteCache: store}
	reposKey := wbReposCacheKey(wbScopeWorkspace, []projects.Project{p1, p2})
	a1.wbSaveCachedRepos(reposKey, []*wbRepo{r1, r2})

	logKey := wbLogCacheKey(wbScopeWorkspace, "", []*wbRepo{r1, r2})
	now := time.Now().Truncate(time.Second)
	srcLog := &wbLog{
		multi: true,
		entries: []wbLogEntry{
			{repo: r1, commit: gitlog.Commit{Hash: "aaa1111", Subject: "feat: sched", AuthorName: "alice", CommittedAt: now}},
			{repo: r2, commit: gitlog.Commit{Hash: "bbb2222", Subject: "fix: dy", AuthorName: "bob", CommittedAt: now.Add(-time.Minute)}},
		},
		branches: []gitread.Branch{{Name: "feature-sched"}},
		tags:     []gitread.Tag{{Name: "v1.0.0"}},
		hasMore:  true,
	}
	a1.wbSaveCachedLog(logKey, srcLog)

	// Fresh App instance simulates restart.
	a2 := &App{palette: Light(), remoteCache: store}
	restoredRepos, ok := a2.wbLoadCachedRepos(reposKey)
	if !ok || len(restoredRepos) != 2 {
		tst.Fatalf("expected 2 restored repos, ok=%v len=%d", ok, len(restoredRepos))
	}
	if restoredRepos[0].branch != "feature-sched" || restoredRepos[0].behind != 2 || len(restoredRepos[0].changes) != 1 {
		tst.Fatalf("unexpected restored repo[0]: %+v", restoredRepos[0])
	}

	restoredLog := &wbLog{multi: true}
	if !a2.wbLoadCachedLog(logKey, restoredRepos, restoredLog) {
		tst.Fatal("expected wbLoadCachedLog to succeed")
	}
	if !restoredLog.loaded || !restoredLog.hasMore || len(restoredLog.entries) != 2 {
		tst.Fatalf("unexpected restored log: loaded=%v hasMore=%v len=%d", restoredLog.loaded, restoredLog.hasMore, len(restoredLog.entries))
	}
	if restoredLog.entries[0].commit.Hash != "aaa1111" || restoredLog.entries[0].repo.project.Name != "sdk-common" {
		tst.Fatalf("unexpected restored entry[0]: %+v", restoredLog.entries[0])
	}
	if len(restoredLog.branches) != 1 || len(restoredLog.tags) != 1 {
		tst.Fatalf("expected branches/tags restored, got %+v %+v", restoredLog.branches, restoredLog.tags)
	}
}
