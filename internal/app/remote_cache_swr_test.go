package app

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestRemotePanelsDirAndFilesCacheRoundTrip(tst *testing.T) {
	daemon := isolateDaemonData(tst)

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
	daemon.cachePut("panels", proj.ID, string(panelRaw))
	subRaw, _ := json.Marshal(subEntries)
	daemon.cachePut("dir", proj.ID+":docs", string(subRaw))
	fullRaw, _ := json.Marshal(fullList)
	daemon.cachePut("files_list", proj.ID, string(fullRaw))

	// Fresh App instance simulates restarting the app with a warm daemon cache.
	a := &App{
		palette:     Light(),
		openDirs:    map[string]bool{"docs": true},
		projectList: []projects.Project{proj},
	}
	wireTestRPC(tst, a)
	a.ensurePanels(proj)
	data := a.panelsFor(proj.ID)
	waitCache := func(check func() bool) {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			a.stateMu.Lock()
			ok := check()
			a.stateMu.Unlock()
			if ok {
				return
			}
			time.Sleep(time.Millisecond)
		}
		tst.Fatal("background cache hydration timed out")
	}
	waitCache(func() bool { return data.loaded && data.cached })
	if len(data.lazy[""]) != 2 || data.lazy[""][0].Name != "docs" {
		tst.Fatalf("expected cached root entries immediately, got %+v", data.lazy[""])
	}
	a.stateMu.Lock()
	a.ensureLazyDir(proj, data, "docs")
	a.ensureFullFiles(proj, data)
	a.stateMu.Unlock()
	waitCache(func() bool {
		return len(data.lazy["docs"]) == 1 && data.lazy["docs"][0].Name == "guide.md" && len(data.files) == 2 && data.files[1] == "docs/guide.md"
	})

	// Expanding an unhydrated directory reads from the daemon dir cache.
	sub2Raw, _ := json.Marshal([]files.Entry{{Name: "main.go", Dir: false}})
	daemon.cachePut("dir", proj.ID+":cmd", string(sub2Raw))
	a.stateMu.Lock()
	a.ensureLazyDir(proj, data, "cmd")
	a.stateMu.Unlock()
	waitCache(func() bool { return len(data.lazy["cmd"]) == 1 && data.lazy["cmd"][0].Name == "main.go" })
	// Let background goroutine exit cleanly so temp dir cleanup never races.
	time.Sleep(30 * time.Millisecond)
}

func TestRemoteWorkbenchReposAndLogCacheRoundTrip(tst *testing.T) {
	daemon := isolateDaemonData(tst)

	p1 := projects.Project{ID: "rem-1", Name: "sdk-common", Path: "/srv/ws/sdk-common", Remote: "devbox"}
	p2 := projects.Project{ID: "rem-2", Name: "sdk-dy", Path: "/srv/ws/sdk-dy", Remote: "devbox"}
	r1 := &wbRepo{
		project: p1, root: p1.Path, branch: "feature-sched", upstream: "origin/feature-sched",
		ahead: 1, behind: 2, loaded: true,
		changes: []protocol.GitFileChange{{Path: "docs/a.md", Kind: protocol.GitChangeUntracked, Area: protocol.GitAreaUntracked}},
	}
	r2 := &wbRepo{
		project: p2, root: p2.Path, branch: "main", upstream: "origin/main",
		behind: 5, loaded: true,
	}

	a1 := &App{palette: Light()}
	wireTestRPC(tst, a1)
	reposKey := wbReposCacheKey(wbScopeWorkspace, []projects.Project{p1, p2})
	a1.wbSaveCachedRepos(reposKey, []*wbRepo{r1, r2})
	if _, ok := daemon.cacheGet(wbReposCacheTable, reposKey); !ok {
		tst.Fatal("expected wb_repos written through daemon cache.put")
	}

	logKey := wbLogCacheKey(wbScopeWorkspace, "", []*wbRepo{r1, r2})
	now := time.Now().Truncate(time.Second)
	srcLog := &wbLog{
		multi: true,
		entries: []wbLogEntry{
			{repo: r1, commit: protocol.GitCommit{Hash: "aaa1111", Subject: "feat: sched", AuthorName: "alice", CommittedAt: now}},
			{repo: r2, commit: protocol.GitCommit{Hash: "bbb2222", Subject: "fix: dy", AuthorName: "bob", CommittedAt: now.Add(-time.Minute)}},
		},
		branches: []protocol.GitBranch{{Name: "feature-sched"}},
		tags:     []protocol.GitTag{{Name: "v1.0.0"}},
		hasMore:  true,
	}
	a1.wbSaveCachedLog(logKey, srcLog)

	// Fresh App instance simulates restart with a cold in-memory mirror.
	a2 := &App{palette: Light()}
	wireTestRPC(tst, a2)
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
