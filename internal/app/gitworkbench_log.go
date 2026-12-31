package app

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// wbLogEntry binds one commit to the repository it belongs to, enabling both
// single-repo lane graphs and multi-repo time-merged histories.
type wbLogEntry struct {
	repo   *wbRepo
	commit protocol.GitCommit
}

// wbLog holds the wide IDEA Git Log state: filters, branch tree, rows, and detail+inline diff.
type wbLog struct {
	repo    string // non-empty when viewing a single repository
	repoKey string // "" = all repos in scope (when >1), or specific repo.key()
	multi   bool

	entries []wbLogEntry
	commits []protocol.GitCommit // populated in single-repo mode for graph & rebase
	rows    []protocol.GitGraphRow
	hasMore bool
	trunc   bool
	loading bool
	loaded  bool
	err     string

	// Filter bar state
	filter        string
	caseSensitive bool
	regex         bool
	limit         int
	revision      string // "" = HEAD, "--all" = all refs, or specific branch/tag
	author        string
	datePreset    string // "", "today", "7d", "30d"
	noMerges      bool
	topo          bool
	showBranches  bool
	showDetails   bool

	branches []protocol.GitBranch
	tags     []protocol.GitTag

	selected   int
	listState  *listStateUI
	graphWidth float32
	detail     *wbCommitDetail
}

// wbCommitDetail holds the chosen commit's files and inline diff preview.
type wbCommitDetail struct {
	repo     *wbRepo
	hash     string
	files    []protocol.GitCommitFile
	loading  bool
	err      string
	selected int

	inlinePath    string
	inlinePatch   *protocol.GitDiffPatch
	inlineDiff    *editor.DiffState
	inlineLoading bool
	inlineErr     string
}

func (a *App) ensureWorkbenchLog() {
	st := a.workbench
	if st == nil || len(st.repos) == 0 || (st.loading && !st.loaded) {
		return
	}
	if st.log != nil && (st.log.loading || st.log.loaded) {
		return
	}
	a.loadWorkbenchLog(false)
}

func wbSinceForPreset(preset string) time.Time {
	now := time.Now()
	switch preset {
	case "today":
		y, m, d := now.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	case "7d":
		return now.AddDate(0, 0, -7)
	case "30d":
		return now.AddDate(0, 0, -30)
	}
	return time.Time{}
}

// loadWorkbenchLog reads the commit history for either a single repository (with
// topological lane graph) or all repositories in scope (time-merged multi-repo log).
func (a *App) loadWorkbenchLog(keepSelection bool) {
	st := a.workbench
	if st == nil || len(st.repos) == 0 {
		return
	}
	old := st.log
	if st.logCancel != nil {
		st.logCancel()
	}
	pageSize := a.wbLogPageSize()

	repoKey := ""
	if len(st.repos) == 1 {
		repoKey = st.repos[0].key()
	}
	filter, revision, author, datePreset := "", "", "", ""
	caseSensitive, regex, noMerges, topo := false, false, false, false
	showBranches, showDetails := true, true
	limit := pageSize

	if old != nil {
		repoKey = old.repoKey
		filter = old.filter
		caseSensitive = old.caseSensitive
		regex = old.regex
		revision = old.revision
		author = old.author
		datePreset = old.datePreset
		noMerges = old.noMerges
		topo = old.topo
		showBranches = old.showBranches
		showDetails = old.showDetails
		if old.limit > 0 {
			limit = old.limit
		}
	}

	// Resolve target repos for this log query.
	var targets []*wbRepo
	if repoKey != "" {
		for _, r := range st.repos {
			if r.key() == repoKey && r.root != "" {
				targets = append(targets, r)
				break
			}
		}
	}
	if len(targets) == 0 {
		repoKey = ""
		for _, r := range st.repos {
			if r.root != "" {
				targets = append(targets, r)
			}
		}
	}
	if len(targets) == 0 {
		return
	}
	singleRepo := ""
	multi := len(targets) > 1
	if !multi {
		singleRepo = filepath.Clean(targets[0].root)
		repoKey = targets[0].key()
	}

	keepKey := ""
	if keepSelection && old != nil && old.selected >= 0 && old.selected < len(old.entries) {
		e := old.entries[old.selected]
		keepKey = e.repo.key() + "\x00" + e.commit.Hash
	}

	st.logGeneration++
	generation := st.logGeneration
	log := &wbLog{
		repo:          singleRepo,
		repoKey:       repoKey,
		multi:         multi,
		loading:       true,
		selected:      -1,
		filter:        filter,
		caseSensitive: caseSensitive,
		regex:         regex,
		limit:         limit,
		revision:      revision,
		author:        author,
		datePreset:    datePreset,
		noMerges:      noMerges,
		topo:          topo,
		showBranches:  showBranches,
		showDetails:   showDetails,
	}
	st.log = log

	isDefaultLog := strings.TrimSpace(filter) == "" &&
		strings.TrimSpace(revision) == "" &&
		strings.TrimSpace(author) == "" &&
		strings.TrimSpace(datePreset) == "" &&
		!noMerges && !topo
	hasRemoteTargets := wbTargetsHaveRemote(targets)
	logCacheKey := wbLogCacheKey(wbScopeWorkspace, repoKey, targets)
	if isDefaultLog && hasRemoteTargets {
		if old != nil && old.loaded && len(old.entries) > 0 && old.repoKey == repoKey && old.multi == multi {
			byKey := make(map[string]*wbRepo, len(targets))
			for _, r := range targets {
				byKey[r.key()] = r
			}
			remapped := make([]wbLogEntry, 0, len(old.entries))
			for _, e := range old.entries {
				if e.repo != nil {
					if nr := byKey[e.repo.key()]; nr != nil {
						remapped = append(remapped, wbLogEntry{repo: nr, commit: e.commit})
					}
				}
			}
			if len(remapped) > 0 {
				log.entries = remapped
				log.branches = old.branches
				log.tags = old.tags
				log.hasMore = old.hasMore
				log.trunc = old.trunc
				log.commits = old.commits
				log.rows = old.rows
				log.graphWidth = old.graphWidth
				log.loaded = true
			}
		}
	}

	since := wbSinceForPreset(datePreset)
	opts := protocol.GitLogOptions{
		Limit:      limit,
		Grep:       strings.TrimSpace(filter),
		IgnoreCase: !caseSensitive,
		Regex:      regex,
		Revision:   revision,
		Author:     strings.TrimSpace(author),
		Since:      since,
		NoMerges:   noMerges,
		Topo:       topo,
	}

	hydrate := isDefaultLog && hasRemoteTargets && !log.loaded
	ctx, cancel := context.WithTimeout(backgroundGit(context.Background()), 25*time.Second)
	st.logCancel = cancel
	go func(targets []*wbRepo) {
		defer cancel()
		if hydrate {
			cached := &wbLog{multi: multi}
			if a.wbLoadCachedLog(logCacheKey, targets, cached) {
				a.post(func() {
					if a.workbench != st || st.logGeneration != generation || st.log != log || ctx.Err() != nil || log.loaded {
						return
					}
					log.entries = cached.entries
					log.branches = cached.branches
					log.tags = cached.tags
					log.rows = cached.rows
					log.commits = cached.commits
					log.graphWidth = cached.graphWidth
					log.hasMore = cached.hasMore
					log.trunc = cached.trunc
					log.loaded = true
				})
			}
		}
		var err error

		var entries []wbLogEntry
		var hasMore, trunc bool
		var branches []protocol.GitBranch
		var tags []protocol.GitTag

		if len(targets) == 1 {
			r := targets[0]
			gateway := a.gitForProject(r.project)
			page, lerr := gateway.Log(ctx, r.root, opts)
			if lerr != nil {
				err = lerr
			} else {
				for _, cm := range page.Commits {
					entries = append(entries, wbLogEntry{repo: r, commit: cm})
				}
				hasMore = page.HasMore
				trunc = page.Truncated
			}
			if err == nil {
				branches, _ = gateway.Branches(ctx, r.root, "HEAD")
				tags, _ = gateway.Tags(ctx, r.root)
			}
		} else {
			// Multi-repo aggregated log: read in parallel with bounded concurrency and merge by timestamp desc.
			perRepoLimit := limit
			mOpts := opts
			mOpts.Limit = perRepoLimit
			sem := make(chan struct{}, 6)
			var mu sync.Mutex
			var wg sync.WaitGroup
			var firstErr error
			failedHosts := map[string]bool{}
			for _, r := range targets {
				wg.Add(1)
				go func(r *wbRepo) {
					defer wg.Done()
					select {
					case sem <- struct{}{}:
					case <-ctx.Done():
						return
					}
					defer func() { <-sem }()
					mu.Lock()
					failed := failedHosts[r.project.Remote]
					mu.Unlock()
					if failed {
						return
					}
					page, lerr := a.gitForProject(r.project).Log(ctx, r.root, mOpts)
					mu.Lock()
					defer mu.Unlock()
					if lerr != nil {
						if hostScanUnavailable(lerr) && r.project.Remote != "" {
							failedHosts[r.project.Remote] = true
						}
						if firstErr == nil {
							firstErr = lerr
						}
						return
					}
					for _, cm := range page.Commits {
						entries = append(entries, wbLogEntry{repo: r, commit: cm})
					}
					if page.HasMore {
						hasMore = true
					}
					if page.Truncated {
						trunc = true
					}
				}(r)
			}
			wg.Wait()
			if len(entries) == 0 && firstErr != nil {
				err = firstErr
			}
			sort.SliceStable(entries, func(i, j int) bool {
				ti := entries[i].commit.CommittedAt
				if ti.IsZero() {
					ti = entries[i].commit.AuthoredAt
				}
				tj := entries[j].commit.CommittedAt
				if tj.IsZero() {
					tj = entries[j].commit.AuthoredAt
				}
				return ti.After(tj)
			})
			if len(entries) > limit && limit > 0 {
				entries = entries[:limit]
				hasMore = true
			}
			if len(targets) > 0 {
				gateway := a.gitForProject(targets[0].project)
				branches, _ = gateway.Branches(ctx, targets[0].root, "HEAD")
				tags, _ = gateway.Tags(ctx, targets[0].root)
			}
		}

		var commits []protocol.GitCommit
		var rows []protocol.GitGraphRow
		var graphWidth float32
		if !multi {
			commits = make([]protocol.GitCommit, len(entries))
			for i, e := range entries {
				commits[i] = e.commit
			}
			rows = protocol.GitLanes(commits)
			graphWidth = wbGraphWidth(rows)
		}
		if isDefaultLog && hasRemoteTargets && err == nil && ctx.Err() == nil {
			a.wbSaveCachedLog(logCacheKey, &wbLog{entries: entries, branches: branches, tags: tags, hasMore: hasMore, trunc: trunc})
		}
		canceled := ctx.Err() == context.Canceled
		a.post(func() {
			if a.workbench != st || st.logGeneration != generation || st.log != log || canceled {
				return
			}
			log.loading = false
			log.loaded = true
			if err != nil {
				log.err = err.Error()
				return
			}
			log.branches = branches
			log.tags = tags
			log.entries = entries
			log.hasMore = hasMore
			log.trunc = trunc

			if !multi {
				log.commits = commits
				log.rows = rows
				log.graphWidth = graphWidth
			}
			st.logCancel = nil

			if len(entries) > 0 {
				index := 0
				if keepKey != "" {
					for i, e := range entries {
						if e.repo.key()+"\x00"+e.commit.Hash == keepKey {
							index = i
							break
						}
					}
				}
				log.selected = index
				a.loadWorkbenchCommit(log, entries[index].repo, entries[index].commit.Hash)
			}
		})
	}(targets)
}

func (a *App) reloadWorkbenchLog() {
	a.loadWorkbenchLog(true)
}

func (a *App) loadWorkbenchCommit(log *wbLog, repo *wbRepo, hash string) {
	if log == nil || repo == nil || hash == "" {
		return
	}
	if log.detail != nil && log.detail.hash == hash && log.detail.repo == repo && (log.detail.loading || log.detail.err == "") {
		return
	}
	detail := &wbCommitDetail{repo: repo, hash: hash, loading: true, selected: -1}
	log.detail = detail
	st := a.workbench
	root := repo.root
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		files, err := a.gitForProject(repo.project).CommitFiles(ctx, root, hash)
		a.post(func() {
			if a.workbench != st || st == nil || st.log != log || log.detail != detail {
				return
			}
			detail.loading = false
			if err != nil {
				detail.err = err.Error()
				return
			}
			detail.files = files
			if len(files) > 0 {
				detail.selected = 0
				a.loadWorkbenchInlineCommitDiff(log, detail, files[0].Path)
			}
		})
	}()
}

func (a *App) loadWorkbenchInlineCommitDiff(log *wbLog, detail *wbCommitDetail, path string) {
	if log == nil || detail == nil || detail.repo == nil || path == "" {
		return
	}
	if detail.inlinePath == path && (detail.inlineLoading || detail.inlinePatch != nil) {
		return
	}
	detail.inlinePath = path
	detail.inlinePatch = nil
	detail.inlineDiff = nil
	detail.inlineErr = ""
	detail.inlineLoading = true
	st := a.workbench
	root := detail.repo.root
	hash := detail.hash
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		patch, err := a.gitForProject(detail.repo.project).CommitPatch(ctx, root, hash, path)
		a.post(func() {
			if a.workbench != st || st == nil || st.log != log || log.detail != detail || detail.inlinePath != path {
				return
			}
			detail.inlineLoading = false
			if err != nil {
				detail.inlineErr = err.Error()
				return
			}
			detail.inlinePatch = &patch
			diffSt := &editor.DiffState{
				Layout:       editor.DiffUnified,
				LineHeight:   1.5,
				Theme:        a.readOnlyEditorTheme(),
				Indicators:   editor.DiffBars,
				Inline:       editor.DiffInlineWordAlt,
				ContextLines: 3,
				Font:         a.editorFont(),
				TabSize:      a.editorTabSize(),
			}
			diffSt.SetPatch(editorPatch(&patch))
			detail.inlineDiff = diffSt
		})
	}()
}

func wbGraphWidth(rows []protocol.GitGraphRow) float32 {
	lanes := 1
	for _, row := range rows {
		if row.LaneCount > lanes {
			lanes = row.LaneCount
		}
	}
	width := 16 + float32(lanes)*12
	if width < 32 {
		width = 32
	}
	if width > 150 {
		width = 150
	}
	return width
}

func (a *App) wbLaneColor(key string) s.Color {
	p := a.palette
	colors := []s.Color{p.Brand, p.Purple, p.Cyan, p.Gold, p.Green, p.Amber}
	if len(colors) == 0 {
		return p.Ink
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(key))
	return colors[int(hash.Sum32())%len(colors)]
}

// wbLogWorkbench renders the wide IDEA 3-column Git Log view in the main pane:
// Filter bar -> [Branches Tree | Commit Graph Table | Details + Files + Inline Diff].
func (a *App) wbLogWorkbench() {
	st := a.workbench
	if st == nil {
		return
	}
	a.ensureWorkbenchLog()
	log := st.log
	p := a.palette
	if log == nil {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(t("读取提交历史…", "Reading commit history…")).Style(s.FontSize(11), s.TextColor(p.Faint))
		})
		return
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		a.wbLogFilterBar(log)
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			if log.showBranches {
				a.wbLogBranchesTree(log)
				ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(p.Separator))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(280), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
				a.wbLogTable(log)
			})
			if log.showDetails {
				ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(p.Separator))
				ui.Column().Style(s.Width(st.detailsWidth), s.NoShrink(true), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
					a.wbWatchLogDetails(log)
				})
			}
		})
	})
}

func (a *App) wbLogFilterBar(log *wbLog) {
	st := a.workbench
	p := a.palette
	ui.Row().Style(s.Height(36), s.Padding(0, 10), s.Gap(6), s.Align(s.Center)).Children(func() {
		// Text / Hash search with Cc and .* toggles
		well := ui.Row().Style(s.Height(panelControlHeight), s.Width(240), s.PaddingStart(8), s.PaddingEnd(4), s.Gap(4), panelFieldStyle(p), s.Align(s.Center))
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
			}
			input := ui.TextInput(bindUI(&log.filter)).Placeholder(t("搜索文本或哈希…", "Text or hash…"))
			input.Style(s.FontSize(listItemFont), s.Width(s.Fill), s.Background(p.DrawerWell), s.BorderWidth(1), s.BorderColor(p.DrawerWell))
			input.OnSubmit(func() {
				a.reloadWorkbenchLog()
			})
			input.OnChange(func() {
				if strings.TrimSpace(log.filter) == "" {
					a.reloadWorkbenchLog()
				}
			})
			ccBtn := ui.Button("Cc").Tooltip(t("区分大小写", "Case sensitive")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius))
			if log.caseSensitive {
				ccBtn.Style(s.Background(p.SelectedRow))
			}
			ccBtn.OnClick(func() {
				log.caseSensitive = !log.caseSensitive
				a.reloadWorkbenchLog()
			})
			rxBtn := ui.Button(".*").Tooltip(t("正则表达式", "Regular expression")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius))
			if log.regex {
				rxBtn.Style(s.Background(p.SelectedRow))
			}
			rxBtn.OnClick(func() {
				log.regex = !log.regex
				a.reloadWorkbenchLog()
			})
		})

		// Repo filter (when >1 repo)
		if len(st.repos) > 1 {
			repoLabel := fmt.Sprintf(t("仓库: 全部 (%d)", "Repo: All (%d)"), len(st.repos))
			if log.repoKey != "" {
				for _, r := range st.repos {
					if r.key() == log.repoKey {
						repoLabel = t("仓库: ", "Repo: ") + r.displayName()
						break
					}
				}
			}
			rBtn := ui.Button(repoLabel+" ▾").Style(s.FontSize(actionFont), s.Height(panelToolHeight), s.Radius(panelControlRadius))
			rBtn.PopoverMenuButton(func(m *ui.Menu) {
				m.Item(fmt.Sprintf(t("全部仓库 (%d)", "All Repositories (%d)"), len(st.repos))).Checked(log.repoKey == "").OnClick(func() {
					log.repoKey = ""
					a.reloadWorkbenchLog()
				})
				m.Separator()
				for _, r := range st.repos {
					r := r
					m.Item(r.displayName()).Checked(log.repoKey == r.key()).OnClick(func() {
						log.repoKey = r.key()
						a.reloadWorkbenchLog()
					})
				}
			})
		}

		// Branch revision chip
		a.wbBranchPicker(log)

		// Author filter chip
		authorLabel := t("作者 ▾", "User ▾")
		if log.author != "" {
			authorLabel = t("作者: ", "User: ") + log.author + " ▾"
		}
		aBtn := ui.Button(authorLabel).Style(s.FontSize(actionFont), s.Height(panelToolHeight), s.Radius(panelControlRadius))
		aBtn.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(t("全部作者", "All Authors")).Checked(log.author == "").OnClick(func() {
				log.author = ""
				a.reloadWorkbenchLog()
			})
			seen := map[string]bool{}
			for _, e := range log.entries {
				name := strings.TrimSpace(e.commit.AuthorName)
				if name != "" && !seen[name] {
					seen[name] = true
					m.Item(name).Checked(log.author == name).OnClick(func() {
						log.author = name
						a.reloadWorkbenchLog()
					})
				}
			}
		})

		// Date preset chip
		dateLabel := t("日期 ▾", "Date ▾")
		switch log.datePreset {
		case "today":
			dateLabel = t("今天 ▾", "Today ▾")
		case "7d":
			dateLabel = t("近 7 天 ▾", "7 days ▾")
		case "30d":
			dateLabel = t("近 30 天 ▾", "30 days ▾")
		}
		dBtn := ui.Button(dateLabel).Style(s.FontSize(actionFont), s.Height(panelToolHeight), s.Radius(panelControlRadius))
		dBtn.PopoverMenuButton(func(m *ui.Menu) {
			presets := []struct{ k, l string }{
				{"", t("全部时间", "Any time")},
				{"today", t("今天", "Today")},
				{"7d", t("近 7 天", "Last 7 days")},
				{"30d", t("近 30 天", "Last 30 days")},
			}
			for _, pr := range presets {
				pr := pr
				m.Item(pr.l).Checked(log.datePreset == pr.k).OnClick(func() {
					log.datePreset = pr.k
					a.reloadWorkbenchLog()
				})
			}
		})

		// Options menu (No merges, Topo order)
		optBtn := a.headerButton("ellipsis", t("日志选项", "Log options"), log.noMerges || log.topo, nil)
		optBtn.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(t("隐藏 Merge 提交", "Hide Merge Commits")).Checked(log.noMerges).OnClick(func() {
				log.noMerges = !log.noMerges
				a.reloadWorkbenchLog()
			})
			m.Item(t("拓扑排序 (--topo-order)", "Topological Order")).Checked(log.topo).OnClick(func() {
				log.topo = !log.topo
				a.reloadWorkbenchLog()
			})
			m.Separator()
			m.Item(t("清除所有过滤条件", "Clear All Filters")).OnClick(func() {
				log.filter, log.revision, log.author, log.datePreset = "", "", "", ""
				log.caseSensitive, log.regex, log.noMerges = false, false, false
				a.reloadWorkbenchLog()
			})
		})

		ui.Spacer()

		a.headerButton("git-branch", t("显示 / 隐藏分支树", "Toggle Branches Tree"), log.showBranches, func() {
			log.showBranches = !log.showBranches
		})
		a.headerButton("panels", t("显示 / 隐藏提交详情", "Toggle Commit Details"), log.showDetails, func() {
			log.showDetails = !log.showDetails
		})
		a.headerButton("refresh", t("刷新日志", "Refresh log"), log.loading, a.reloadWorkbenchLog)
	})
}

func (a *App) wbLogBranchesTree(log *wbLog) {
	p := a.palette
	ui.Column().Style(s.Width(156), s.NoShrink(true), s.MinHeight(0), s.Padding(6, 6), s.Gap(2), s.Overflow(s.Clip)).Children(func() {
		a.wbLogTreeItem(log, "--all", t("全部分支", "All Branches"), p.Brand, false)
		a.wbLogTreeItem(log, "", t("HEAD (当前)", "HEAD (Current)"), p.Green, false)

		ui.ScrollView().TrackScroll(a.scrollState("wb-log-branches:"+log.repoKey)).Style(s.Grow(1), s.MinHeight(0), s.Gap(1)).Children(func() {
			locals := localBranches(log.branches)
			remotes := remoteBranches(log.branches)
			if len(locals) > 0 {
				ui.Textf(t("本地 (%d)", "Local (%d)"), len(locals)).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Padding(6, 6, 2, 6))
				for _, b := range locals {
					a.wbLogTreeItem(log, b.Name, b.Name, p.Ink, true)
				}
			}
			if len(remotes) > 0 {
				ui.Textf(t("远程 (%d)", "Remote (%d)"), len(remotes)).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Padding(6, 6, 2, 6))
				for _, b := range remotes {
					a.wbLogTreeItem(log, b.Name, b.Name, p.Cyan, true)
				}
			}
			if len(log.tags) > 0 {
				ui.Textf(t("标签 (%d)", "Tags (%d)"), len(log.tags)).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Padding(6, 6, 2, 6))
				for _, tg := range log.tags {
					a.wbLogTreeItem(log, tg.Name, tg.Name, p.Gold, true)
				}
			}
		})
	})
}

func (a *App) wbLogTreeItem(log *wbLog, rev, label string, ink s.Color, mono bool) {
	p := a.palette
	active := log.revision == rev
	row := ui.Row().Key("lt:"+rev).Style(s.Height(panelToolHeight), s.Padding(0, 8), s.Gap(5), s.Radius(panelRowRadius), s.Align(s.Center))
	switch {
	case active:
		row.Style(s.Background(p.SelectedRow))
	default:
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	row.Children(func() {
		txt := ui.Text(label).Style(s.FontSize(listItemFont), s.TextColor(ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		if mono {
			txt.Style(s.Font(homeMonoFont), s.FontSize(listItemFont))
		}
		if active {
			txt.Style(s.FontWeight(s.Bold))
		}
	})
	row.OnClick(func() {
		log.revision = rev
		a.reloadWorkbenchLog()
	})
}

func (a *App) wbBranchPicker(log *wbLog) {
	p := a.palette
	label := log.revision
	switch label {
	case "":
		label = "HEAD"
	case "--all":
		label = t("全部分支", "All")
	}
	button := ui.Button("").Tooltip(t("选择分支 / 修订", "Select branch / revision")).Style(s.Padding(2, 8), s.Height(panelToolHeight), s.Radius(panelControlRadius))
	button.Children(func() {
		ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
			}
			ui.Text(label).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxWidth(100), s.Ellipsis("…"))
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(svg).Style(s.Width(9), s.Height(9), s.TextColor(p.Faint))
			}
		})
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		m.Item(t("HEAD（当前分支）", "HEAD (current branch)")).Checked(log.revision == "").OnClick(func() {
			log.revision = ""
			a.reloadWorkbenchLog()
		})
		m.Item(t("全部分支 (--all)", "All Branches (--all)")).Checked(log.revision == "--all").OnClick(func() {
			log.revision = "--all"
			a.reloadWorkbenchLog()
		})
		if locals := localBranches(log.branches); len(locals) > 0 {
			m.Separator()
			for _, branch := range locals {
				m.Item(branch.Name).Checked(log.revision == branch.Name).OnClick(func() {
					log.revision = branch.Name
					a.reloadWorkbenchLog()
				})
			}
		}
	})
}

// wbLogPane is kept for backward compatibility if called directly.
func (a *App) wbLogPane() {
	a.wbLogWorkbench()
}

func (a *App) wbLogTable(log *wbLog) {
	p := a.palette
	if log.loading && len(log.entries) == 0 {
		ui.Column().Style(s.Grow(1), s.Padding(12, 16), s.Gap(8)).Children(func() {
			for i := 0; i < 8; i++ {
				ui.Box().Style(s.Height(16), s.Radius(panelBadgeRadius), s.Background(p.Raised))
			}
		})
		return
	}
	if log.err != "" {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
			ui.Text(t("读取日志失败：", "Could not read the log: ")+log.err).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(4), s.MaxWidth(420), s.TextAlign(s.Center))
			ui.Button(t("重试", "Retry")).Style(s.FontSize(11)).OnClick(func() {
				a.reloadWorkbenchLog()
			})
		})
		return
	}
	if len(log.entries) == 0 {
		ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
			ui.Text(t("没有匹配的提交。", "No commits match.")).Style(s.FontSize(11), s.TextColor(p.Muted))
			if strings.TrimSpace(log.filter) != "" || log.author != "" || log.datePreset != "" || log.revision != "" {
				ui.Button(t("清除过滤", "Clear filter")).Style(s.FontSize(actionFont), s.Height(panelToolHeight), s.Radius(panelControlRadius)).OnClick(func() {
					log.filter, log.author, log.datePreset, log.revision = "", "", "", ""
					a.reloadWorkbenchLog()
				})
			}
		})
		return
	}

	// Column headers
	ui.Row().Style(s.Height(panelToolHeight), s.Padding(0, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
		if log.multi {
			ui.Text(t("仓库", "Repo")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Width(92), s.NoShrink(true), s.SingleLine(true))
		} else {
			ui.Text(t("图谱", "Graph")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Width(log.graphWidth), s.NoShrink(true), s.SingleLine(true))
		}
		ui.Text(t("提交信息", "Commit Message")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Grow(1), s.MinWidth(100), s.SingleLine(true))
		ui.Text(t("作者", "Author")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Width(78), s.NoShrink(true), s.SingleLine(true))
		ui.Text(t("时间", "Date")).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Faint), s.Width(76), s.TextAlign(s.End), s.NoShrink(true), s.SingleLine(true))
	})
	ui.Box().Style(s.Height(1), s.Background(p.Separator))

	if log.listState == nil {
		log.listState = &listStateUI{
			Selected: &log.selected,
			// Let the list own both click gestures so row content cannot steal selection.
			OnSelect: func(i int) {
				e := log.entries[i]
				a.loadWorkbenchCommit(log, e.repo, e.commit.Hash)
			},
			OnActivate: func(i int) {
				e := log.entries[i]
				a.openCommitTab(e.repo.project, e.commit.Hash)
			},
			Key: func(i int) any {
				if i < 0 || i >= len(log.entries) {
					return i
				}
				return log.entries[i].repo.key() + ":" + log.entries[i].commit.Hash
			},
		}
	}
	listTheme := *a.palette.Theme()
	listTheme.Background = s.Transparent
	listTheme.Accent, listTheme.AccentText = p.SelectedRow, p.Ink
	listTheme.SurfaceHover = p.Hover
	listTheme.Radius = panelRowRadius
	ui.Themed(&listTheme).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		listUI(log.listState, len(log.entries), func(i int) {
			a.wbLogRow(log, i)
		}).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	})

}

// wbLogFooterItems renders the log summary inline in the workspace footer:
// loaded count, truncation notice, and Load more action.
func (a *App) wbLogFooterItems() {
	if a.workbench == nil || a.workbench.mainView != wbViewLog || a.workbench.log == nil || !a.workbench.log.loaded {
		return
	}
	log := a.workbench.log
	p := a.palette
	ui.Textf(t("已加载 %d 条提交", "%d commits loaded"), len(log.entries)).Style(
		s.FontSize(metaFont), s.TextColor(p.Faint), s.SingleLine(true), s.NoShrink(true))
	if log.trunc {
		ui.Text(t("（已截断）", "(truncated)")).Style(
			s.FontSize(metaFont), s.TextColor(p.Amber), s.SingleLine(true), s.NoShrink(true))
	}
	if log.hasMore {
		ui.Button(t("加载更多", "Load more")).Style(
			s.FontSize(metaFont), s.Height(20), s.Padding(0, 8), s.Radius(panelControlRadius), s.NoShrink(true),
		).OnClick(func() {
			log.limit += a.wbLogPageSize()
			a.reloadWorkbenchLog()
		})
	}
}

func (a *App) wbLogRow(log *wbLog, i int) {
	p := a.palette
	entry := log.entries[i]
	commit := entry.commit
	const rowHeight = 28
	row := ui.Row().Key(entry.repo.key()+":"+commit.Hash).Style(s.Height(rowHeight), s.Padding(0, 10), s.Gap(8), s.Align(s.Center))
	row.ContextMenu(func(m *ui.Menu) { a.wbCommitMenu(m, log, i) })
	row.Children(func() {
		if log.multi {
			ui.Row().Style(s.Width(92), s.Gap(5), s.Align(s.Center), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(entry.repo.repoColor(p)), s.NoShrink(true))
				ui.Text(entry.repo.displayName()).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
			})
		} else if i < len(log.rows) {
			graphRow := log.rows[i]
			ui.Box().Style(s.Width(log.graphWidth), s.Height(rowHeight), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
				a.drawWBGraphRow(painter, r, graphRow)
			})
		} else {
			ui.Box().Style(s.Width(log.graphWidth), s.NoShrink(true))
		}

		// Refs pills + Subject
		ui.Row().Style(s.Grow(1), s.MinWidth(100), s.Gap(5), s.Align(s.Center), s.Overflow(s.Clip)).Children(func() {
			shown := 0
			for _, ref := range commit.Refs {
				if shown >= 2 {
					ui.Textf("+%d", len(commit.Refs)-shown).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.NoShrink(true))
					break
				}
				a.wbRefPill(ref)
				shown++
			}
			ui.Text(commit.Subject).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
		})

		ui.Text(commit.AuthorName).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Width(78), s.SingleLine(true), s.Ellipsis("…"), s.NoShrink(true))
		ui.Text(wbCommitDate(commit)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Faint), s.Width(76), s.TextAlign(s.End), s.SingleLine(true), s.NoShrink(true))
	})
}

func (a *App) wbRefPill(ref string) {
	p := a.palette
	bg, ink := hexaAlpha(p.Brand, 0.14), p.Brand
	switch {
	case ref == "HEAD":
		bg, ink = hexaAlpha(p.Green, 0.18), p.Green
	case strings.Contains(ref, "/"):
		bg, ink = hexaAlpha(p.Cyan, 0.15), p.Cyan
	case strings.HasPrefix(ref, "v") && len(ref) > 1 && ref[1] >= '0' && ref[1] <= '9':
		bg, ink = hexaAlpha(p.Gold, 0.18), p.Gold
	}
	ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 6), s.Radius(panelBadgeRadius), s.Background(bg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(ref).Style(s.Font(homeMonoFont), s.FontSize(badgeFont), s.TextColor(ink), s.MaxWidth(110), s.MaxLines(1), s.Ellipsis("…"))
	})
}

func wbCommitDate(commit protocol.GitCommit) string {
	at := commit.CommittedAt
	if at.IsZero() {
		at = commit.AuthoredAt
	}
	if at.IsZero() {
		return ""
	}
	return at.Local().Format("01/02 15:04")
}

func (a *App) drawWBGraphRow(p *ui.Painter, r ui.Rect, row protocol.GitGraphRow) {
	pal := a.palette
	laneX := func(lane int) float32 {
		return r.X + 10 + float32(lane)*12
	}
	midY := r.Y + r.H/2
	for _, lane := range row.Through {
		x := laneX(lane)
		p.Line(x, r.Y, x, r.Y+r.H, 1.4, pal.Faint)
	}
	for _, edge := range row.Edges {
		color := a.wbLaneColor(row.ColorKey)
		fromX, toX := laneX(edge.FromLane), laneX(edge.ToLane)
		switch {
		case edge.FromLane == edge.ToLane && edge.FromLane == row.NodeLane:
			p.Line(fromX, midY, toX, r.Y+r.H, 1.6, color)
		case edge.FromLane == row.NodeLane:
			path := &ui.Path{}
			path.MoveTo(fromX, midY)
			path.CubeTo(fromX, midY+7, toX, r.Y+r.H-7, toX, r.Y+r.H)
			p.StrokePath(path, 1.6, color)
		default:
			path := &ui.Path{}
			path.MoveTo(fromX, r.Y)
			path.CubeTo(fromX, midY-7, toX, midY+7, toX, midY)
			p.StrokePath(path, 1.6, color)
		}
	}
	x := laneX(row.NodeLane)
	color := a.wbLaneColor(row.ColorKey)
	radius := float32(3.2)
	p.Fill(ui.Rect{X: x - radius, Y: midY - radius, W: radius * 2, H: radius * 2}, color, radius)
	if row.Overflow > 0 {
		p.Text(p.ShapeText(fmt.Sprintf("+%d", row.Overflow), s.FontSize(metaFont), 16), r.X+r.W-14, midY-6, pal.Faint)
	}
}

// wbLogDetailsColumn draws the right column of IDEA Git Log:
// commit metadata, changed files tree, and inline Diff preview below.
func (a *App) wbLogDetailsColumn(log *wbLog) {
	c := ui.Current()
	p := a.palette
	if log == nil || log.selected < 0 || log.selected >= len(log.entries) {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(t("选择一个提交查看详情。", "Select a commit to view details.")).Style(s.FontSize(11), s.TextColor(p.Faint))
		})
		return
	}
	entry := log.entries[log.selected]
	commit := entry.commit
	detail := log.detail

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		// Commit metadata header
		ui.Column().Style(s.Padding(10, 12), s.Gap(5), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(entry.repo.repoColor(p)))
				ui.Text(entry.repo.displayName()).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Muted), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
				hashBtn := ui.Row().Style(s.Height(panelCompactHeight), s.Padding(0, 8), s.Gap(4), s.Radius(panelBadgeRadius), s.Background(p.Chip), s.Align(s.Center)).Label(t("复制哈希", "Copy Hash")).Tooltip(t("复制完整哈希", "Copy full hash"))
				hashBtn.Style(s.Hover(s.Background(p.ChipHover)))
				hashBtn.Children(func() {
					ui.Text(wbShortHash(commit.Hash)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Ink))
					if svg := Chrome("copy"); svg != nil {
						ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Faint))
					}
				})
				hashBtn.OnClick(func() {
					c.WriteClipboard(commit.Hash)
					a.workbench.status = t("已复制哈希：", "Copied hash: ") + wbShortHash(commit.Hash)
					a.workbench.statusErr = false
				})
			})
			ui.Text(commit.Subject).Style(s.FontSize(12.5), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.MaxLines(3))
			if strings.TrimSpace(commit.Body) != "" {
				ui.Text(strings.TrimSpace(commit.Body)).Style(s.FontSize(listItemFont), s.TextColor(p.Muted), s.MaxLines(6), s.Ellipsis("…"))
			}
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(commit.AuthorName).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.MaxLines(1), s.Ellipsis("…"))
				ui.Text("·").Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				ui.Text(wbCommitDate(commit)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.TextColor(p.Faint))
			})
			if len(commit.Refs) > 0 {
				ui.Row().Style(s.Gap(4)).Children(func() {
					for i, ref := range commit.Refs {
						if i >= 4 {
							break
						}
						a.wbRefPill(ref)
					}
				})
			}
		})
		ui.Box().Style(s.Height(1), s.Background(p.Separator))

		// Changed files list
		ui.Column().Style(s.MaxHeight(200), s.NoShrink(true), s.Padding(6, 10), s.Gap(3)).Children(func() {
			if detail == nil || detail.loading {
				ui.Text(t("读取变更文件…", "Reading changed files…")).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(4))
				return
			}
			if detail.err != "" {
				ui.Text(detail.err).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.MaxLines(3))
				return
			}
			ui.Textf(t("变更文件 %d", "Changed Files (%d)"), len(detail.files)).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Muted))
			ui.ScrollView().TrackScroll(a.scrollState("wb-log-detail-files:"+log.repoKey+":"+commit.Hash)).Style(s.MaxHeight(168), s.Gap(1)).Children(func() {
				for idx, file := range detail.files {
					idx := idx
					file := file
					sel := detail.selected == idx
					row := ui.Row().Key("cf:"+commit.Hash+":"+file.Path).Style(s.Height(26), s.Padding(0, 6), s.Gap(5), s.Radius(panelRowRadius), s.Align(s.Center))
					if sel {
						row.Style(s.Background(p.SelectedRow))
					} else {
						row.Style(s.Hover(s.Background(p.Hover)))
					}
					row.Children(func() {
						ui.Text(wbCommitMark(file.Status)).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(wbCommitColor(p, file.Status)), s.Width(12), s.TextAlign(s.Center))
						if svg := FileIcon(file.Path, false, false, p.Dark); svg != nil {
							ui.Image(svg).Style(s.Width(12), s.Height(12))
						}
						ui.Text(filepath.Base(file.Path)).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…")).Tooltip(file.Path)
						if dir := filepath.Dir(file.Path); dir != "." && dir != "" {
							ui.Text(dir).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Grow(1), s.MinWidth(0), s.MaxLines(1), s.Ellipsis("…"))
						} else {
							ui.Spacer()
						}
						if file.Added != nil || file.Removed != nil {
							added, removed := 0, 0
							if file.Added != nil {
								added = *file.Added
							}
							if file.Removed != nil {
								removed = *file.Removed
							}
							ui.Textf("+%d −%d", added, removed).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
						}
					})
					row.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerPress && ev.Button == 0 && ev.Clicks == 2 {
							a.openCommitDiffWithChain(entry.repo.project, commit.Hash, detail.files, idx)
							return
						}
					})
					row.OnClick(func() {
						detail.selected = idx
						a.loadWorkbenchInlineCommitDiff(log, detail, file.Path)
					})
				}
			})
		})
		ui.Box().Style(s.Height(1), s.Background(p.Separator))

		// Inline Diff Preview
		ui.Column().Style(s.Grow(1), s.MinHeight(120), s.Overflow(s.Clip)).Children(func() {
			if detail == nil || detail.inlinePath == "" {
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(t("点击文件查看内嵌差异。", "Click a file to preview its diff.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
				})
				return
			}
			ui.Row().Style(s.Height(28), s.Padding(0, 10), s.Gap(6), s.Align(s.Center), s.Background(p.Raised)).Children(func() {
				ui.Text(filepath.Base(detail.inlinePath)).Style(s.Font(homeMonoFont), s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
				ui.Button(t("全屏差异 ↗", "Full Diff ↗")).Style(s.FontSize(metaFont), s.Height(panelCompactHeight), s.Radius(panelControlRadius)).OnClick(func() {
					a.openCommitDiffWithChain(entry.repo.project, commit.Hash, detail.files, detail.selected)
				})
			})
			ui.Box().Style(s.Height(1), s.Background(p.Separator))
			switch {
			case detail.inlineLoading:
				ui.Text(t("读取差异…", "Loading diff…")).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(10))
			case detail.inlineErr != "":
				ui.Text(detail.inlineErr).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Padding(10), s.MaxLines(3))
			case detail.inlinePatch != nil && detail.inlinePatch.Binary:
				ui.Text(t("二进制文件，无文本差异。", "Binary file, no textual diff.")).Style(s.FontSize(metaFont), s.TextColor(p.Muted), s.Padding(10))
			case detail.inlineDiff != nil:
				detail.inlineDiff.Theme = a.readOnlyEditorTheme()
				detail.inlineDiff.Font = a.editorFont()
				detail.inlineDiff.TabSize = a.editorTabSize()
				editor.DiffView(detail.inlineDiff).Style(s.Grow(1))
			}
		})
	})
}

func (a *App) wbCommitDetails(log *wbLog) bool {
	if log == nil || log.selected < 0 || log.selected >= len(log.entries) {
		return false
	}
	a.wbWatchLogDetails(log)
	return true
}

func (a *App) wbCommitFileRow(project projects.Project, commit protocol.GitCommit, file protocol.GitCommitFile) {
	p := a.palette
	row := ui.Row().Style(s.Height(26), s.Padding(0, 6), s.Gap(5), s.Radius(panelRowRadius), s.Align(s.Center))
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		ui.Text(wbCommitMark(file.Status)).Style(s.FontSize(metaFont), s.FontWeight(s.Bold), s.TextColor(wbCommitColor(p, file.Status)), s.Width(12), s.TextAlign(s.Center))
		if dir := filepath.Dir(file.Path); dir != "." && dir != "" {
			ui.Text(dir+"/").Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.MaxLines(1), s.Ellipsis("…"), s.MaxWidth(110))
		}
		ui.Text(filepath.Base(file.Path)).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.MaxLines(1), s.Ellipsis("…"))
		ui.Spacer()
		if file.Added != nil || file.Removed != nil {
			added, removed := 0, 0
			if file.Added != nil {
				added = *file.Added
			}
			if file.Removed != nil {
				removed = *file.Removed
			}
			ui.Textf("+%d −%d", added, removed).Style(s.FontSize(metaFont), s.TextColor(p.Faint))
		}
	})
	row.OnClick(func() {
		if a.workbench != nil && a.workbench.push != nil {
			a.workbench.push.open = false
			a.workbench.push = nil
		}
		a.openCommitDiff(project, commit.Hash, file.Path)
	})
}

func wbCommitMark(kind protocol.GitChangeKind) string {
	switch kind {
	case protocol.GitChangeAdded:
		return "A"
	case protocol.GitChangeDeleted:
		return "D"
	case protocol.GitChangeRenamed:
		return "R"
	case protocol.GitChangeCopied:
		return "C"
	case protocol.GitChangeTypeChanged:
		return "T"
	case protocol.GitChangeUnmerged:
		return "!"
	}
	return "M"
}

func wbCommitColor(p Palette, kind protocol.GitChangeKind) s.Color {
	switch kind {
	case protocol.GitChangeAdded:
		return p.Green
	case protocol.GitChangeDeleted, protocol.GitChangeUnmerged:
		return p.Red
	case protocol.GitChangeRenamed, protocol.GitChangeCopied:
		return p.Cyan
	}
	return p.Amber
}

func wbShortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

func (a *App) wbWatchLogDetails(log *wbLog) {
	type detailKey struct {
		detail          *wbCommitDetail
		selected        int
		loading, inline bool
		path            string
	}
	watchModel(a, func() detailKey {
		d := log.detail
		if d == nil {
			return detailKey{}
		}
		return detailKey{d, d.selected, d.loading, d.inlineLoading, d.inlinePath}
	}, func(detailKey) { a.wbLogDetailsColumn(log) })
}
