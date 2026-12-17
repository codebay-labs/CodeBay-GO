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

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/gitgraph"
	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// wbLogEntry binds one commit to the repository it belongs to, enabling both
// single-repo lane graphs and multi-repo time-merged histories.
type wbLogEntry struct {
	repo   *wbRepo
	commit gitlog.Commit
}

// wbLog holds the wide IDEA Git Log state: filters, branch tree, rows, and detail+inline diff.
type wbLog struct {
	repo    string // non-empty when viewing a single repository
	repoKey string // "" = all repos in scope (when >1), or specific repo.key()
	multi   bool

	entries []wbLogEntry
	commits []gitlog.Commit // populated in single-repo mode for graph & rebase
	rows    []gitgraph.Row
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

	branches []gitread.Branch
	tags     []gitread.Tag

	selected   int
	listState  *ui.ListState
	graphWidth float32
	detail     *wbCommitDetail
}

// wbCommitDetail holds the chosen commit's files and inline diff preview.
type wbCommitDetail struct {
	repo     *wbRepo
	hash     string
	files    []gitread.CommitFile
	loading  bool
	err      string
	selected int

	inlinePath    string
	inlinePatch   *gitdiff.Patch
	inlineDiff    *editor.DiffState
	inlineLoading bool
	inlineErr     string
}

func (a *App) ensureWorkbenchLog() {
	st := a.workbench
	if st == nil || len(st.repos) == 0 {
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

	since := wbSinceForPreset(datePreset)
	opts := gitlog.Options{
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

	go func(targets []*wbRepo) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		reader, err := a.gitLog()
		gitReader, readErr := a.gitReader()

		var entries []wbLogEntry
		var hasMore, trunc bool
		var branches []gitread.Branch
		var tags []gitread.Tag

		if err == nil {
			if len(targets) == 1 {
				r := targets[0]
				page, lerr := reader.Log(ctx, r.root, opts)
				if lerr != nil {
					err = lerr
				} else {
					for _, cm := range page.Commits {
						entries = append(entries, wbLogEntry{repo: r, commit: cm})
					}
					hasMore = page.HasMore
					trunc = page.Truncated
				}
				if err == nil && readErr == nil {
					branches, _ = gitReader.Branches(ctx, r.root, "HEAD")
					tags, _ = gitReader.Tags(ctx, r.root)
				}
			} else {
				// Multi-repo aggregated log: read in parallel and merge by timestamp desc.
				perRepoLimit := limit
				if perRepoLimit > 100 {
					perRepoLimit = 100
				}
				mOpts := opts
				mOpts.Limit = perRepoLimit
				var mu sync.Mutex
				var wg sync.WaitGroup
				var firstErr error
				for _, r := range targets {
					wg.Add(1)
					go func(r *wbRepo) {
						defer wg.Done()
						page, lerr := reader.Log(ctx, r.root, mOpts)
						mu.Lock()
						defer mu.Unlock()
						if lerr != nil {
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
				if readErr == nil && len(targets) > 0 {
					branches, _ = gitReader.Branches(ctx, targets[0].root, "HEAD")
					tags, _ = gitReader.Tags(ctx, targets[0].root)
				}
			}
		}

		a.post(func() {
			if a.workbench != st || st.logGeneration != generation || st.log != log {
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

			if !log.multi {
				commits := make([]gitlog.Commit, len(entries))
				for i, e := range entries {
					commits[i] = e.commit
				}
				log.commits = commits
				log.rows = gitgraph.Lanes(commits)
				log.graphWidth = wbGraphWidth(log.rows)
			}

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
		reader, err := a.gitReader()
		var files []gitread.CommitFile
		if err == nil {
			files, err = reader.CommitFiles(ctx, root, hash)
		}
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
		reader, err := a.gitReader()
		var patch gitdiff.Patch
		if err == nil {
			patch, err = reader.CommitPatch(ctx, root, hash, path)
		}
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

func wbGraphWidth(rows []gitgraph.Row) float32 {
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

func (a *App) wbLaneColor(key string) ui.Color {
	p := a.palette
	colors := []ui.Color{p.Brand, p.Purple, p.Cyan, p.Gold, p.Green, p.Amber}
	if len(colors) == 0 {
		return p.Ink
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(key))
	return colors[int(hash.Sum32())%len(colors)]
}

// wbLogWorkbench renders the wide IDEA 3-column Git Log view in the main pane:
// Filter bar -> [Branches Tree | Commit Graph Table | Details + Files + Inline Diff].
func (a *App) wbLogWorkbench(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	a.ensureWorkbenchLog()
	log := st.log
	p := a.palette
	if log == nil {
		ui.Column(c).Fill().Center().Children(func() {
			ui.Text(c, t("读取提交历史…", "Reading commit history…")).FontSize(11).TextColor(p.Faint)
		})
		return
	}

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		a.wbLogFilterBar(c, log)
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			if log.showBranches {
				a.wbLogBranchesTree(c, log)
				ui.Box(c).Width(1).FillHeight().Background(p.Separator)
			}
			ui.Column(c).Grow(1).MinWidth(280).MinHeight(0).Clip().Children(func() {
				a.wbLogTable(c, log)
			})
			if log.showDetails {
				ui.Box(c).Width(1).FillHeight().Background(p.Separator)
				ui.Column(c).Width(st.detailsWidth).Shrink(0).MinHeight(0).Clip().Children(func() {
					a.wbLogDetailsColumn(c, log)
				})
			}
		})
	})
}

func (a *App) wbLogFilterBar(c *ui.Context, log *wbLog) {
	st := a.workbench
	p := a.palette
	ui.Row(c).Height(36).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		// Text / Hash search with Cc and .* toggles
		well := ui.Row(c).Height(toolButtonSize).Width(210).PaddingStart(8).PaddingEnd(4).Gap(4).Radius(6).Background(p.Chip).AlignItems(ui.Center)
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Faint)
			}
			input := ui.TextInput(c, &log.filter).Placeholder(t("搜索文本或 Hash…", "Text or hash…")).FontSize(listItemFont).FillWidth().Background(p.Chip).Border(1, p.Chip)
			if input.Submitted() {
				a.reloadWorkbenchLog()
			}
			if input.Changed() && strings.TrimSpace(log.filter) == "" {
				a.reloadWorkbenchLog()
			}
			ccBtn := ui.Button(c, "Cc").FontSize(badgeFont).Height(controlSize - 2)
			if log.caseSensitive {
				ccBtn.Background(p.SelectedRow)
			}
			if ccBtn.Clicked() {
				log.caseSensitive = !log.caseSensitive
				a.reloadWorkbenchLog()
			}
			rxBtn := ui.Button(c, ".*").FontSize(badgeFont).Height(controlSize - 2)
			if log.regex {
				rxBtn.Background(p.SelectedRow)
			}
			if rxBtn.Clicked() {
				log.regex = !log.regex
				a.reloadWorkbenchLog()
			}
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
			rBtn := ui.Button(c, repoLabel+" ▾").FontSize(actionFont).Height(toolButtonSize)
			rBtn.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item(fmt.Sprintf(t("全部仓库 (%d)", "All Repositories (%d)"), len(st.repos))).Checked(log.repoKey == "").Chosen() {
					log.repoKey = ""
					a.reloadWorkbenchLog()
				}
				m.Separator()
				for _, r := range st.repos {
					r := r
					if m.Item(r.displayName()).Checked(log.repoKey == r.key()).Chosen() {
						log.repoKey = r.key()
						a.reloadWorkbenchLog()
					}
				}
			})
		}

		// Branch revision chip
		a.wbBranchPicker(c, log)

		// Author filter chip
		authorLabel := t("作者 ▾", "User ▾")
		if log.author != "" {
			authorLabel = t("作者: ", "User: ") + log.author + " ▾"
		}
		aBtn := ui.Button(c, authorLabel).FontSize(actionFont).Height(toolButtonSize)
		aBtn.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(t("全部作者", "All Authors")).Checked(log.author == "").Chosen() {
				log.author = ""
				a.reloadWorkbenchLog()
			}
			seen := map[string]bool{}
			for _, e := range log.entries {
				name := strings.TrimSpace(e.commit.AuthorName)
				if name != "" && !seen[name] {
					seen[name] = true
					if m.Item(name).Checked(log.author == name).Chosen() {
						log.author = name
						a.reloadWorkbenchLog()
					}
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
		dBtn := ui.Button(c, dateLabel).FontSize(actionFont).Height(toolButtonSize)
		dBtn.PopoverMenuButton(func(m *ui.Menu) {
			presets := []struct{ k, l string }{
				{"", t("全部时间", "Any time")},
				{"today", t("今天", "Today")},
				{"7d", t("近 7 天", "Last 7 days")},
				{"30d", t("近 30 天", "Last 30 days")},
			}
			for _, pr := range presets {
				pr := pr
				if m.Item(pr.l).Checked(log.datePreset == pr.k).Chosen() {
					log.datePreset = pr.k
					a.reloadWorkbenchLog()
				}
			}
		})

		// Options menu (No merges, Topo order)
		optBtn := a.headerButton(c, "ellipsis", t("日志选项", "Log options"), log.noMerges || log.topo, nil)
		optBtn.PopoverMenuButton(func(m *ui.Menu) {
			if m.Item(t("隐藏 Merge 提交", "Hide Merge Commits")).Checked(log.noMerges).Chosen() {
				log.noMerges = !log.noMerges
				a.reloadWorkbenchLog()
			}
			if m.Item(t("拓扑排序 (--topo-order)", "Topological Order")).Checked(log.topo).Chosen() {
				log.topo = !log.topo
				a.reloadWorkbenchLog()
			}
			m.Separator()
			if m.Item(t("清除所有过滤条件", "Clear All Filters")).Chosen() {
				log.filter, log.revision, log.author, log.datePreset = "", "", "", ""
				log.caseSensitive, log.regex, log.noMerges = false, false, false
				a.reloadWorkbenchLog()
			}
		})

		ui.Spacer(c)

		a.headerButton(c, "git-branch", t("显示 / 隐藏分支树", "Toggle Branches Tree"), log.showBranches, func() {
			log.showBranches = !log.showBranches
		})
		a.headerButton(c, "panels", t("显示 / 隐藏提交详情", "Toggle Commit Details"), log.showDetails, func() {
			log.showDetails = !log.showDetails
		})
		a.headerButton(c, "refresh", t("刷新日志", "Refresh log"), log.loading, a.reloadWorkbenchLog)
	})
}

func (a *App) wbLogBranchesTree(c *ui.Context, log *wbLog) {
	p := a.palette
	ui.Column(c).Width(156).Shrink(0).MinHeight(0).Padding(6, 6).Gap(2).Clip().Children(func() {
		a.wbLogTreeItem(c, log, "--all", t("全部分支", "All Branches"), p.Brand, false)
		a.wbLogTreeItem(c, log, "", t("HEAD (当前)", "HEAD (Current)"), p.Green, false)

		ui.Scroll(c).Grow(1).MinHeight(0).Gap(1).Children(func() {
			locals := localBranches(log.branches)
			remotes := remoteBranches(log.branches)
			if len(locals) > 0 {
				ui.Text(c, fmt.Sprintf(t("本地 (%d)", "Local (%d)"), len(locals))).FontSize(9.5).Bold().TextColor(p.Faint).Padding(6, 6, 2, 6)
				for _, b := range locals {
					a.wbLogTreeItem(c, log, b.Name, b.Name, p.Ink, true)
				}
			}
			if len(remotes) > 0 {
				ui.Text(c, fmt.Sprintf(t("远程 (%d)", "Remote (%d)"), len(remotes))).FontSize(9.5).Bold().TextColor(p.Faint).Padding(6, 6, 2, 6)
				for _, b := range remotes {
					a.wbLogTreeItem(c, log, b.Name, b.Name, p.Cyan, true)
				}
			}
			if len(log.tags) > 0 {
				ui.Text(c, fmt.Sprintf(t("标签 (%d)", "Tags (%d)"), len(log.tags))).FontSize(9.5).Bold().TextColor(p.Faint).Padding(6, 6, 2, 6)
				for _, tg := range log.tags {
					a.wbLogTreeItem(c, log, tg.Name, tg.Name, p.Gold, true)
				}
			}
		})
	})
}

func (a *App) wbLogTreeItem(c *ui.Context, log *wbLog, rev, label string, ink ui.Color, mono bool) {
	p := a.palette
	active := log.revision == rev
	row := ui.Row(c).Key("lt:"+rev).Height(24).Padding(0, 8).Gap(5).Radius(5).AlignItems(ui.Center)
	switch {
	case active:
		row.Background(p.SelectedRow)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		txt := ui.Text(c, label).FontSize(10.5).TextColor(ink).Grow(1).MaxLines(1).Ellipsis("…")
		if mono {
			txt.Font(homeMonoFont).FontSize(10)
		}
		if active {
			txt.Bold()
		}
	})
	if row.Clicked() {
		log.revision = rev
		a.reloadWorkbenchLog()
	}
}

func (a *App) wbBranchPicker(c *ui.Context, log *wbLog) {
	p := a.palette
	label := log.revision
	switch label {
	case "":
		label = "HEAD"
	case "--all":
		label = t("全部分支", "All")
	}
	button := ui.Button(c, "").Padding(2, 8).Height(26).Radius(6)
	button.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
			}
			ui.Text(c, label).FontSize(10).TextColor(p.Muted).MaxWidth(100).Ellipsis("…")
			if svg := Chrome("chevron-down"); svg != nil {
				ui.Icon(c, svg).Size(9, 9).TextColor(p.Faint)
			}
		})
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		if m.Item(t("HEAD（当前分支）", "HEAD (current branch)")).Checked(log.revision == "").Chosen() {
			log.revision = ""
			a.reloadWorkbenchLog()
		}
		if m.Item(t("全部分支 (--all)", "All Branches (--all)")).Checked(log.revision == "--all").Chosen() {
			log.revision = "--all"
			a.reloadWorkbenchLog()
		}
		if locals := localBranches(log.branches); len(locals) > 0 {
			m.Separator()
			for _, branch := range locals {
				if m.Item(branch.Name).Checked(log.revision == branch.Name).Chosen() {
					log.revision = branch.Name
					a.reloadWorkbenchLog()
				}
			}
		}
	})
}

// wbLogPane is kept for backward compatibility if called directly.
func (a *App) wbLogPane(c *ui.Context) {
	a.wbLogWorkbench(c)
}

func (a *App) wbLogTable(c *ui.Context, log *wbLog) {
	p := a.palette
	if log.loading && len(log.entries) == 0 {
		ui.Column(c).Grow(1).Padding(12, 16).Gap(8).Children(func() {
			for i := 0; i < 8; i++ {
				ui.Box(c).Height(16).Radius(4).Background(p.Raised)
			}
		})
		return
	}
	if log.err != "" {
		ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
			ui.Text(c, t("读取日志失败：", "Could not read the log: ")+log.err).FontSize(11).TextColor(p.Red).MaxLines(4).MaxWidth(420).TextAlign(ui.Center)
			if ui.Button(c, t("重试", "Retry")).FontSize(11).Clicked() {
				a.reloadWorkbenchLog()
			}
		})
		return
	}
	if len(log.entries) == 0 {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, t("没有匹配的提交。", "No commits match.")).FontSize(11).TextColor(p.Muted)
			if strings.TrimSpace(log.filter) != "" || log.author != "" || log.datePreset != "" || log.revision != "" {
				if ui.Button(c, t("清除过滤", "Clear filter")).FontSize(10).Clicked() {
					log.filter, log.author, log.datePreset, log.revision = "", "", "", ""
					a.reloadWorkbenchLog()
				}
			}
		})
		return
	}

	// Column headers
	ui.Row(c).Height(26).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
		if log.multi {
			ui.Text(c, t("仓库", "Repo")).FontSize(9.5).Bold().TextColor(p.Faint).Width(92).Shrink(0).SingleLine()
		} else {
			ui.Text(c, t("图谱", "Graph")).FontSize(9.5).Bold().TextColor(p.Faint).Width(log.graphWidth).Shrink(0).SingleLine()
		}
		ui.Text(c, t("提交信息", "Commit Message")).FontSize(9.5).Bold().TextColor(p.Faint).Grow(1).MinWidth(100).SingleLine()
		ui.Text(c, t("作者", "Author")).FontSize(9.5).Bold().TextColor(p.Faint).Width(78).Shrink(0).SingleLine()
		ui.Text(c, t("时间", "Date")).FontSize(9.5).Bold().TextColor(p.Faint).Width(76).TextAlign(ui.End).Shrink(0).SingleLine()
	})
	ui.Box(c).Height(1).Background(p.Separator)

	if log.listState == nil {
		log.listState = &ui.ListState{
			Selected: &log.selected,
			Key: func(i int) any {
				if i < 0 || i >= len(log.entries) {
					return i
				}
				return log.entries[i].repo.key() + ":" + log.entries[i].commit.Hash
			},
		}
	}
	listTheme := *c.Theme()
	listTheme.Background = ui.Transparent
	listTheme.Accent, listTheme.AccentText = p.SelectedRow, p.Ink
	listTheme.SurfaceHover = p.Hover
	listTheme.Radius = 4
	ui.Themed(c, &listTheme).FillWidth().Grow(1).MinHeight(0).Children(func() {
		list := ui.List(c, log.listState, len(log.entries), func(i int) {
			a.wbLogRow(c, log, i)
		}).FillWidth().Grow(1).MinHeight(0)
		if list.Changed() && log.selected >= 0 && log.selected < len(log.entries) {
			e := log.entries[log.selected]
			a.loadWorkbenchCommit(log, e.repo, e.commit.Hash)
		}
	})

	ui.Box(c).Height(1).Background(p.Separator)
	ui.Row(c).Height(28).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf(t("已加载 %d 条提交", "%d commits loaded"), len(log.entries))).FontSize(9.5).TextColor(p.Faint)
		if log.trunc {
			ui.Text(c, t("（已截断）", "(truncated)")).FontSize(9.5).TextColor(p.Amber)
		}
		ui.Spacer(c)
		if log.hasMore {
			if ui.Button(c, t("加载更多", "Load more")).FontSize(10).Height(20).Clicked() {
				log.limit += a.wbLogPageSize()
				a.reloadWorkbenchLog()
			}
		}
	})
}

func (a *App) wbLogRow(c *ui.Context, log *wbLog, i int) {
	p := a.palette
	entry := log.entries[i]
	commit := entry.commit
	const rowHeight = 28
	row := ui.Row(c).Key(entry.repo.key()+":"+commit.Hash).Height(rowHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center)
	row.ContextMenu(func(m *ui.Menu) { a.wbCommitMenu(c, m, log, i) })
	row.Children(func() {
		if log.multi {
			ui.Row(c).Width(92).Gap(5).AlignItems(ui.Center).Shrink(0).Clip().Children(func() {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(entry.repo.repoColor(p)).Shrink(0)
				ui.Text(c, entry.repo.displayName()).FontSize(10).Bold().TextColor(p.Muted).Grow(1).SingleLine().Ellipsis("…")
			})
		} else if i < len(log.rows) {
			graphRow := log.rows[i]
			ui.Box(c).Width(log.graphWidth).Height(rowHeight).Shrink(0).Draw(func(painter *ui.Painter, r ui.Rect) {
				a.drawWBGraphRow(painter, r, graphRow)
			})
		} else {
			ui.Box(c).Width(log.graphWidth).Shrink(0)
		}

		// Refs pills + Subject
		ui.Row(c).Grow(1).MinWidth(100).Gap(5).AlignItems(ui.Center).Clip().Children(func() {
			shown := 0
			for _, ref := range commit.Refs {
				if shown >= 2 {
					ui.Text(c, fmt.Sprintf("+%d", len(commit.Refs)-shown)).FontSize(9).TextColor(p.Faint).Shrink(0)
					break
				}
				a.wbRefPill(c, ref)
				shown++
			}
			ui.Text(c, commit.Subject).FontSize(11).TextColor(p.Ink).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		})

		ui.Text(c, commit.AuthorName).FontSize(10).TextColor(p.Muted).Width(78).SingleLine().Ellipsis("…").Shrink(0)
		ui.Text(c, wbCommitDate(commit)).Font(homeMonoFont).FontSize(9.5).TextColor(p.Faint).Width(76).TextAlign(ui.End).SingleLine().Shrink(0)
	})
	if row.DoubleClicked() {
		a.openCommitTab(entry.repo.project, commit.Hash)
	}
}

func (a *App) wbRefPill(c *ui.Context, ref string) {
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
	ui.Row(c).Height(16).Padding(0, 5).Radius(4).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, ref).Font(homeMonoFont).FontSize(9).TextColor(ink).MaxWidth(110).MaxLines(1).Ellipsis("…")
	})
}

func wbCommitDate(commit gitlog.Commit) string {
	at := commit.CommittedAt
	if at.IsZero() {
		at = commit.AuthoredAt
	}
	if at.IsZero() {
		return ""
	}
	return at.Local().Format("01/02 15:04")
}

func (a *App) drawWBGraphRow(p *ui.Painter, r ui.Rect, row gitgraph.Row) {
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
		p.Text(r.X+r.W-14, midY-5, fmt.Sprintf("+%d", row.Overflow), 9, pal.Faint)
	}
}

// wbLogDetailsColumn draws the right column of IDEA Git Log:
// commit metadata, changed files tree, and inline Diff preview below.
func (a *App) wbLogDetailsColumn(c *ui.Context, log *wbLog) {
	p := a.palette
	if log == nil || log.selected < 0 || log.selected >= len(log.entries) {
		ui.Column(c).Fill().Center().Children(func() {
			ui.Text(c, t("选择一个提交查看详情。", "Select a commit to view details.")).FontSize(11).TextColor(p.Faint)
		})
		return
	}
	entry := log.entries[log.selected]
	commit := entry.commit
	detail := log.detail

	ui.Column(c).Fill().MinHeight(0).Children(func() {
		// Commit metadata header
		ui.Column(c).Padding(10, 12).Gap(5).Shrink(0).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Width(6).Height(6).Radius(3).Background(entry.repo.repoColor(p))
				ui.Text(c, entry.repo.displayName()).FontSize(10.5).Bold().TextColor(p.Muted).Grow(1).MaxLines(1).Ellipsis("…")
				hashBtn := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(4).Background(p.Chip).AlignItems(ui.Center).Label(t("复制 Hash", "Copy Hash"))
				if hashBtn.Hovered() {
					hashBtn.Background(p.ChipHover)
				}
				hashBtn.Children(func() {
					ui.Text(c, wbShortHash(commit.Hash)).Font(homeMonoFont).FontSize(10).TextColor(p.Ink)
					if svg := Chrome("copy"); svg != nil {
						ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
					}
				})
				if hashBtn.Clicked() {
					c.WriteClipboard(commit.Hash)
					a.workbench.status = t("已复制 Hash：", "Copied hash: ") + wbShortHash(commit.Hash)
					a.workbench.statusErr = false
				}
			})
			ui.Text(c, commit.Subject).FontSize(12.5).Bold().TextColor(p.Ink).MaxLines(3)
			if strings.TrimSpace(commit.Body) != "" {
				ui.Text(c, strings.TrimSpace(commit.Body)).FontSize(10.5).TextColor(p.Muted).MaxLines(6).Ellipsis("…")
			}
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, commit.AuthorName).FontSize(10).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
				ui.Text(c, "·").FontSize(10).TextColor(p.Faint)
				ui.Text(c, wbCommitDate(commit)).Font(homeMonoFont).FontSize(9.5).TextColor(p.Faint)
			})
			if len(commit.Refs) > 0 {
				ui.Row(c).Gap(4).Children(func() {
					for i, ref := range commit.Refs {
						if i >= 4 {
							break
						}
						a.wbRefPill(c, ref)
					}
				})
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)

		// Changed files list
		ui.Column(c).MaxHeight(200).Shrink(0).Padding(6, 10).Gap(3).Children(func() {
			if detail == nil || detail.loading {
				ui.Text(c, t("读取变更文件…", "Reading changed files…")).FontSize(10).TextColor(p.Faint).Padding(4)
				return
			}
			if detail.err != "" {
				ui.Text(c, detail.err).FontSize(10).TextColor(p.Red).MaxLines(3)
				return
			}
			ui.Text(c, fmt.Sprintf(t("变更文件 %d", "Changed Files (%d)"), len(detail.files))).FontSize(9.5).Bold().TextColor(p.Muted)
			ui.Scroll(c).MaxHeight(168).Gap(1).Children(func() {
				for idx, file := range detail.files {
					idx := idx
					file := file
					sel := detail.selected == idx
					row := ui.Row(c).Key("cf:"+commit.Hash+":"+file.Path).Height(22).Padding(0, 4).Gap(5).Radius(4).AlignItems(ui.Center)
					if sel {
						row.Background(p.SelectedRow)
					} else if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						ui.Text(c, wbCommitMark(file.Status)).FontSize(9).Bold().TextColor(wbCommitColor(p, file.Status)).Width(11).TextAlign(ui.Center)
						if svg := FileIcon(file.Path, false, false, p.Dark); svg != nil {
							ui.Image(c, svg).Size(12, 12)
						}
						ui.Text(c, filepath.Base(file.Path)).FontSize(10.5).TextColor(p.Ink).MaxLines(1).Ellipsis("…").Tooltip(file.Path)
						if dir := filepath.Dir(file.Path); dir != "." && dir != "" {
							ui.Text(c, dir).FontSize(9.5).TextColor(p.Faint).Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
						} else {
							ui.Spacer(c)
						}
						if file.Added != nil || file.Removed != nil {
							added, removed := 0, 0
							if file.Added != nil {
								added = *file.Added
							}
							if file.Removed != nil {
								removed = *file.Removed
							}
							ui.Text(c, fmt.Sprintf("+%d −%d", added, removed)).FontSize(9).TextColor(p.Faint)
						}
					})
					if row.DoubleClicked() {
						a.openCommitDiffWithChain(entry.repo.project, commit.Hash, detail.files, idx)
						return
					}
					if row.Clicked() {
						detail.selected = idx
						a.loadWorkbenchInlineCommitDiff(log, detail, file.Path)
					}
				}
			})
		})
		ui.Box(c).Height(1).Background(p.Separator)

		// Inline Diff Preview
		ui.Column(c).Grow(1).MinHeight(120).Clip().Children(func() {
			if detail == nil || detail.inlinePath == "" {
				ui.Column(c).Grow(1).Center().Children(func() {
					ui.Text(c, t("点击文件查看内嵌差异。", "Click a file to preview its diff.")).FontSize(10).TextColor(p.Faint)
				})
				return
			}
			ui.Row(c).Height(28).Padding(0, 10).Gap(6).AlignItems(ui.Center).Background(p.Raised).Children(func() {
				ui.Text(c, filepath.Base(detail.inlinePath)).Font(homeMonoFont).FontSize(10).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
				if ui.Button(c, t("全屏 Diff ↗", "Full Diff ↗")).FontSize(9.5).Height(20).Clicked() {
					a.openCommitDiffWithChain(entry.repo.project, commit.Hash, detail.files, detail.selected)
				}
			})
			ui.Box(c).Height(1).Background(p.Separator)
			switch {
			case detail.inlineLoading:
				ui.Text(c, t("读取差异…", "Loading diff…")).FontSize(10.5).TextColor(p.Faint).Padding(10)
			case detail.inlineErr != "":
				ui.Text(c, detail.inlineErr).FontSize(10.5).TextColor(p.Red).Padding(10).MaxLines(3)
			case detail.inlinePatch != nil && detail.inlinePatch.Binary:
				ui.Text(c, t("二进制文件，无文本差异。", "Binary file, no textual diff.")).FontSize(10.5).TextColor(p.Muted).Padding(10)
			case detail.inlineDiff != nil:
				detail.inlineDiff.Theme = a.readOnlyEditorTheme()
				detail.inlineDiff.Font = a.editorFont()
				detail.inlineDiff.TabSize = a.editorTabSize()
				editor.DiffView(c, detail.inlineDiff).Grow(1)
			}
		})
	})
}

func (a *App) wbCommitDetails(c *ui.Context, log *wbLog) bool {
	if log == nil || log.selected < 0 || log.selected >= len(log.entries) {
		return false
	}
	a.wbLogDetailsColumn(c, log)
	return true
}

func (a *App) wbCommitFileRow(c *ui.Context, project projects.Project, commit gitlog.Commit, file gitread.CommitFile) {
	p := a.palette
	row := ui.Row(c).Height(22).Padding(0, 2).Gap(5).Radius(4).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, wbCommitMark(file.Status)).FontSize(9).Bold().TextColor(wbCommitColor(p, file.Status)).Width(11).TextAlign(ui.Center)
		if dir := filepath.Dir(file.Path); dir != "." && dir != "" {
			ui.Text(c, dir+"/").FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…").MaxWidth(110)
		}
		ui.Text(c, filepath.Base(file.Path)).FontSize(10.5).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
		ui.Spacer(c)
		if file.Added != nil || file.Removed != nil {
			added, removed := 0, 0
			if file.Added != nil {
				added = *file.Added
			}
			if file.Removed != nil {
				removed = *file.Removed
			}
			ui.Text(c, fmt.Sprintf("+%d −%d", added, removed)).FontSize(9).TextColor(p.Faint)
		}
	})
	if row.Clicked() {
		if a.workbench != nil && a.workbench.push != nil {
			a.workbench.push.open = false
			a.workbench.push = nil
		}
		a.openCommitDiff(project, commit.Hash, file.Path)
	}
}

func wbCommitMark(kind gitread.ChangeKind) string {
	switch kind {
	case gitread.Added:
		return "A"
	case gitread.Deleted:
		return "D"
	case gitread.Renamed:
		return "R"
	case gitread.Copied:
		return "C"
	case gitread.TypeChanged:
		return "T"
	case gitread.Unmerged:
		return "!"
	}
	return "M"
}

func wbCommitColor(p Palette, kind gitread.ChangeKind) ui.Color {
	switch kind {
	case gitread.Added:
		return p.Green
	case gitread.Deleted, gitread.Unmerged:
		return p.Red
	case gitread.Renamed, gitread.Copied:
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
