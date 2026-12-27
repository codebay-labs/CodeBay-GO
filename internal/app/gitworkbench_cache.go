package app

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitgraph"
	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

const (
	wbReposCacheTable = "wb_repos"
	wbLogCacheTable   = "wb_log"
	wbMaxCachedLog    = 200
)

type cachedWBRepo struct {
	Project     projects.Project     `json:"project"`
	Root        string               `json:"root"`
	Branch      string               `json:"branch"`
	DetachedOID string               `json:"detachedOID,omitempty"`
	Upstream    string               `json:"upstream,omitempty"`
	Ahead       int                  `json:"ahead,omitempty"`
	Behind      int                  `json:"behind,omitempty"`
	Changes     []gitread.FileChange `json:"changes,omitempty"`
	Op          gitread.Operation    `json:"op,omitempty"`
	Remotes     []gitread.Remote     `json:"remotes,omitempty"`
	Stashes     []gitwrite.Stash     `json:"stashes,omitempty"`
}

type cachedWBLogEntry struct {
	RepoKey string        `json:"repoKey"`
	Commit  gitlog.Commit `json:"commit"`
}

type cachedWBLog struct {
	Entries  []cachedWBLogEntry `json:"entries"`
	Branches []gitread.Branch   `json:"branches,omitempty"`
	Tags     []gitread.Tag      `json:"tags,omitempty"`
	HasMore  bool               `json:"hasMore,omitempty"`
	Trunc    bool               `json:"trunc,omitempty"`
}

func wbSeedsHaveRemote(seeds []projects.Project) bool {
	for _, s := range seeds {
		if s.Remote != "" {
			return true
		}
	}
	return false
}

func wbTargetsHaveRemote(targets []*wbRepo) bool {
	for _, r := range targets {
		if r != nil && r.project.Remote != "" {
			return true
		}
	}
	return false
}

func wbReposCacheKey(scope int, seeds []projects.Project) string {
	keys := make([]string, 0, len(seeds))
	for _, s := range seeds {
		keys = append(keys, s.Remote+":"+filepath.Clean(s.Path))
	}
	sort.Strings(keys)
	return fmt.Sprintf("s%d|%s", scope, strings.Join(keys, "\x00"))
}

func (a *App) wbSaveCachedRepos(key string, repos []*wbRepo) {
	if a.remoteCache == nil || key == "" || len(repos) == 0 {
		return
	}
	out := make([]cachedWBRepo, 0, len(repos))
	for _, r := range repos {
		if r == nil || r.err != "" {
			continue
		}
		out = append(out, cachedWBRepo{
			Project:     r.project,
			Root:        r.root,
			Branch:      r.branch,
			DetachedOID: r.detachedOID,
			Upstream:    r.upstream,
			Ahead:       r.ahead,
			Behind:      r.behind,
			Changes:     r.changes,
			Op:          r.op,
			Remotes:     r.remotes,
			Stashes:     r.stashes,
		})
	}
	if len(out) == 0 {
		return
	}
	if raw, err := json.Marshal(out); err == nil {
		a.remoteCache.Put(wbReposCacheTable, key, string(raw))
	}
}

func (a *App) wbLoadCachedRepos(key string) ([]*wbRepo, bool) {
	if a.remoteCache == nil || key == "" {
		return nil, false
	}
	raw, ok := a.remoteCache.Get(wbReposCacheTable, key)
	if !ok {
		return nil, false
	}
	var cached []cachedWBRepo
	if err := json.Unmarshal([]byte(raw), &cached); err != nil || len(cached) == 0 {
		return nil, false
	}
	out := make([]*wbRepo, 0, len(cached))
	for _, c := range cached {
		out = append(out, &wbRepo{
			project:     c.Project,
			root:        c.Root,
			branch:      c.Branch,
			detachedOID: c.DetachedOID,
			upstream:    c.Upstream,
			ahead:       c.Ahead,
			behind:      c.Behind,
			changes:     c.Changes,
			op:          c.Op,
			remotes:     c.Remotes,
			stashes:     c.Stashes,
			loaded:      true,
		})
	}
	return out, true
}

func wbLogCacheKey(scope int, repoKey string, targets []*wbRepo) string {
	if repoKey != "" && len(targets) == 1 {
		return "repo|" + repoKey
	}
	keys := make([]string, 0, len(targets))
	for _, r := range targets {
		if r != nil {
			keys = append(keys, r.key())
		}
	}
	sort.Strings(keys)
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join(keys, "\x00")))
	return fmt.Sprintf("multi|s%d|%x", scope, h.Sum64())
}

func (a *App) wbSaveCachedLog(key string, log *wbLog) {
	if a.remoteCache == nil || key == "" || log == nil || log.err != "" || len(log.entries) == 0 {
		return
	}
	n := len(log.entries)
	if n > wbMaxCachedLog {
		n = wbMaxCachedLog
	}
	entries := make([]cachedWBLogEntry, 0, n)
	for _, e := range log.entries[:n] {
		if e.repo == nil {
			continue
		}
		entries = append(entries, cachedWBLogEntry{
			RepoKey: e.repo.key(),
			Commit:  e.commit,
		})
	}
	payload := cachedWBLog{
		Entries:  entries,
		Branches: log.branches,
		Tags:     log.tags,
		HasMore:  log.hasMore,
		Trunc:    log.trunc,
	}
	if raw, err := json.Marshal(payload); err == nil {
		a.remoteCache.Put(wbLogCacheTable, key, string(raw))
	}
}

func (a *App) wbLoadCachedLog(key string, targets []*wbRepo, log *wbLog) bool {
	if a.remoteCache == nil || key == "" || log == nil {
		return false
	}
	raw, ok := a.remoteCache.Get(wbLogCacheTable, key)
	if !ok {
		return false
	}
	var payload cachedWBLog
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload.Entries) == 0 {
		return false
	}
	byKey := make(map[string]*wbRepo, len(targets))
	for _, r := range targets {
		if r != nil {
			byKey[r.key()] = r
		}
	}
	entries := make([]wbLogEntry, 0, len(payload.Entries))
	for _, ce := range payload.Entries {
		r := byKey[ce.RepoKey]
		if r == nil {
			continue
		}
		entries = append(entries, wbLogEntry{repo: r, commit: ce.Commit})
	}
	if len(entries) == 0 {
		return false
	}
	log.entries = entries
	log.branches = payload.Branches
	log.tags = payload.Tags
	log.hasMore = payload.HasMore
	log.trunc = payload.Trunc
	log.loaded = true
	if !log.multi {
		commits := make([]gitlog.Commit, len(entries))
		for i, e := range entries {
			commits[i] = e.commit
		}
		log.commits = commits
		log.rows = gitgraph.Lanes(commits)
		log.graphWidth = wbGraphWidth(log.rows)
	}
	return true
}
