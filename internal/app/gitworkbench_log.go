package app

import (
	"context"
	"fmt"
	"hash/fnv"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitgraph"
	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// wbLog is one repository's commit history as the middle column shows it.
type wbLog struct {
	repo    string
	commits []gitlog.Commit
	rows    []gitgraph.Row
	hasMore bool
	trunc   bool
	loading bool
	loaded  bool
	err     string

	filter   string
	limit    int
	revision string
	branches []gitread.Branch

	selected    int
	graphWidth  float32
	detail      *wbCommitDetail
	detailToken int
}

// wbCommitDetail is one commit's file list, loaded when the row is chosen.
type wbCommitDetail struct {
	hash     string
	files    []gitread.CommitFile
	loading  bool
	err      string
	selected int
}

// ensureWorkbenchLog starts reading the active repository's log when the
// middle column has none for it, or when the repository changed.
func (a *App) ensureWorkbenchLog() {
	st := a.workbench
	if st == nil {
		return
	}
	repo := a.wbActiveRepo()
	if repo == nil || repo.root == "" {
		return
	}
	root := filepath.Clean(repo.root)
	if st.log != nil && st.log.repo == root {
		return
	}
	a.loadWorkbenchLog(false)
}

// loadWorkbenchLog reads the first page of the active repository's history.
// keepSelection restores the chosen commit by hash when it is still in the
// new page, which is what a filter change and a refresh want.
func (a *App) loadWorkbenchLog(keepSelection bool) {
	st := a.workbench
	if st == nil {
		return
	}
	repo := a.wbActiveRepo()
	if repo == nil || repo.root == "" {
		return
	}
	root := filepath.Clean(repo.root)
	old := st.log
	pageSize := a.wbLogPageSize()
	filter, limit, revision := "", pageSize, ""
	if old != nil && old.repo == root {
		filter = old.filter
		revision = old.revision
		if old.limit > 0 {
			limit = old.limit
		}
	}
	keepHash := ""
	if keepSelection && old != nil && old.selected >= 0 && old.selected < len(old.commits) {
		keepHash = old.commits[old.selected].Hash
	}
	st.logGeneration++
	generation := st.logGeneration
	log := &wbLog{repo: root, loading: true, selected: -1, filter: filter, limit: limit, revision: revision}
	st.log = log
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, err := a.gitLog()
		var page gitlog.Page
		var branches []gitread.Branch
		if err == nil {
			page, err = reader.Log(ctx, root, gitlog.Options{
				Limit:    limit,
				Grep:     strings.TrimSpace(filter),
				Revision: revision,
			})
		}
		if err == nil {
			if read, readErr := a.gitReader(); readErr == nil {
				branches, _ = read.Branches(ctx, root, "HEAD")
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
			log.commits = page.Commits
			log.rows = gitgraph.Lanes(page.Commits)
			log.hasMore = page.HasMore
			log.trunc = page.Truncated
			log.graphWidth = wbGraphWidth(log.rows)
			if len(page.Commits) > 0 {
				index := 0
				if keepHash != "" {
					for i, commit := range page.Commits {
						if commit.Hash == keepHash {
							index = i
							break
						}
					}
				}
				log.selected = index
				a.loadWorkbenchCommit(log, page.Commits[index].Hash)
			}
		})
	}()
}

// reloadWorkbenchLog rereads the current filter and page size, keeping the
// chosen commit when it is still there.
func (a *App) reloadWorkbenchLog() {
	a.loadWorkbenchLog(true)
}

// loadWorkbenchCommit reads one commit's files for the details column.
func (a *App) loadWorkbenchCommit(log *wbLog, hash string) {
	if log == nil || hash == "" {
		return
	}
	if log.detail != nil && log.detail.hash == hash && (log.detail.loading || log.detail.err == "") {
		return
	}
	detail := &wbCommitDetail{hash: hash, loading: true, selected: -1}
	log.detail = detail
	st := a.workbench
	root := log.repo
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
			}
		})
	}()
}

// wbGraphWidth is the graph column's width: every lane the page uses, with a
// little air, capped so a wide history does not squeeze the subject away.
func wbGraphWidth(rows []gitgraph.Row) float32 {
	lanes := 1
	for _, row := range rows {
		if row.LaneCount > lanes {
			lanes = row.LaneCount
		}
	}
	width := 12 + float32(lanes)*12
	if width < 30 {
		width = 30
	}
	if width > 150 {
		width = 150
	}
	return width
}

// wbLaneColor maps a lane's stable key to one of the palette's accents, so a
// branch keeps its color down the page without a new theme token.
func (a *App) wbLaneColor(key string) ui.Color {
	p := a.palette
	// Red is reserved for deletions and conflicts; a lane in that colour reads as
	// an error at a glance.
	colors := []ui.Color{p.Brand, p.Purple, p.Cyan, p.Gold, p.Green, p.Amber}
	if len(colors) == 0 {
		return p.Ink
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(key))
	return colors[int(hash.Sum32())%len(colors)]
}

// wbLogPane draws the middle column: filter, the commit table, and paging.
func (a *App) wbLogPane(c *ui.Context) {
	st := a.workbench
	p := a.palette
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).Height(32).Padding(0, railGutter).Gap(6).AlignItems(ui.Center).Children(func() {
			if log := st.log; log != nil {
				a.wbBranchPicker(c, log)
				// The same 28px well the drawer's other filters wear, so the picker,
				// the field and the refresh button all stand one height.
				well := ui.Row(c).Height(28).PaddingStart(9).PaddingEnd(6).Gap(6).
					Radius(rowRadius).Background(p.Chip).Grow(1).MinWidth(0).AlignItems(ui.Center)
				well.Children(func() {
					input := ui.TextInput(c, &log.filter).
						Placeholder(t("搜索提交信息", "Search messages")).
						FontSize(12).FillWidth().Background(p.Chip).Border(1, p.Chip)
					if input.Submitted() {
						a.reloadWorkbenchLog()
					}
					if input.Changed() && strings.TrimSpace(log.filter) == "" {
						a.reloadWorkbenchLog()
					}
				})
				a.chromeButton(c, "refresh", 28, t("刷新日志", "Refresh log"), false, a.reloadWorkbenchLog)
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		a.wbLogBody(c)
	})
}

// wbBranchPicker chooses which branch the log starts from. HEAD is the
// checked-out branch; picking a local branch shows its history instead.
func (a *App) wbBranchPicker(c *ui.Context, log *wbLog) {
	p := a.palette
	label := log.revision
	if label == "" {
		label = t("HEAD", "HEAD")
	}
	button := ui.Button(c, "").Padding(2, 8).Height(28).Radius(6)
	button.Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
			}
			ui.Text(c, label).FontSize(10).TextColor(p.Muted).MaxWidth(110).Ellipsis("…")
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
		for _, branch := range localBranches(log.branches) {
			if m.Item(branch.Name).Checked(log.revision == branch.Name).Chosen() {
				log.revision = branch.Name
				a.reloadWorkbenchLog()
			}
		}
	})
}

// wbLogBody is the table, its header, and the paging row.
func (a *App) wbLogBody(c *ui.Context) {
	st := a.workbench
	p := a.palette
	log := st.log
	if log == nil {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, t("读取仓库…", "Reading repository…")).FontSize(11).TextColor(p.Faint)
		})
		return
	}
	if log.loading && len(log.commits) == 0 {
		ui.Column(c).Grow(1).Padding(10, 12).Gap(8).Children(func() {
			for i := 0; i < 8; i++ {
				ui.Box(c).Height(14).Radius(3).Background(p.Raised)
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
	if len(log.commits) == 0 {
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Text(c, t("没有匹配的提交。", "No commits match.")).FontSize(11).TextColor(p.Muted)
			if strings.TrimSpace(log.filter) != "" {
				if ui.Button(c, t("清除过滤", "Clear filter")).FontSize(10).Clicked() {
					log.filter = ""
					a.reloadWorkbenchLog()
				}
			}
		})
		return
	}
	ui.Column(c).Grow(1).Children(func() {
		// A list fills the chosen row with the theme accent; build it under a
		// copy that puts the quiet selection plate there and keeps text in ink,
		// so the chosen commit reads light, not a dark slab over the graph.
		listTheme := *c.Theme()
		listTheme.Background = ui.Transparent
		listTheme.Accent, listTheme.AccentText = p.SelectedRow, p.Ink
		listTheme.SurfaceHover = p.Hover
		listTheme.Radius = 6
		ui.Themed(c, &listTheme).Grow(1).Children(func() {
			list := ui.List(c, &ui.ListState{
				Selected: &log.selected,
				Key:      func(i int) any { return log.commits[i].Hash },
			}, len(log.commits), func(i int) {
				a.wbLogRow(c, log, i)
			}).Grow(1)
			if list.Changed() && log.selected >= 0 && log.selected < len(log.commits) {
				commit := log.commits[log.selected]
				a.loadWorkbenchCommit(log, commit.Hash)
				// The commit also opens its own tab in the middle strip: the
				// workbench's detail pane alone left the session in front.
				if repo := a.wbActiveRepo(); repo != nil {
					a.openCommitTab(repo.project, commit.Hash)
				}
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Row(c).Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf(t("已加载 %d", "%d loaded"), len(log.commits))).FontSize(9).TextColor(p.Faint)
			if log.trunc {
				ui.Text(c, t("（已截断）", "(truncated)")).FontSize(9).TextColor(p.Amber)
			}
			ui.Spacer(c)
			if log.hasMore {
				if ui.Button(c, t("加载更多", "Load more")).FontSize(10).Height(20).Clicked() {
					log.limit += a.wbLogPageSize()
					a.reloadWorkbenchLog()
				}
			}
		})
	})
}

// wbLogRow is one commit: its lane graph beside a two-line cell -- the subject
// leads, author and date ride below as one quiet line. The narrow rail never
// squeezes the message against fixed author/date columns.
func (a *App) wbLogRow(c *ui.Context, log *wbLog, i int) {
	p := a.palette
	commit := log.commits[i]
	const rowHeight = 40
	row := ui.Row(c).Key(commit.Hash).Height(rowHeight).Padding(0, 8).Gap(6).AlignItems(ui.Center)
	row.ContextMenu(func(m *ui.Menu) { a.wbCommitMenu(m, log, i) })
	row.Children(func() {
		if i < len(log.rows) {
			graphRow := log.rows[i]
			ui.Box(c).Width(log.graphWidth).Height(rowHeight).Draw(func(painter *ui.Painter, r ui.Rect) {
				a.drawWBGraphRow(painter, r, graphRow)
			})
		} else {
			ui.Box(c).Width(log.graphWidth)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, commit.Subject).FontSize(11).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, commit.AuthorName).FontSize(9).TextColor(p.Muted).Grow(1).MinWidth(0).MaxLines(1).Ellipsis("…")
				ui.Text(c, wbCommitDate(commit)).FontSize(9).TextColor(p.Faint).Shrink(0)
			})
		})
	})
}

// wbCommitDate is the short date the log column shows.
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

// drawWBGraphRow paints one row's lanes: the vertical lines through it, the
// edges to its parents, and the node itself.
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
			path.CubeTo(fromX, midY+8, toX, r.Y+r.H-8, toX, r.Y+r.H)
			p.StrokePath(path, 1.6, color)
		default:
			path := &ui.Path{}
			path.MoveTo(fromX, r.Y)
			path.CubeTo(fromX, midY-8, toX, midY+8, toX, midY)
			p.StrokePath(path, 1.6, color)
		}
	}
	x := laneX(row.NodeLane)
	color := a.wbLaneColor(row.ColorKey)
	radius := float32(3)
	p.Fill(ui.Rect{X: x - radius, Y: midY - radius, W: radius * 2, H: radius * 2}, color, radius)
	if row.Overflow > 0 {
		p.Text(r.X+r.W-14, midY-5, fmt.Sprintf("+%d", row.Overflow), 9, pal.Faint)
	}
}

// wbCommitDetails draws the details column for the chosen commit, and falls
// back to the repository's facts when no commit is chosen.
func (a *App) wbCommitDetails(c *ui.Context, log *wbLog) bool {
	p := a.palette
	if log == nil || log.selected < 0 || log.selected >= len(log.commits) {
		return false
	}
	commit := log.commits[log.selected]
	detail := log.detail
	ui.Scroll(c).Grow(1).Padding(10, 12).Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			ui.Text(c, commit.Subject).FontSize(13).Bold().TextColor(p.Ink).MaxLines(3)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, wbShortHash(commit.Hash)).Font("SF Mono").FontSize(10).TextColor(p.Muted)
				ui.Text(c, "·").FontSize(10).TextColor(p.Faint)
				ui.Text(c, commit.AuthorName).FontSize(10).TextColor(p.Muted).MaxLines(1).Ellipsis("…")
			})
			ui.Text(c, wbCommitDate(commit)).FontSize(9).TextColor(p.Faint)
			if len(commit.Refs) > 0 {
				ui.Text(c, strings.Join(commit.Refs, "  ")).FontSize(9).TextColor(p.Brand).MaxLines(2).Ellipsis("…")
			}
			ui.Box(c).Height(1).Background(p.Separator)
			if detail == nil || detail.loading {
				ui.Text(c, t("读取文件…", "Reading files…")).FontSize(10).TextColor(p.Faint)
				return
			}
			if detail.err != "" {
				ui.Text(c, detail.err).FontSize(10).TextColor(p.Red).MaxLines(4).Ellipsis("…")
				return
			}
			ui.Text(c, fmt.Sprintf(t("文件 %d", "%d files"), len(detail.files))).FontSize(10).LetterSpacing(0.3).TextColor(p.Muted)
			if repo := a.wbActiveRepo(); repo != nil {
				for _, file := range detail.files {
					a.wbCommitFileRow(c, repo.project, commit, file)
				}
			}
			if len(detail.files) == 0 {
				ui.Text(c, t("这个提交没有文件变更。", "This commit changed no files.")).FontSize(10).TextColor(p.Faint)
			}
		})
	})
	return true
}

// wbCommitFileRow is one file a commit touched: its status, path, and counts.
func (a *App) wbCommitFileRow(c *ui.Context, project projects.Project, commit gitlog.Commit, file gitread.CommitFile) {
	p := a.palette
	row := ui.Row(c).Height(22).Padding(0, 2).Gap(5).Radius(4).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, wbCommitMark(file.Status)).FontSize(9).Bold().TextColor(wbCommitColor(p, file.Status)).Width(11).TextAlign(ui.Center)
		// The directory is the only way to tell two main.go files apart, so it sits
		// in front of the name and gives up width first.
		if dir := filepath.Dir(file.Path); dir != "." && dir != "" {
			ui.Text(c, dir+"/").FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…").MaxWidth(130)
		}
		ui.Text(c, filepath.Base(file.Path)).FontSize(11).TextColor(p.Ink).MaxLines(1).Ellipsis("…")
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
		a.openCommitDiff(project, commit.Hash, file.Path)
	}
}

// wbCommitMark is the single letter a commit's file list shows.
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

// wbCommitColor is the status letter's color.
func wbCommitColor(p Palette, kind gitread.ChangeKind) ui.Color {
	switch kind {
	case gitread.Added:
		return p.Green
	case gitread.Deleted:
		return p.Red
	case gitread.Unmerged:
		return p.Red
	case gitread.Renamed, gitread.Copied:
		return p.Cyan
	}
	return p.Amber
}

// wbShortHash is the seven-character hash the details column shows.
func wbShortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}
