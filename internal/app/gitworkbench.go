package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// The workbench's own measures: a top bar, the commit column, the details
// column, and the rows each pane draws.
const (
	wbTopBarHeight        float32 = 44
	wbCommitWidthDefault  float32 = 300
	wbCommitMinWidth      float32 = 240
	wbCommitMaxWidth      float32 = 420
	wbDetailsWidthDefault float32 = 360
	wbDetailsMinWidth     float32 = 300
	wbDetailsMaxWidth     float32 = 520
	wbRowHeight           float32 = 24
	wbSectionHeight       float32 = 26
)

// The three scopes the workbench can show.
const (
	wbScopeCurrent = iota
	wbScopeGroup
	wbScopeAll
)

// wbRepo is one checkout in the workbench: a project, its repository facts, and
// the changes the commit column lists.
type wbRepo struct {
	project projects.Project
	root    string
	branch  string
	changes []gitread.FileChange
	op      gitread.Operation
	loading bool
	loaded  bool
	err     string
}

// displayName is the repository's own name, not the project's alias: two
// projects can point at the same checkout and must read as one row.
func (r *wbRepo) displayName() string {
	if r.root != "" {
		if base := filepath.Base(r.root); base != "" && base != "." {
			return base
		}
	}
	return r.project.Name
}

// workbench is the whole-window Git client: the scopes it shows, the
// repositories it read, and the commit draft shared by all of them.
type workbench struct {
	scope   int
	repos   []*wbRepo
	active  string
	draft   string
	status  string
	busy    bool
	// abortAt is the repository whose abort was clicked once; a destructive
	// operation gets its second yes from the same button.
	abortAt string
	loading bool
	loaded  bool
	// generation drops a refresh that finished after a newer one started or
	// after the workbench closed.
	generation int
	commitWidth  float32
	detailsWidth float32
	// widthKnown guards the settle check below, which writes a width to
	// settings.json once a drag has stopped rather than every frame.
	widthKnown bool
	widthSaved [2]float32
	widthShown [2]float32
	// amend and signOff are the commit column's two switches. signOff is
	// seeded from settings and written back when toggled.
	amend   bool
	signOff bool
	// log is the active repository's history; logGeneration drops an answer
	// that a newer read replaced.
	log           *wbLog
	logGeneration int
	rebase        *wbRebasePlan
	confirm       *wbConfirm
}

// openWorkbench shows the workbench, or brings it back to the front.
func (a *App) openWorkbench() {
	if a.workbench == nil {
		a.workbench = &workbench{
			commitWidth:  wbCommitWidthDefault,
			detailsWidth: wbDetailsWidthDefault,
			signOff:      settingsBool(a.settingsValues, false, "git", "signOff"),
		}
		if width := settingsFloat(a.settingsValues, float64(wbCommitWidthDefault), "git", "commitWidth"); width > 0 {
			a.workbench.commitWidth = float32(width)
		}
		if width := settingsFloat(a.settingsValues, float64(wbDetailsWidthDefault), "git", "detailsWidth"); width > 0 {
			a.workbench.detailsWidth = float32(width)
		}
	}
	if !a.workbench.loaded && !a.workbench.loading {
		a.refreshWorkbench()
	}
}

// closeWorkbench returns the middle column to the sessions and the dock.
func (a *App) closeWorkbench() {
	a.workbench = nil
}

// wbClamp keeps a column width between its bounds.
func wbClamp(value, low, high float32) float32 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// wbSaveWidths stores both column widths once a drag has stopped moving them:
// the splits write every step of the drag, and one write per drag is enough.
func (a *App) wbSaveWidths(c *ui.Context) {
	st := a.workbench
	now := [2]float32{st.commitWidth, st.detailsWidth}
	if !st.widthKnown {
		st.widthKnown = true
		st.widthSaved = now
		st.widthShown = now
		return
	}
	if now == st.widthSaved {
		st.widthShown = now
		return
	}
	if now != st.widthShown {
		st.widthShown = now
		c.After(dockSaveDelay)
		return
	}
	st.widthSaved = now
	a.persistGitSettings(map[string]any{
		"commitWidth":  float64(now[0]),
		"detailsWidth": float64(now[1]),
	})
}

// persistGitSettings merges values into the git group of settings.json and
// keeps the app's copy of the tree.
func (a *App) persistGitSettings(values map[string]any) {
	if a.settingsStore == nil {
		return
	}
	doc, err := a.settingsStore.Patch(settingsPatch([]string{"git"}, values))
	if err != nil {
		a.err = err.Error()
		return
	}
	a.settingsValues = doc.Values
}

// wbLogPageSize is how many commits one page holds.
func (a *App) wbLogPageSize() int {
	size := settingsInt(a.settingsValues, gitlog.DefaultLimit, "git", "logPageSize")
	if size < 20 {
		return 20
	}
	if size > 2000 {
		return 2000
	}
	return size
}

// wbNetworkTimeout bounds one fetch, pull or push.
func (a *App) wbNetworkTimeout() time.Duration {
	seconds := settingsInt(a.settingsValues, 300, "git", "networkTimeoutSeconds")
	if seconds < 30 {
		seconds = 30
	}
	return time.Duration(seconds) * time.Second
}

// wbIgnoreWhitespace reports whether diffs compare lines with whitespace
// removed, so a re-indent is not shown as a change.
func (a *App) wbIgnoreWhitespace() bool {
	return settingsBool(a.settingsValues, false, "git", "ignoreWhitespace")
}

// wbPullRebases reports whether a pull rebases rather than merges.
func (a *App) wbPullRebases() bool {
	return settingsString(a.settingsValues, "git", "pullMode") == "rebase"
}

// wbRepoProjects lists the checkouts the current scope covers. A workspace
// folder is not itself a repository: its members are what the group scope
// shows, and the all scope walks every project and expands the folders.
func (a *App) wbRepoProjects() []projects.Project {
	project, ok := a.project(a.activeProject)
	if !ok {
		return nil
	}
	switch a.workbench.scope {
	case wbScopeCurrent:
		return []projects.Project{project}
	case wbScopeGroup:
		if project.GroupPath != nil && strings.TrimSpace(*project.GroupPath) != "" {
			folder := filepath.Clean(*project.GroupPath)
			var members []projects.Project
			for _, candidate := range a.projectList {
				if candidate.GroupPath == nil || strings.TrimSpace(*candidate.GroupPath) == "" {
					continue
				}
				if filepath.Clean(*candidate.GroupPath) == folder {
					members = append(members, candidate)
				}
			}
			return members
		}
		if children := a.worktreeGroupChildren(project); len(children) > 0 {
			return children
		}
		return []projects.Project{project}
	default:
		var all []projects.Project
		seen := map[string]bool{}
		add := func(candidate projects.Project) {
			key := filepath.Clean(candidate.Path)
			if seen[key] {
				return
			}
			seen[key] = true
			all = append(all, candidate)
		}
		for _, candidate := range a.projectList {
			children := a.worktreeGroupChildren(candidate)
			if len(children) > 0 {
				for _, child := range children {
					add(child)
				}
				continue
			}
			add(candidate)
		}
		return all
	}
}

// refreshWorkbench rereads every repository the scope covers, off the main
// thread, and replaces the commit column when the answer arrives.
func (a *App) refreshWorkbench() {
	st := a.workbench
	if st == nil {
		return
	}
	list := a.wbRepoProjects()
	st.generation++
	generation := st.generation
	st.loading = true
	st.loaded = false
	st.repos = make([]*wbRepo, 0, len(list))
	for _, project := range list {
		st.repos = append(st.repos, &wbRepo{project: project, loading: true})
	}
	if st.active == "" && len(list) > 0 {
		st.active = filepath.Clean(list[0].Path)
	}
	go func(list []projects.Project, scope int) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		reader, readErr := gitread.New()
		out := make([]*wbRepo, 0, len(list))
		for _, project := range list {
			repo := &wbRepo{project: project, loaded: true}
			if readErr != nil {
				repo.err = readErr.Error()
				out = append(out, repo)
				continue
			}
			status, err := reader.ReadStatus(ctx, project.Path)
			if err != nil {
				repo.err = err.Error()
				// A workspace folder is not a repository: outside the current
				// scope it is simply not a row.
				if scope != wbScopeCurrent {
					continue
				}
				out = append(out, repo)
				continue
			}
			repo.root = status.RepositoryRoot
			repo.branch = status.Branch
			repo.changes = status.Changes
			// The marker files are small, so the banner's state rides along with
			// the status instead of needing a second round trip.
			if op, opErr := reader.Operation(ctx, project.Path); opErr == nil {
				repo.op = op
			}
			out = append(out, repo)
		}
		a.post(func() {
			if a.workbench != st || st.generation != generation {
				return
			}
			st.repos = out
			st.loading = false
			st.loaded = true
			if st.active != "" {
				found := false
				for _, repo := range out {
					if filepath.Clean(repo.project.Path) == st.active {
						found = true
						break
					}
				}
				if !found && len(out) > 0 {
					st.active = filepath.Clean(out[0].project.Path)
				}
			}
			a.ensureWorkbenchLog()
		})
	}(list, st.scope)
}

// workbenchView draws the workbench: its bar, then the commit column, the log,
// and the details column.
func (a *App) workbenchView(c *ui.Context) {
	st := a.workbench
	if st == nil {
		return
	}
	p := a.palette
	if st.commitWidth <= 0 {
		st.commitWidth = wbCommitWidthDefault
	}
	if st.detailsWidth <= 0 {
		st.detailsWidth = wbDetailsWidthDefault
	}
	a.ensureWorkbench()
	a.ensureWorkbenchLog()
	ui.Column(c).Fill().Children(func() {
		a.wbTopBar(c)
		ui.Box(c).Height(1).Background(p.Separator)
		st.commitWidth = wbClamp(st.commitWidth, wbCommitMinWidth, wbCommitMaxWidth)
		st.detailsWidth = wbClamp(st.detailsWidth, wbDetailsMinWidth, wbDetailsMaxWidth)
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Split(c, &st.commitWidth, func() {
				a.wbCommitPane(c)
			}, func() {
				// The details column is the split's first pane, laid right to
				// left so it stays on the right edge.
				ui.Row(c).Direction(ui.RightToLeft).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
					ui.Split(c, &st.detailsWidth, func() {
						// Each pane restores left-to-right: direction is inherited,
						// and the details split is laid out right to left.
						ui.Column(c).Direction(ui.LeftToRight).Grow(1).MinWidth(0).Children(func() {
							a.wbDetailsPane(c)
						})
					}, func() {
						ui.Column(c).Direction(ui.LeftToRight).Grow(1).MinWidth(0).Children(func() {
							a.wbLogPane(c)
						})
					}).Grow(1).MinWidth(0)
				})
			}).Grow(1).MinWidth(0)
		})
		a.wbSaveWidths(c)
		a.wbRebaseModal(c)
		a.wbConfirmModal(c)
	})
}

// ensureWorkbench reads the repositories the first time the workbench shows,
// or after a scope change cleared them.
func (a *App) ensureWorkbench() {
	st := a.workbench
	if st == nil || st.loading || st.loaded {
		return
	}
	a.refreshWorkbench()
}

// wbTopBar is the workbench's title row: back, the scope picker, and refresh.
func (a *App) wbTopBar(c *ui.Context) {
	st := a.workbench
	p := a.palette
	ui.Row(c).Height(wbTopBarHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
		a.iconButton(c, "chevron-left", t("返回会话", "Back to sessions"), a.closeWorkbench)
		ui.Text(c, "Git").FontSize(13).Bold().TextColor(p.Ink)
		ui.Box(c).Width(1).Height(18).Background(p.Separator)
		a.wbScopePicker(c)
		ui.Spacer(c)
		if st.loading {
			ui.Text(c, t("读取中…", "Loading…")).FontSize(10).TextColor(p.Faint)
		}
		if repo := a.wbActiveRepo(); repo != nil {
			for _, action := range []struct{ kind, label string }{
				{"fetch", t("抓取", "Fetch")},
				{"pull", t("拉取", "Pull")},
				{"push", t("推送", "Push")},
			} {
				button := ui.Button(c, action.label).FontSize(10).Height(22).Disabled(st.busy)
				if button.Clicked() {
					a.wbNetwork(action.kind)
				}
			}
		}
		a.iconButton(c, "refresh", t("刷新", "Refresh"), a.refreshWorkbench)
		a.iconButton(c, "x", t("关闭 Git 工作台", "Close Git Workbench"), a.closeWorkbench)
	})
}

// wbScopePicker is the current / group / all switch.
func (a *App) wbScopePicker(c *ui.Context) {
	st := a.workbench
	p := a.palette
	labels := []string{t("当前", "Current"), t("分组", "Group"), t("全部", "All")}
	ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
		for i, label := range labels {
			button := ui.Button(c, label).FontSize(10).Height(22)
			if st.scope == i {
				button.Background(p.Chip).TextColor(p.Ink)
			}
			if button.Clicked() && st.scope != i {
				st.scope = i
				st.loaded = false
				st.repos = nil
				st.status = ""
				a.refreshWorkbench()
			}
		}
	})
}

// wbCommitPane is the commit column: the repositories and their files above,
// the shared message and the commit button below.
func (a *App) wbCommitPane(c *ui.Context) {
	st := a.workbench
	p := a.palette
	staged := wbStagedCount(st.repos)
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("提交", "Commit")).FontSize(12).Bold().TextColor(p.Ink)
			if staged > 0 {
				ui.Text(c, fmt.Sprintf("%d", staged)).FontSize(10).TextColor(p.Green)
			}
			ui.Spacer(c)
			if st.busy {
				ui.Text(c, t("处理中…", "Working…")).FontSize(10).TextColor(p.Faint)
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Scroll(c).Grow(1).Padding(4, 8).Children(func() {
			if st.loading && len(st.repos) == 0 {
				ui.Text(c, t("读取仓库…", "Reading repositories…")).FontSize(11).TextColor(p.Faint).Padding(6)
				return
			}
			if len(st.repos) == 0 {
				ui.Text(c, t("这个范围内没有 Git 仓库。", "No Git repositories in this scope.")).FontSize(11).TextColor(p.Faint).Padding(6).MaxLines(3)
				return
			}
			for _, repo := range st.repos {
				a.wbRepoSection(c, repo)
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Column(c).Padding(8, 10).Gap(6).Children(func() {
			ui.TextArea(c, &st.draft).Placeholder(t("提交信息（所有仓库共用）", "Commit message (shared by every repository)")).Height(84).FontSize(12)
			if st.status != "" {
				color := p.Muted
				if st.busy {
					color = p.Faint
				}
				ui.Text(c, st.status).FontSize(10).TextColor(color).MaxLines(3).Ellipsis("…")
			}
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Checkbox(c, &st.amend, t("修补上次提交", "Amend last commit")).FontSize(10)
				if ui.Checkbox(c, &st.signOff, t("签名", "Sign-off")).FontSize(10).Changed() {
					a.persistGitSettings(map[string]any{"signOff": st.signOff})
				}
				ui.Spacer(c)
				label := t("提交", "Commit")
				if staged > 0 {
					label = fmt.Sprintf("%s %d", label, staged)
				}
				blocked := (staged == 0 && !st.amend) || st.busy || strings.TrimSpace(st.draft) == ""
				if ui.Button(c, label).FontSize(11).Disabled(blocked).Clicked() {
					a.wbCommitAll()
				}
			})
		})
	})
}

// wbRepoSection is one repository's header and the files it changed, grouped by
// area in the order the dock uses.
func (a *App) wbRepoSection(c *ui.Context, repo *wbRepo) {
	p := a.palette
	active := filepath.Clean(repo.project.Path) == a.workbench.active
	header := ui.Row(c).Height(wbSectionHeight).Padding(0, 4).Gap(5).Radius(5).AlignItems(ui.Center)
	switch {
	case active:
		header.Background(p.Selection)
	case header.Hovered():
		header.Background(p.Hover)
	}
	header.Children(func() {
		ui.Text(c, repo.displayName()).FontSize(11).Bold().TextColor(p.Ink).MaxLines(1).Ellipsis("…")
		if repo.branch != "" {
			ui.Text(c, "⎇ "+repo.branch).FontSize(9).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		}
		ui.Spacer(c)
		if len(repo.changes) > 0 {
			ui.Text(c, fmt.Sprintf("%d", len(repo.changes))).FontSize(9).TextColor(p.Faint)
		}
	})
	if header.Clicked() {
		next := filepath.Clean(repo.project.Path)
		if a.workbench.active != next {
			a.workbench.active = next
			a.workbench.log = nil
			a.workbench.logGeneration++
		}
	}
	if repo.op.InProgress {
		a.wbOperationBanner(c, repo)
	}
	if repo.loading {
		ui.Text(c, t("读取中…", "Loading…")).FontSize(10).TextColor(p.Faint).Padding(0, 8)
		return
	}
	if repo.err != "" {
		ui.Text(c, repo.err).FontSize(10).TextColor(p.Red).Padding(0, 8).MaxLines(3).Ellipsis("…")
		return
	}
	if len(repo.changes) == 0 {
		ui.Text(c, t("工作区干净。", "Working tree clean.")).FontSize(10).TextColor(p.Faint).Padding(0, 8)
		return
	}
	for _, area := range gitAreaOrder {
		changes := changesInArea(repo.changes, area)
		if len(changes) == 0 {
			continue
		}
		ui.Row(c).Height(20).Padding(0, 4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, gitAreaTitle(area)).FontSize(9).LetterSpacing(0.3).TextColor(p.Muted)
			ui.Text(c, fmt.Sprintf("%d", len(changes))).FontSize(9).TextColor(p.Faint).PaddingStart(4)
			ui.Spacer(c)
			switch area {
			case gitread.Staged:
				if ui.Button(c, t("全部取消", "Unstage All")).FontSize(9).Height(18).Clicked() {
					a.wbUnstageAll(repo)
				}
			case gitread.Unstaged, gitread.UntrackedArea:
				if ui.Button(c, t("全部暂存", "Stage All")).FontSize(9).Height(18).Clicked() {
					a.wbStageAll(repo, area)
				}
			}
		})
		for _, change := range changes {
			a.wbChangeRow(c, repo, change)
		}
	}
}

// wbChangeRow is one file: its checkbox is the index, as in JetBrains' commit
// tool window. A click on the row opens the patch.
func (a *App) wbChangeRow(c *ui.Context, repo *wbRepo, change gitread.FileChange) {
	p := a.palette
	staged := change.Area == gitread.Staged
	row := ui.Row(c).Key("wb:"+filepath.Clean(repo.project.Path)+":"+fmt.Sprintf("%d:%s", change.Area, change.Path)).
		Height(wbRowHeight).Padding(0, 4).Gap(5).Radius(4).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		if change.Area == gitread.Conflicted {
			ui.Text(c, "!").FontSize(10).Bold().TextColor(p.Red).Width(16).TextAlign(ui.Center)
		} else {
			checked := staged
			box := ui.Checkbox(c, &checked, "")
			if box.Changed() {
				if checked {
					a.wbStage(repo, change)
				} else {
					a.wbUnstage(repo, change)
				}
			}
		}
		ui.Text(c, markOf(change)).FontSize(9).Bold().TextColor(colorOf(p, change)).Width(11).TextAlign(ui.Center)
		ui.Text(c, filepath.Base(change.Path)).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
		if change.Added != nil || change.Removed != nil {
			ui.Text(c, counts(change)).FontSize(9).TextColor(p.Faint)
		}
	})
	row.ContextMenu(func(m *ui.Menu) { a.wbChangeMenu(m, repo, change) })
	if row.Clicked() {
		a.workbench.active = filepath.Clean(repo.project.Path)
		a.openDiff(repo.project, change)
	}
}

// wbDetailsPane is the right column: the chosen repository's facts, and the
// place a chosen commit's details will land.
func (a *App) wbDetailsPane(c *ui.Context) {
	p := a.palette
	repo := a.wbActiveRepo()
	if log := a.workbench.log; log != nil && log.selected >= 0 && log.selected < len(log.commits) {
		ui.Column(c).Fill().Children(func() {
			ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, t("提交详情", "Commit")).FontSize(12).Bold().TextColor(p.Ink)
				ui.Spacer(c)
			})
			ui.Box(c).Height(1).Background(p.Separator)
			a.wbCommitDetails(c, log)
		})
		return
	}
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, t("详情", "Details")).FontSize(12).Bold().TextColor(p.Ink)
			ui.Spacer(c)
		})
		ui.Box(c).Height(1).Background(p.Separator)
		ui.Scroll(c).Grow(1).Padding(10, 12).Children(func() {
			if repo == nil {
				ui.Text(c, t("选一个仓库。", "Choose a repository.")).FontSize(11).TextColor(p.Faint)
				return
			}
			ui.Column(c).Gap(10).Children(func() {
				ui.Text(c, repo.displayName()).FontSize(14).Bold().TextColor(p.Ink).MaxLines(2)
				if repo.branch != "" {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						if svg := Chrome("git-branch"); svg != nil {
							ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
						}
						ui.Text(c, repo.branch).FontSize(11).TextColor(p.Muted)
					})
				}
				ui.Text(c, shorten(repo.project.Path)).FontSize(10).TextColor(p.Faint).MaxLines(3).Ellipsis("…")
				if repo.root != "" && filepath.Clean(repo.root) != filepath.Clean(repo.project.Path) {
					ui.Text(c, t("仓库根：", "Repository root: ")+shorten(repo.root)).FontSize(10).TextColor(p.Faint).MaxLines(2).Ellipsis("…")
				}
				ui.Box(c).Height(1).Background(p.Separator)
				staged, changed, untracked := wbAreaCounts(repo.changes)
				ui.Column(c).Gap(4).Children(func() {
					ui.Text(c, t("变更", "Changes")).FontSize(10).LetterSpacing(0.4).TextColor(p.Muted)
					a.wbCountRow(c, t("已暂存", "Staged"), staged, p.Green)
					a.wbCountRow(c, t("未暂存", "Changes"), changed, p.Amber)
					a.wbCountRow(c, t("未跟踪", "Untracked"), untracked, p.Cyan)
				})
				if repo.err != "" {
					ui.Text(c, repo.err).FontSize(10).TextColor(p.Red).MaxLines(4).Ellipsis("…")
				}
				ui.Box(c).Height(1).Background(p.Separator)
				ui.Text(c, t("快捷键", "Shortcuts")).FontSize(10).LetterSpacing(0.4).TextColor(p.Muted)
				ui.Text(c, "⌘⇧G  "+t("打开 / 关闭工作台", "Open / close the workbench")).FontSize(10).TextColor(p.Faint)
				ui.Text(c, "⌘K  "+t("命令面板", "Command palette")).FontSize(10).TextColor(p.Faint)
			})
		})
	})
}

// wbCountRow is one labelled count in the details column.
func (a *App) wbCountRow(c *ui.Context, label string, count int, color ui.Color) {
	p := a.palette
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(6).Height(6).Radius(3).Background(color)
		ui.Text(c, label).FontSize(11).TextColor(p.Muted).Grow(1)
		ui.Text(c, fmt.Sprintf("%d", count)).FontSize(11).TextColor(p.Ink)
	})
}

// wbActiveRepo is the repository the details column describes.
func (a *App) wbActiveRepo() *wbRepo {
	st := a.workbench
	if st == nil {
		return nil
	}
	for _, repo := range st.repos {
		if filepath.Clean(repo.project.Path) == st.active {
			return repo
		}
	}
	if len(st.repos) > 0 {
		return st.repos[0]
	}
	return nil
}

// wbAreaCounts splits one repository's changes into the three counts the
// details column shows.
func wbAreaCounts(changes []gitread.FileChange) (staged, changed, untracked int) {
	for _, change := range changes {
		switch change.Area {
		case gitread.Staged:
			staged++
		case gitread.Unstaged:
			changed++
		case gitread.UntrackedArea:
			untracked++
		}
	}
	return staged, changed, untracked
}

// wbStagedCount is how many files every repository has staged: the number the
// commit button commits.
func wbStagedCount(repos []*wbRepo) int {
	count := 0
	for _, repo := range repos {
		for _, change := range repo.changes {
			if change.Area == gitread.Staged {
				count++
			}
		}
	}
	return count
}

// wbStage stages one file.
func (a *App) wbStage(repo *wbRepo, change gitread.FileChange) {
	a.wbWrite(repo, t("暂存失败", "Staging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Stage(ctx, repo.project.Path, []string{change.Path})
	})
}

// wbUnstage takes one file back out of the index.
func (a *App) wbUnstage(repo *wbRepo, change gitread.FileChange) {
	a.wbWrite(repo, t("取消暂存失败", "Unstaging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Unstage(ctx, repo.project.Path, []string{change.Path})
	})
}

// wbStageAll stages every path in one area of one repository.
func (a *App) wbStageAll(repo *wbRepo, area gitread.Area) {
	paths := wbPathsInArea(repo.changes, area)
	if len(paths) == 0 {
		return
	}
	a.wbWrite(repo, t("暂存失败", "Staging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Stage(ctx, repo.project.Path, paths)
	})
}

// wbUnstageAll takes every staged path of one repository back out.
func (a *App) wbUnstageAll(repo *wbRepo) {
	paths := wbPathsInArea(repo.changes, gitread.Staged)
	if len(paths) == 0 {
		return
	}
	a.wbWrite(repo, t("取消暂存失败", "Unstaging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Unstage(ctx, repo.project.Path, paths)
	})
}

// wbOperationBanner is the strip a paused merge, rebase, cherry-pick or revert
// puts above its repository's files.
func (a *App) wbOperationBanner(c *ui.Context, repo *wbRepo) {
	p := a.palette
	op := repo.op
	ui.Row(c).Height(26).Padding(0, 6).Gap(5).Radius(4).Background(p.Raised).AlignItems(ui.Center).Children(func() {
		ui.Text(c, wbOperationTitle(op)).FontSize(9).TextColor(p.Amber).Grow(1).MaxLines(1).Ellipsis("…")
		if ui.Button(c, t("继续", "Continue")).FontSize(9).Height(18).Clicked() {
			a.workbench.abortAt = ""
			a.wbOperation(repo, "continue")
		}
		if op.Kind != gitread.OperationMerge {
			if ui.Button(c, t("跳过", "Skip")).FontSize(9).Height(18).Clicked() {
				a.workbench.abortAt = ""
				a.wbOperation(repo, "skip")
			}
		}
		key := filepath.Clean(repo.project.Path)
		label := t("中止", "Abort")
		if a.workbench.abortAt == key {
			label = t("确认中止", "Confirm Abort")
		}
		if ui.Button(c, label).FontSize(9).Height(18).Clicked() {
			if a.workbench.abortAt != key {
				a.workbench.abortAt = key
				a.workbench.status = t("再点一次中止，操作中的提交会丢失。", "Click Abort again; the operation's commits are lost.")
				return
			}
			a.workbench.abortAt = ""
			a.wbOperation(repo, "abort")
		}
	})
}

// wbOperationTitle names the paused operation and, for a rebase, its position.
func wbOperationTitle(op gitread.Operation) string {
	var label string
	switch op.Kind {
	case gitread.OperationMerge:
		label = t("合并未完成", "Merge in progress")
	case gitread.OperationRebase:
		label = t("变基未完成", "Rebase in progress")
	case gitread.OperationCherryPick:
		label = t("拣选未完成", "Cherry-pick in progress")
	case gitread.OperationRevert:
		label = t("回退未完成", "Revert in progress")
	default:
		return t("操作未完成", "Operation in progress")
	}
	if op.Kind == gitread.OperationRebase && op.Total > 0 {
		label += fmt.Sprintf(" %d/%d", op.Step, op.Total)
	}
	return label
}

// wbOperation continues, skips or aborts the active repository's paused
// operation. Aborting throws the operation's work away, so it is the one step
// the caller confirms first.
func (a *App) wbOperation(repo *wbRepo, step string) {
	if repo.op.Kind == "" {
		return
	}
	failure := t("操作失败", "Operation failed")
	a.wbWrite(repo, failure, func(ctx context.Context, writer *gitwrite.Writer) error {
		switch step {
		case "continue":
			_, err := writer.OperationContinue(ctx, repo.project.Path, repo.op.Kind)
			return err
		case "skip":
			_, err := writer.OperationSkip(ctx, repo.project.Path, repo.op.Kind)
			return err
		case "abort":
			_, err := writer.OperationAbort(ctx, repo.project.Path, repo.op.Kind)
			return err
		}
		return nil
	})
}

// wbChangeMenu is a workbench row's secondary click. Conflict rows offer the
// two whole-file resolutions; the rest offer the same stage and discard the
// dock does.
func (a *App) wbChangeMenu(m *ui.Menu, repo *wbRepo, change gitread.FileChange) {
	if change.Area == gitread.Conflicted {
		if m.Item(t("保留我方版本", "Keep Ours")).Chosen() {
			a.wbResolve(repo, change, gitwrite.Ours)
		}
		if m.Item(t("保留对方版本", "Keep Theirs")).Chosen() {
			a.wbResolve(repo, change, gitwrite.Theirs)
		}
		return
	}
	if m.Item(t("打开差异", "Open Diff")).Chosen() {
		a.workbench.active = filepath.Clean(repo.project.Path)
		a.openDiff(repo.project, change)
	}
	m.Separator()
	switch change.Area {
	case gitread.Staged:
		if m.Item(t("取消暂存", "Unstage")).Chosen() {
			a.wbUnstage(repo, change)
		}
	case gitread.UntrackedArea:
		if m.Item(t("暂存", "Stage")).Chosen() {
			a.wbStage(repo, change)
		}
	default:
		if m.Item(t("暂存", "Stage")).Chosen() {
			a.wbStage(repo, change)
		}
	}
	if change.Area != gitread.UntrackedArea {
		m.Separator()
		label := t("丢弃改动…", "Discard Changes…")
		if change.Area == gitread.Staged {
			label = t("丢弃暂存的改动…", "Discard Staged Changes…")
		}
		if m.Item(label).Chosen() {
			a.discardOne(repo.project, change)
		}
	}
}

// wbResolve writes one conflict side into the worktree and stages it.
func (a *App) wbResolve(repo *wbRepo, change gitread.FileChange, side gitwrite.ConflictSide) {
	a.wbWrite(repo, t("解决冲突失败", "Resolving the conflict failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.ResolveConflict(ctx, repo.project.Path, change.Path, side)
	})
}

// wbNetwork fetches, pulls or pushes the active repository. It holds the
// workbench busy because the answer can take minutes on a slow remote.
func (a *App) wbNetwork(kind string) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	repo := a.wbActiveRepo()
	if repo == nil {
		st.status = t("先选一个仓库", "Choose a repository first")
		return
	}
	var progress, done string
	switch kind {
	case "fetch":
		progress, done = t("正在抓取…", "Fetching…"), t("抓取完成", "Fetch finished")
	case "pull":
		progress, done = t("正在拉取…", "Pulling…"), t("拉取完成", "Pull finished")
	case "push":
		progress, done = t("正在推送…", "Pushing…"), t("推送完成", "Push finished")
	default:
		return
	}
	st.busy = true
	st.status = progress
	timeout, rebase := a.wbNetworkTimeout(), a.wbPullRebases()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		writer, err := gitwrite.New()
		if err == nil {
			switch kind {
			case "fetch":
				err = writer.FetchAll(ctx, repo.project.Path)
			case "pull":
				_, err = writer.Pull(ctx, repo.project.Path, gitwrite.PullOptions{Rebase: rebase})
			case "push":
				_, err = writer.Push(ctx, repo.project.Path, gitwrite.PushOptions{})
			}
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = progress + t("失败：", " failed: ") + wbNetworkError(err)
				return
			}
			st.status = done
			a.refreshWorkbench()
		})
	}()
}

// wbNetworkError turns the sentinels a remote command returns into what the
// user has to do next; anything else is git's own message.
func wbNetworkError(err error) string {
	switch {
	case errors.Is(err, gitwrite.ErrNoUpstream):
		return t("当前分支没有上游，先发布分支。", "This branch has no upstream; publish it first.")
	case errors.Is(err, gitwrite.ErrNonFastForward):
		return t("远程有本地没有的提交，先拉取。", "The remote has commits you do not; pull first.")
	case errors.Is(err, gitwrite.ErrAuthFailed):
		return t("认证失败，检查凭据或 SSH 密钥。", "Authentication failed; check credentials or the SSH key.")
	case errors.Is(err, gitwrite.ErrNetwork):
		return t("网络不可达，稍后重试。", "The remote is unreachable; try again later.")
	case errors.Is(err, gitwrite.ErrDirtyWorktree):
		return t("工作区有未提交的改动，先提交或暂存。", "Commit or stash your changes first.")
	}
	return err.Error()
}

// wbPathsInArea collects one area's paths in git's order.
func wbPathsInArea(changes []gitread.FileChange, area gitread.Area) []string {
	var paths []string
	for _, change := range changes {
		if change.Area == area {
			paths = append(paths, change.Path)
		}
	}
	return paths
}

// wbWrite runs one write for a repository and rereads the workbench when it
// lands, so the checkboxes and the counts are the index's answer, not a guess.
func (a *App) wbWrite(repo *wbRepo, failure string, run func(context.Context, *gitwrite.Writer) error) {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	st.busy = true
	st.status = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		if err == nil {
			err = run(ctx, writer)
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = failure + t("：", ": ") + err.Error()
				return
			}
			st.status = ""
			a.refreshWorkbench()
		})
	}()
}

// wbCommitAll commits the staged files of every repository, one after another,
// with the one shared message. A failure does not roll back the repositories
// that already committed: the banner reports both sides.
func (a *App) wbCommitAll() {
	st := a.workbench
	if st == nil || st.busy {
		return
	}
	message := strings.TrimSpace(st.draft)
	if message == "" {
		st.status = t("先写提交信息", "Write a commit message first")
		return
	}
	var targets []*wbRepo
	if st.amend {
		// An amend rewrites one branch's tip, so it applies to the active
		// repository only, never to every repository with staged files.
		if repo := a.wbActiveRepo(); repo != nil {
			targets = append(targets, repo)
		}
	} else {
		for _, repo := range st.repos {
			if wbPathsInArea(repo.changes, gitread.Staged) != nil {
				targets = append(targets, repo)
			}
		}
	}
	if len(targets) == 0 && !st.amend {
		st.status = t("还没有暂存任何内容", "Nothing staged yet")
		return
	}
	st.busy = true
	st.status = t("正在提交…", "Committing…")
	amend, signOff := st.amend, st.signOff
	go func(targets []*wbRepo) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		var committed []string
		var failed []string
		var firstErr error
		if err == nil {
			for _, repo := range targets {
				if _, commitErr := writer.CommitWith(ctx, repo.project.Path, gitwrite.CommitOptions{
					Message: message,
					Amend:   amend,
					SignOff: signOff,
				}); commitErr != nil {
					failed = append(failed, repo.displayName())
					if firstErr == nil {
						firstErr = commitErr
					}
					continue
				}
				committed = append(committed, repo.displayName())
			}
		} else {
			firstErr = err
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			switch {
			case len(failed) == 0:
				st.draft = ""
				st.amend = false
				st.status = fmt.Sprintf(t("已在 %d 个仓库提交", "Committed in %d repositories"), len(committed))
			case len(committed) == 0:
				st.status = t("提交失败：", "Commit failed: ") + firstErr.Error()
			default:
				st.status = fmt.Sprintf(t("%d 个仓库已提交，%d 个失败：%s",
					"Committed in %d, failed in %d: %s"), len(committed), len(failed), strings.Join(failed, ", "))
			}
			a.refreshWorkbench()
		})
	}(targets)
}
