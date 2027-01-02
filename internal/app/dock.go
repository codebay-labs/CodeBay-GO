package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// dockUI is the dock's own state: its forms, its last message and the branch
// table the fifth face lists.
type dockUI struct {
	worktreeOpen     bool
	worktreeTreeOpen bool
	worktreeGroups   map[string]bool
	worktreeName     string
	worktreeBranch   string
	branchOpen       bool
	branchesOpen     bool
	branchName       string
	renameOpen       bool
	renameFrom       string
	renameDraft      string

	createOpen bool
	createDir  bool
	createIn   string
	createName string

	// fileForm is the tree entry form fileOpDialog draws: fileFormRename,
	// fileFormMove or fileFormDelete on the entry at filePath.
	fileOpen  bool
	fileForm  int
	filePath  string
	fileDir   bool
	fileDraft string

	confirm dockConfirm
	status  string
	failed  bool
	busy    bool

	branches map[string]*branchPanel

	// widthRestored marks the saved dock width as read. widthKnown marks the
	// width the split laid out as saved, widthShown the one the last frame
	// showed: a width that stops changing is written once.
	widthRestored bool
	widthKnown    bool
	widthSaved    float32
	widthShown    float32

	agentSplit float32

	codeGitOpen map[string]bool

	// headClose is consumed by the first header row of the frame: the close
	// button rides that row, never the panes below it.
	headClose bool

	// hist* is the file history the dock shows while a patch is in front.
	histPath    string
	histQuery   string
	histCommits []protocol.GitCommit
	histErr     string
	histBusy    bool
}

// dockConfirm is a plan waiting for its second yes: what it would do, the
// token that applies it, and the writer holding that token.
type dockConfirm struct {
	open    bool
	title   string
	action  string
	details []string
	warning string
	token   string
	writer  *gitGateway
	// run executes a deferred plan+apply after confirmation so opening the
	// dialog never blocks on remote SSH round trips.
	run           func(ctx context.Context, w *gitGateway) (string, error)
	progressTitle string
	progressDesc  string
	project       projects.Project
	done          string
	failure       string
	after         func()
}

// dockSt returns the dock state, creating it on first use.
func (a *App) dockSt() *dockUI {
	if st, ok := a.dockState.(*dockUI); ok {
		return st
	}
	st := &dockUI{branches: map[string]*branchPanel{}, worktreeTreeOpen: true,
		agentSplit: 220, codeGitOpen: map[string]bool{}}
	a.dockState = st
	return st
}

// dockSplit lays the workspace and the dock out with the ui package's own
// split: the line between them belongs to the layout, so it stays on the dock's
// edge however far the pointer drags, the arrows move it once it has the focus,
// and it can be dragged or stepped like any other split in the app. The dock is
// the split's first pane laid right to left, so the width it keeps is the dock's
// own, the one the settings hold.
// activeSplitDiffTab returns the active ACP tab when its side-by-side Inspector
// (Diff or File preview) is open in the dock.
func (a *App) activeSplitDiffTab() *Tab {
	return a.activeInspectorTab()
}

// dockWidthSpec resolves the active dock's width pointer, bounds, reset width,
// and whether the settled width should be persisted to settings.
func (a *App) dockWidthSpec() (ptr *float32, minW, maxW, resetW float32, persist bool) {
	a.restoreDockWidth()
	if splitTab := a.activeSplitDiffTab(); splitTab != nil {
		if splitTab.agentSplitDiffWidth <= 0 {
			splitTab.agentSplitDiffWidth = 440
		}
		splitTab.agentSplitDiffWidth = float32(settingsClamp(float64(splitTab.agentSplitDiffWidth), 300, 720))
		return &splitTab.agentSplitDiffWidth, 300, 720, 440, false
	}
	a.dockWidth = dockWidthClamp(a.resolvedDockWidth())
	return &a.dockWidth, dockMinWidth, dockMaxWidth, dockWidth, true
}

// saveSettledDockWidth stores the dock's width once a drag has stopped moving
// it: the split writes every step of the drag into the width, and one write of
// the settings per drag is enough.
func (a *App) saveSettledDockWidth() {
	c := ui.Current()
	st := a.dockSt()
	if !st.widthKnown {
		st.widthKnown = true
		st.widthSaved = a.dockWidth
		st.widthShown = a.dockWidth
		return
	}
	if a.dockWidth == st.widthSaved {
		st.widthShown = a.dockWidth
		return
	}
	if a.dockWidth != st.widthShown {
		// Still moving: ask for another frame to look at it again.
		st.widthShown = a.dockWidth
		c.After(dockSaveDelay, a.saveSettledDockWidth)
		return
	}
	st.widthSaved = a.dockWidth
	st.widthShown = a.dockWidth
	a.saveDockWidth()
}

// saveDockWidth stores the width the user dragged or stepped to.
func (a *App) saveDockWidth() {
	// ui.* stays outside the settings schema, so Patch keeps it as is.
	if err := a.saveSetting([]string{"ui", "dockWidth"}, float64(a.dockWidth)); err != nil {
		a.status = t("保存侧栏宽度失败：", "Could not save the sidebar width: ") + err.Error()
	}
}

// dockBody is the dock's content inside the shared card: its face picker and
// the face it shows, with no card of its own.
func (a *App) dockBody() {
	watchUI(func() string { return a.dockBodyKey() }, func(string) { a.dockBodyView() })
}

// dockBodyKey names everything the dock's faces are built from. The view runs
// once in mygo 1.0, so a change to any of it rebuilds the dock on the next
// frame; plain model fields still arrive here through watchUI's OnFrame poll.
func (a *App) dockBodyKey() string {
	var b strings.Builder
	st := a.dockSt()
	if a.mode() == workspace.Code {
		fmt.Fprintf(&b, "code|%s|%s|%t|", a.activeProject, a.activeTab, a.editorHistory)
		if tab := a.runs.Get(a.activeTab); tab != nil {
			isConv := tab.IsAgent() && a.coverTab() != tab
			fmt.Fprintf(&b, "%p|%v|%s|%t|%d|%d|%d|", tab, tab.kind, tab.agentStatus, isConv, len(tab.agentEntries), len(tab.agentChanges), len(tab.agentStderr))
		}
		return b.String()
	}
	fmt.Fprintf(&b, "m%d|p%s|t%s|f%s|df%d|dc%t|ec%t|", a.mode(), a.activeProject, a.activeTab, a.frontKind(), a.dockFace, a.dockCollapsed, a.editorCollapsed)
	if tab := a.runs.Get(a.activeTab); tab != nil {
		fmt.Fprintf(&b, "tab:%p:%v:%s:%d:%d:%s:", tab, tab.kind, tab.agentStatus, len(tab.agentEntries), len(tab.agentChanges), tab.agentError)
	}
	if d := a.diffActive; d != nil {
		fmt.Fprintf(&b, "diff:%p:%s:%s:%s:%p|", d, d.projectID, d.change.Path, d.commit, d.inlinePatch)
	}
	if c := a.commitActive; c != nil {
		fmt.Fprintf(&b, "commit:%p:%s:%t:%s:%t:%d:%d|", c, c.hash, c.loading, c.err, c.meta != nil, len(c.files), len(c.branches))
	}
	if br := a.branchActive; br != nil {
		fmt.Fprintf(&b, "branch:%p:%s:%t:%s:%d|", br, br.name, br.loading, br.err, len(br.commits))
	}
	if data, ok := a.panels[a.activeProject]; ok && data != nil {
		fmt.Fprintf(&b, "panel:%p:%t:%s:%s:%d:%d:%d:%s|", data, data.loading, data.root, data.branch, len(data.changes), len(data.worktrees), len(data.repos), data.errorDetail())
	}
	for _, p := range a.dockSt().branches {
		if p != nil {
			fmt.Fprintf(&b, "bp:%p:%t:%s:%d:%d:%s|", p, p.loading, p.err, len(p.branches), len(p.history), p.historyErr)
		}
	}
	fmt.Fprintf(&b, "ds:%s:%t:%t:%s:%s:%t:%t:%t:%s:%s:%t:%d:%s:%t:%t:%t:%d:%v|", st.status, st.failed, st.busy, st.histPath, st.histErr, st.histBusy, st.worktreeTreeOpen, st.renameOpen, st.renameFrom, st.createIn, st.createDir, st.fileForm, st.filePath, st.fileDir, st.branchOpen, st.branchesOpen, len(st.histCommits), st.codeGitOpen)
	fmt.Fprintf(&b, "ws:%s:wg:%s|", a.activeWorkspace, a.worktreeGroupsKey())
	if wb := a.workbench; wb != nil {
		fmt.Fprintf(&b, "wb:%p:%d:%t:%t:%s:%s:%d:", wb, wb.generation, wb.loading, wb.loaded, wb.active, wb.status, len(wb.repos))
		for _, repo := range wb.repos {
			if repo != nil {
				fmt.Fprintf(&b, "%p:%s:%s:%t:%s:%d:%d:%d:%t:%t:%s;", repo, repo.key(), repo.branch, repo.loading, repo.err, len(repo.changes), len(repo.stashes), len(repo.remotes), repo.op.InProgress, repo.loaded, repo.op.Kind)
			}
		}
	}
	return b.String()
}

func (a *App) dockBodyView() {
	p := a.palette
	a.restoreDockWidth()
	if a.mode() == workspace.Code {
		a.editorAgent()
		return
	}
	if a.mode() == workspace.Channels {
		// Channels owns its horizontal padding so dividers can span edge to
		// edge and the scroll bar can sit at the dock edge.
		ui.Column().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 10, 0), s.Gap(0)).Children(func() {
			a.channelsDock()
		})
		return
	}
	ui.Column().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 10, 10, 10), s.Gap(8)).Children(func() {
		project, ok := a.project(a.activeProject)
		if !ok {
			height := dockRowHeight
			if a.mode() == workspace.Git {
				height = lightsRowHeight
			}
			ui.Row().Style(s.Height(height), s.Align(s.Center), s.Gap(6)).DragWindow().Children(func() {
				ui.Text(t("先添加一个项目。", "Add a project first.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Grow(1))
				a.dockCloseButton()
			})
			return
		}
		a.ensurePanels(project)
		data := a.panelsFor(project.ID)
		// The first header row carries the close button, so the pane's title
		// and the close share one line instead of stacking two bars.
		a.dockSt().headClose = true
		// The dock serves the tab in front, not the activity bar: the middle
		// strip mixes sessions, shells, files and patches, and each keeps its
		// own helpers. With nothing in front the mode's own stack shows.
		tab := a.runs.Get(a.activeTab)
		// frontKind, not the raw front flag: the fallbacks decide what the
		// middle shows after a tab closes, and the dock must agree with it.
		switch a.frontKind() {
		case "commit":
			a.commitBranchFace(a.commitActive)
		case "branch":
			a.branchLogFace(a.branchActive)
		case "diff":
			a.fileHistoryFace(project)

		case "run":
			if tab != nil && tab.Term() != nil {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
					a.shellFace(project)
				})
			} else if tab != nil && tab.IsAgent() {
				a.agentInspectorSwitcher(tab)
				switch agentInspectorKind(tab) {
				case agentInspectorDiff:
					a.agentSplitDiffFace(tab)
				case agentInspectorFile:
					a.agentInspectorFileFace(tab, false)
				default:
					a.agentStack(project, data, tab)
				}
			} else {
				a.agentStack(project, data, tab)
			}
		default:
			switch a.mode() {
			case workspace.Git:
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
					a.codeGitFace(data)
				})
			default:
				a.agentStack(project, data, tab)
			}
		}
	})
}

// agentStack is the session tab's dock: worktrees above, the session's own
// changes below, with a draggable line between them.
func (a *App) agentStack(project projects.Project, data *panelData, tab *Tab) {
	st := a.dockSt()
	ui.SplitVertical(bindUI(&st.agentSplit), func() {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
			a.worktreesFace(project, data)
		})
	}, func() {
		a.agentGitFace(tab, project, data)
	}).Style(s.Grow(1), s.MinHeight(0))
}

// fileHistoryFace is the dock while a patch is in front: the commits that
// touched that file, newest first. A row opens the commit's own patch for the
// file -- the same click the workbench's commit file list uses.
func (a *App) fileHistoryFace(project projects.Project) {
	p := a.palette
	st := a.dockSt()
	path := strings.TrimPrefix(a.diffActive.change.Path, "file://")
	if path != st.histPath || (len(st.histCommits) == 0 && st.histErr == "" && !st.histBusy) {
		a.loadFileHistory(project, path)
	}
	a.dockHeader(t("文件历史", "File history"), filepath.Base(path))
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.SearchField(bindUI(&st.histQuery)).
			Placeholder(t("标题或内容…", "Subject or body…")).Label(t("搜索提交", "Search commits"))

		// Re-filter as the query changes instead of freezing the first mount's view.
		watchUI(func() string { return st.histQuery }, func(string) {
			q := strings.ToLower(strings.TrimSpace(st.histQuery))
			commits := st.histCommits
			if q != "" {
				commits = nil
				for _, commit := range st.histCommits {
					if strings.Contains(strings.ToLower(commit.Subject), q) ||
						strings.Contains(strings.ToLower(commit.Body), q) {
						commits = append(commits, commit)
					}
				}
			}
			switch {
			case st.histBusy:
				ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
			case st.histErr != "":
				ui.Text(st.histErr).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3), s.Padding(8))
			case len(st.histCommits) == 0:
				ui.Text(t("这个文件还没有提交记录。", "No commits touch this file yet.")).
					Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
			case len(commits) == 0:
				ui.Text(t("没有匹配的提交。", "No matching commits.")).
					Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
			default:
				ui.ScrollView().TrackScroll(a.scrollState("file-history:"+project.ID+":"+path)).Style(s.Grow(1), s.Gap(1)).Children(func() {
					for _, commit := range commits {
						row := ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
						row.Style(s.Hover(s.Background(p.Hover)))
						row.Children(func() {
							short := commit.Hash
							if len(short) > 7 {
								short = short[:7]
							}
							ui.Text(short).Style(s.FontSize(10), s.TextColor(p.Faint), s.Width(52))
							ui.Text(commit.Subject).Style(s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
							ui.Text(commit.AuthoredAt.Format("01-02 15:04")).Style(s.FontSize(9.5), s.TextColor(p.Faint))
						})
						row.OnClick(func() {
							a.openCommitDiff(project, commit.Hash, path)
						})
					}
				})
			}
		})
	})
}

// loadFileHistory reads one file's log into the dock, off the main thread.
func (a *App) loadFileHistory(project projects.Project, path string) {
	st := a.dockSt()
	st.histPath, st.histCommits, st.histErr, st.histBusy = path, nil, "", true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		gateway := a.gitForProject(project)
		abs := path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(project.Path, abs)
		}
		root := project.Path
		if r, e := gateway.RepositoryRoot(ctx, filepath.Dir(abs)); e == nil && r != "" {
			root = r
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			rel = path
		}
		commits, err := gateway.FileHistory(ctx, root, filepath.ToSlash(rel), 100)
		a.post(func() {
			if st.histPath != path {
				return
			}
			st.histBusy = false
			if err != nil {
				st.histErr = err.Error()
				return
			}
			st.histCommits = commits
		})
	}()
}

// agentGitFace is the dock's lower pane in Agent mode: the files the active
// session's turns changed, each opening the middle diff tab -- not the whole
// working tree the Git face summarises.
func (a *App) agentGitFace(tab *Tab, project projects.Project, data *panelData) {
	p := a.palette
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
		if tab == nil || len(tab.agentChanges) == 0 {
			a.dockHeader(t("Git", "Git"), data.branch)
			ui.Text(t("本轮会话还没有改动。", "No changes from this session yet.")).
				Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
			return
		}
		a.dockHeader(t("Git", "Git"), fmt.Sprintf(t("本轮 %d 个文件", "%d files this turn"), len(tab.agentChanges)))
		ui.ScrollView().TrackScroll(a.scrollState("agent-git-changes:"+tab.ID)).Style(s.Grow(1), s.Gap(1)).Children(func() {
			for _, f := range tab.agentChanges {
				row := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
				hovered := hoverSignal(row)
				row.Style(s.Hover(s.Background(p.Hover)))
				row.Children(func() {
					ui.Text(filepath.Base(f.Path)).Style(s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…")).Tooltip(f.Path)
					ui.Textf("+%d", f.Added).Style(s.FontSize(9.5), s.TextColor(p.Green))
					ui.Textf("−%d", f.Removed).Style(s.FontSize(9.5), s.TextColor(p.Red))
					ui.Show(func() bool { return hovered.Get() && tab.IsAgent() }, func() {
						sp := ui.ButtonBase().Style(s.Width(18), s.Height(18), s.Radius(4)).
							Label(t("分屏审阅", "Split diff")).Tooltip(t("在对话右侧分屏查看 Diff", "Open side-by-side next to chat"))
						sp.Style(s.Hover(s.Background(p.ChipHover)))
						sp.Children(func() {
							if svg := Chrome("columns"); svg != nil {
								ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Muted))
							}
						})
						sp.OnClick(func() {
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
						})
					})
				})
				row.OnClick(func() {
					a.agentOpenChange(tab, f.Path, f.Area)
				})
			}
		})
	})
}

// codeGitFace is the Git dock: the working tree of every
// repository under the project, one collapsed group per checkout, each file
// opening the middle diff tab.
func (a *App) codeGitFace(data *panelData) {
	watchUI(func() string {
		st := a.dockSt()
		wb := a.workbench
		var wbKey string
		if wb != nil {
			wbKey = fmt.Sprintf("%p:%t:%t:%s", wb, wb.loading, wb.loaded, wb.active)
			for _, repo := range wb.repos {
				if repo != nil {
					wbKey += fmt.Sprintf(";%p:%t:%s:%d", repo, repo.loading, repo.err, len(repo.changes))
				}
			}
		}
		return fmt.Sprintf("%p|%v|%s", data, st.codeGitOpen, wbKey)
	}, func(string) { a.codeGitFaceView(data) })
}

func (a *App) codeGitFaceView(data *panelData) {
	p := a.palette
	st := a.dockSt()
	a.ensureWorkbench()
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
		a.dockHeader(t("Git", "Git"), data.branch)
		wb := a.workbench
		if wb == nil || wb.loading {
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
			return
		}
		if len(wb.repos) == 0 {
			ui.Text(t("这个范围内没有 Git 仓库。", "No Git repositories in this scope.")).
				Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
			return
		}
		ui.ScrollView().TrackScroll(a.scrollState("code-git-face:"+a.activeProject)).Style(s.Grow(1), s.Gap(2)).Children(func() {
			for _, repo := range wb.repos {
				key := filepath.Clean(repo.project.Path)
				open := st.codeGitOpen[key]
				header := ui.Row().Style(s.Width(s.Fill), s.Height(treeRowHeight), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
				header.Style(s.Hover(s.Background(p.Hover)))
				header.Children(func() {
					chevron := "chevron-right"
					if open {
						chevron = "chevron-down"
					}
					if svg := Chrome(chevron); svg != nil {
						ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.Faint))
					}
					ui.Text(repo.displayName()).Style(s.FontSize(listItemFont), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
					if repo.branch != "" {
						ui.Text("⎇ "+repo.branch).Style(s.FontSize(badgeFont), s.MaxWidth(s.Percent(46)), s.Ellipsis("…"), s.TextColor(p.Faint), s.MaxLines(1)).Tooltip(repo.branch)
					}
					ui.Textf("%d", len(repo.changes)).Style(s.FontSize(badgeFont), s.TextColor(p.Faint))
				})
				header.OnClick(func() {
					st.codeGitOpen[key] = !open
				})
				if !open {
					continue
				}
				switch {
				case repo.loading:
					ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(0, 8))
				case repo.err != "":
					ui.Text(repo.err).Style(s.FontSize(metaFont), s.TextColor(p.Red), s.Padding(0, 8), s.MaxLines(3))
				case len(repo.changes) == 0:
					ui.Text(t("工作区干净。", "Working tree clean.")).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Padding(0, 8))
				default:
					for _, area := range gitAreaOrder {
						changes := changesInArea(repo.changes, area)
						if len(changes) == 0 {
							continue
						}
						ui.Text(gitAreaTitle(area)).Style(s.FontSize(badgeFont), s.LetterSpacing(0.3), s.TextColor(p.Muted), s.Padding(2, 8, 0, 8))
						for _, change := range changes {
							// Read-only here: no index checkbox, no staging --
							// the row's one job is opening the middle patch.
							row := ui.Row().Style(s.Width(s.Fill), s.Height(treeRowHeight), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
							row.Style(s.Hover(s.Background(p.Hover)))
							row.Children(func() {
								ui.Text(markOf(change)).Style(s.FontSize(badgeFont), s.FontWeight(s.Bold), s.TextColor(colorOf(p, change)), s.Width(11), s.TextAlign(s.Center))
								ui.Text(filepath.Base(change.Path)).Style(s.FontSize(listItemFont), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…")).Tooltip(change.Path)
								if change.Added != nil || change.Removed != nil {
									ui.Text(counts(change)).Style(s.FontSize(badgeFont), s.TextColor(p.Faint))
								}
							})
							row.OnClick(func() {
								a.jumpToMode(workspace.Git, t("返回 Code", "Back to Code"))
								a.openDiff(repo.project, change)
							})
						}
					}
				}
			}
		})
	})
}

// The range the dock stays usable in, and the pause after which a drag counts
// as done and its width is saved.
const (
	dockMinWidth  float32 = 220
	dockMaxWidth  float32 = 560
	dockSaveDelay         = 150 * time.Millisecond
)

// restoreDockWidth applies the saved width once, when settings are first read.
func (a *App) restoreDockWidth() {
	st := a.dockSt()
	if st.widthRestored || a.settingsValues == nil {
		return
	}
	st.widthRestored = true
	a.dockWidth = dockWidthClamp(float32(settingsFloat(a.settingsValues, float64(dockWidth), "ui", "dockWidth")))
}

// resolvedDockWidth is the card's width; an App built without New still gets the default.
func (a *App) resolvedDockWidth() float32 {
	if a.dockWidth <= 0 {
		return dockWidth
	}
	return a.dockWidth
}

// dockWidthClamp holds a dragged width between the bounds the card needs.
func dockWidthClamp(width float32) float32 {
	return float32(settingsClamp(float64(width), float64(dockMinWidth), float64(dockMaxWidth)))
}

// OpenBranchesForRender opens the branch sheet, for the headless renderer.
func (a *App) OpenBranchesForRender() { a.dockSt().branchesOpen = true }

// CloseReadingForRender leaves a file or patch for the headless renderer.
func (a *App) CloseReadingForRender() { a.closeReading() }

// OpenWorkbenchForRender opens the Git workbench in the headless renderer.
func (a *App) OpenWorkbenchForRender() { a.switchMode(workspace.Git); a.openWorkbench() }

// CloseWorkbenchForRender closes the Git workbench in the headless renderer.
func (a *App) CloseWorkbenchForRender() { a.switchMode(workspace.Agent) }

// CloseBranchesForRender closes the branch sheet again.
func (a *App) CloseBranchesForRender() { a.dockSt().branchesOpen = false }

// ShowDockFaceForRender selects a dock face, for the headless render harness.
func (a *App) ShowDockFaceForRender(face int) { a.dockFace = face }

// ExpandTreeFolderForRender opens a folder in the project tree, for the
// headless renderer. dir is the project relative folder, slash separated.
func (a *App) ExpandTreeFolderForRender(dir string) {
	if a.openDirs == nil {
		a.openDirs = map[string]bool{}
	}
	a.openDirs[dir] = true
}

// dockDialogs draws the forms the dock can ask for; Modal puts them above the
// window whichever column built them.
func (a *App) dockDialogs() {
	watchUI(func() string {
		st := a.dockSt()
		return fmt.Sprintf("%s|%t|%s|%s|%s|%t|%t|%t|%s|%t|%t|%t|%s|%t|%d|%s|%t",
			a.activeProject,
			st.confirm.open, st.confirm.title, st.confirm.action, st.confirm.warning,
			st.worktreeOpen, st.branchOpen,
			st.renameOpen, st.renameFrom, st.branchesOpen,
			st.createOpen, st.createDir, st.createIn,
			st.fileOpen, st.fileForm, st.filePath, st.fileDir)
	}, func(string) { a.dockDialogsView() })
}

func (a *App) dockDialogsView() {
	a.confirmDialog()
	a.newWorktreeDialog()
	a.newBranchDialog()
	a.renameBranchDialog()
	a.branchesDialog()
	a.fileCreateDialog()
	a.fileOpDialog()
}

// confirmDialog is the reusable second stage of every destructive action: what
// the plan found, then one button that spends it.
func (a *App) confirmDialog() {
	st := a.dockSt()
	confirm := &st.confirm
	if !confirm.open {
		return
	}
	p := a.palette
	modalUI(&confirm.open, func() {
		panelForm(400).Children(func() {
			a.desktopDialogHeader(confirm.title, t("关闭", "Close"), func() { confirm.open = false })
			ui.Column().Style(s.Gap(2)).Children(func() {
				for _, line := range confirm.details {
					ui.Text(line).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
				}
			})
			if confirm.warning != "" {
				ui.Text(confirm.warning).Style(s.FontSize(11), s.TextColor(p.Amber), s.MaxLines(3))
			}
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					confirm.open = false
				})
				action := confirm.action
				if action == "" {
					action = t("确认", "Confirm")
				}
				dangerButton(action).OnClick(func() {
					a.applyDockConfirm()
				})
			})
		})
	})
	if !st.confirm.open {
		st.confirm = dockConfirm{}
	}
}

// dockBegin marks one write running and refuses a second; false when it refused.
func (a *App) dockBegin(text string) bool {
	st := a.dockSt()
	switch {
	case st.confirm.open:
		st.status, st.failed = t("先处理当前的确认对话框。", "Finish the confirmation dialog first."), true
		return false
	case st.busy:
		st.status, st.failed = t("上一个操作还没完成。", "The previous operation is still running."), true
		return false
	}
	st.busy, st.status, st.failed = true, text, false
	return true
}

// dockFinish ends a write with what it did or refused. a.status carries the
// same words to the composer's footer.
func (a *App) dockFinish(text string, failed bool) {
	st := a.dockSt()
	st.busy, st.status, st.failed = false, text, failed
	a.status = text
}

// dockWrite runs one git write off the main thread, then refreshes the dock.
// ponytail: one 3-minute budget for every write; split it if a non-fetch write
// must fail faster.
func (a *App) dockWrite(failure, success string, project projects.Project,
	run func(context.Context, *gitGateway) error, after func()) {
	if !a.dockBegin(t("正在执行…", "Working…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		err := run(ctx, a.gitForProject(project))
		if err != nil {
			a.post(func() {
				a.dockFinish(failure+t("：", ": ")+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		a.post(func() {
			a.dockFinish(success, false)
			if after != nil {
				after()
			}
			a.refreshDock(project)
		})
	}()
}

// applyDockConfirm spends the confirmed plan off the main thread.
func (a *App) applyDockConfirm() {
	st := a.dockSt()
	confirm := st.confirm
	st.confirm = dockConfirm{}
	progressTitle := strings.TrimSpace(confirm.progressTitle)
	if progressTitle == "" {
		progressTitle = t("正在执行…", "Working…")
	}
	if confirm.run != nil {
		if !a.dockBegin(progressTitle) {
			return
		}
		a.notifyProgressToast("git-confirm", progressTitle, confirm.progressDesc)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			var detail string
			detail, err := confirm.run(ctx, a.gitForProject(confirm.project))
			if err != nil {
				errText := dockPlanError(err)
				msg := confirm.failure + t("：", ": ") + errText
				a.post(func() {
					a.dockFinish(msg, true)
					if a.workbench != nil {
						a.workbench.status, a.workbench.statusErr = "", false
					}
					a.notifyToast(ui.Toast{ID: "git-confirm", Title: confirm.failure, Description: errText, Type: "error", Timeout: 6 * time.Second})
					a.refreshDock(confirm.project)
				})
				return
			}
			done := confirm.done
			if trimmed := strings.TrimSpace(detail); trimmed != "" {
				done += " " + trimmed
			}
			a.post(func() {
				a.dockFinish(done, false)
				if a.workbench != nil {
					a.workbench.status, a.workbench.statusErr = "", false
				}
				a.notifyToast(ui.Toast{ID: "git-confirm", Title: done, Type: "success", Timeout: 3 * time.Second})
				if confirm.after != nil {
					confirm.after()
				}
				a.refreshDock(confirm.project)
			})
		}()
		return
	}
	if confirm.writer == nil || confirm.token == "" || !a.dockBegin(progressTitle) {
		return
	}
	a.notifyProgressToast("git-confirm", progressTitle, confirm.progressDesc)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := confirm.writer.Apply(ctx, confirm.token)
		if err != nil {
			errText := dockPlanError(err)
			a.post(func() {
				a.dockFinish(confirm.failure+t("：", ": ")+errText, true)
				if a.workbench != nil {
					a.workbench.status, a.workbench.statusErr = "", false
				}
				a.notifyToast(ui.Toast{ID: "git-confirm", Title: confirm.failure, Description: errText, Type: "error", Timeout: 6 * time.Second})
				a.refreshDock(confirm.project)
			})
			return
		}
		done := confirm.done
		if detail := strings.TrimSpace(result.Detail); detail != "" {
			done += " " + detail
		}
		a.post(func() {
			a.dockFinish(done, false)
			if a.workbench != nil {
				a.workbench.status, a.workbench.statusErr = "", false
			}
			a.notifyToast(ui.Toast{ID: "git-confirm", Title: done, Type: "success", Timeout: 3 * time.Second})
			if confirm.after != nil {
				confirm.after()
			}
			a.refreshDock(confirm.project)
		})
	}()
}

// dockPlanError names the one failure a fresh confirmation fixes.
func dockPlanError(err error) string {
	switch {
	case gitReasonIs(err, protocol.GitReasonTokenExpired):
		return t("确认已过期，请重新发起。", "The confirmation expired; start the action again.")
	case gitReasonIs(err, protocol.GitReasonTokenUnknown):
		return t("确认已失效，请重新发起。", "The confirmation is no longer valid; start the action again.")
	}
	return err.Error()
}

// refreshDock re-reads the git facts and drops the branch cache after a write.
func (a *App) refreshDock(project projects.Project) {
	root := a.branchRepoRoot(project)
	forgetBranch(project.Path)
	forgetBranch(root)
	a.refreshPanels(project)
	if st, ok := a.dockState.(*dockUI); ok {
		delete(st.branches, project.ID)
		if root != "" {
			delete(st.branches, branchCacheKey(project.ID, root))
		}
	}
}

// dockStatusLine is the dock's last word: a failure in red, a result faint.
func (a *App) dockStatusLine() {
	st := a.dockSt()
	if st.status == "" {
		return
	}
	color := a.palette.Muted
	if st.failed {
		color = a.palette.Red
	}
	ui.Text(st.status).Style(s.FontSize(10), s.TextColor(color), s.MaxLines(2), s.Ellipsis("…"))
}

func (a *App) dockHeader(title, detail string) {
	p := a.palette
	st := a.dockSt()
	isTop := st.headClose
	height := dockRowHeight
	if isTop && a.mode() == workspace.Git {
		height = lightsRowHeight
	}
	row := ui.Row().Style(s.Height(height), s.Align(s.Center), s.Gap(6))
	if isTop {
		row.DragWindow()
	}
	row.Children(func() {
		ui.Text(title).Style(s.FontSize(sectionTitleFont), s.FontWeight(600), s.TextColor(p.Ink), s.Grow(1))
		if detail != "" {
			ui.Text(detail).Style(s.FontSize(metaFont), s.TextColor(p.Faint), s.Ellipsis("…"))
		}
		if st.headClose {
			st.headClose = false
			a.dockCloseButton()
		}
	})
}

// dockCloseButton collapses the dock; it rides the first header row.
func (a *App) dockCloseButton() {
	a.iconButton("x", t("收起右栏", "Collapse the dock"), func() { a.dockCollapsed = true }).Style(s.MinWidth(0))
}

// gitAreaOrder is the order a list draws: conflicts first, untracked last.
var gitAreaOrder = []protocol.GitArea{protocol.GitAreaConflicted, protocol.GitAreaStaged, protocol.GitAreaUnstaged, protocol.GitAreaUntracked}

// changesInArea keeps git's own order inside one section.
func changesInArea(changes []protocol.GitFileChange, area protocol.GitArea) []protocol.GitFileChange {
	var rows []protocol.GitFileChange
	for _, change := range changes {
		if change.Area == area {
			rows = append(rows, change)
		}
	}
	return rows
}

func gitAreaTitle(area protocol.GitArea) string {
	switch area {
	case protocol.GitAreaConflicted:
		return t("冲突", "Conflicts")
	case protocol.GitAreaStaged:
		return t("已暂存", "Staged")
	case protocol.GitAreaUnstaged:
		return t("变更", "Changes")
	case protocol.GitAreaUntracked:
		return t("未跟踪", "Untracked")
	}
	return ""
}

func (a *App) shellFace(project projects.Project) {
	p := a.palette
	a.dockHeader("shell", "")
	ui.Text(shorten(project.Path)).Style(s.FontSize(10), s.TextColor(p.Faint), s.Padding(2))
	ui.Button(t("在这个目录打开 shell", "Open a Shell in This Directory")).OnClick(func() {
		a.openShell(project.Path)
	})
	ui.Text(t("shell 会在中间列开一个新标签。", "The shell opens as a new tab in the middle column.")).Style(s.FontSize(10), s.TextColor(p.Faint), s.Padding(2))
}

func branchOf(data *panelData) string {
	if data == nil || data.branch == "" {
		return ""
	}
	return "⎇ " + data.branch
}

func shorten(path string) string {
	home := homeDir()
	if strings.HasPrefix(path, home) {
		return "~" + strings.TrimPrefix(path, home)
	}
	return path
}

func markOf(change protocol.GitFileChange) string {
	switch change.Kind {
	case protocol.GitChangeAdded:
		return "A"
	case protocol.GitChangeDeleted:
		return "D"
	case protocol.GitChangeRenamed:
		return "R"
	case protocol.GitChangeUntracked:
		return "?"
	case protocol.GitChangeUnmerged:
		return "!"
	}
	return "M"
}

func colorOf(p Palette, change protocol.GitFileChange) s.Color {
	switch change.Kind {
	case protocol.GitChangeAdded, protocol.GitChangeUntracked:
		return p.Green
	case protocol.GitChangeDeleted:
		return p.Red
	case protocol.GitChangeUnmerged:
		return p.Red
	}
	return p.Amber
}

func counts(change protocol.GitFileChange) string {
	added, removed := 0, 0
	if change.Added != nil {
		added = *change.Added
	}
	if change.Removed != nil {
		removed = *change.Removed
	}
	return fmt.Sprintf("+%d −%d", added, removed)
}

// readingActive reports whether the window is showing the reading column: a
// file, a patch, or the blank page left after its last tab closed.
func (a *App) readingActive() bool {
	return a.readerEmpty || a.previewPath != "" || a.diff != nil || a.diffErr != "" || a.diffPending
}

// closeReading leaves the reading layout for the session column, saving and
// closing every file tab first.
func (a *App) closeReading() {
	a.closeAllReaderTabs()
	a.readerEmpty = false
	a.diffPending = false
	a.diff = nil
	a.diffErr = ""
	a.diffStage = nil
	a.diffNotice = ""
}

// fileSearchRow is the file list's filter, on top of the list itself.
func (a *App) fileSearchRow() {
	p := a.palette
	clear := hexa(0x000000, 0)
	inDrawer := !a.pickSt().open
	wellFill, wellEdge, iconColor := p.Chip, p.Chip, p.Faint
	if inDrawer {
		wellFill, wellEdge, iconColor = p.DrawerWell, p.DrawerWellEdge, p.DrawerFaint
	}
	pad := float32(12)
	if inDrawer {
		pad = 0
	}
	ui.Row().Style(s.Height(36), s.Padding(2, pad), s.Align(s.Center)).Children(func() {
		well := ui.Row().Style(s.Height(32), s.PaddingStart(9), s.PaddingEnd(7), s.Gap(6), s.Radius(rowRadius), s.Background(wellFill), s.BorderWidth(1), s.BorderColor(wellEdge), s.Width(s.Fill), s.Align(s.Center))
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(iconColor))
			}
			ui.TextInput(bindUI(&a.fileQuery)).Placeholder(t("搜索文件", "Search files")).Style(s.FontSize(13), s.Width(s.Fill), s.Background(clear), s.BorderWidth(0), s.BorderColor(clear)).OnChange(func() {
				if project, ok := a.project(a.activeProject); ok {
					a.runFileSearch(project, a.panelsFor(project.ID), a.fileQuery)
				}
			})
			watchUI(func() string { return strings.TrimSpace(a.fileQuery) }, func(q string) {
				if q == "" {
					return
				}
				a.iconButton("x", t("清空搜索", "Clear search"), func() {
					a.fileQuery = ""
					if project, ok := a.project(a.activeProject); ok {
						a.runFileSearch(project, a.panelsFor(project.ID), "")
					}
				})
			})
		})
	})
}

// fileRows is the project's file tree, shared by the dock's face and the
// reader: folders fold to their own level, and the query keeps only the names
// that match. A remote browse transfers one level at a time; the picker and
// the search still match across the whole tree.
func (a *App) fileRows(project projects.Project, data *panelData) {
	watchUI(func() string {
		hits := ""
		if !a.pickSt().open {
			hits = strings.Join(a.fileHits, "\x00")
		}
		return fmt.Sprintf("%p|%t|%t|%t|%d|%s|%s|%d|%d|%s|%s|%v|%t|%v", data, a.pickSt().open, data.loading, data.lazy != nil, data.lazyGeneration, data.root, a.fileQuery, len(data.files), data.fullVersion, hits, data.errorDetail(), a.studioFileViews[project.ID], data.fullBusy, data.fullRetryAt)
	}, func(string) { a.fileRowsView(project, data) })
}

func (a *App) fileRowsView(project projects.Project, data *panelData) {
	p := a.palette
	if a.pickSt().open {
		a.ensureFullFiles(project, data)
		if data.files == nil {
			a.explorerRootLoading()
			return
		}
	}
	if data.loading && !data.loaded {
		a.explorerRootLoading()
		return
	}
	if data.err != "" && len(data.lazy[""]) == 0 && data.files == nil {
		ui.Text(data.errorSummary()).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(3), s.Padding(6)).Tooltip(data.errorDetail())
		ui.Button(t("重试", "Retry")).OnClick(func() { a.refreshRemoteExplorer(project) })
		return
	}
	view := studioFileView{}
	if a.mode() == workspace.Code && !a.pickSt().open {
		view = a.studioFileViews[project.ID]
	}
	query := strings.TrimSpace(a.fileQuery)
	if view.flat && query == "" && data.files == nil {
		// A full list is requested only when the person explicitly chooses flat
		// layout. The ordinary remote tree remains lazy.
		a.ensureFullFiles(project, data)
		if !data.fullBusy && !data.fullRetryAt.IsZero() {
			ui.Text(t("无法读取文件列表", "Unable to read file list")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(8))
			ui.Button(t("重试", "Retry")).OnClick(func() { data.fullRetryAt = time.Time{}; a.ensureFullFiles(project, data) })
		} else {
			a.explorerRootLoading()
		}
		return
	}
	listed := data.files
	if query != "" && !a.pickSt().open {
		listed = a.fileHits
	}
	tree := ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Gap(0))
	if !a.pickSt().open {
		tree.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(m, project, "", false) })
	}
	tree.Children(func() {
		if view.flat {
			paths := studioFilesInScope(listed, view.scope)
			if len(paths) == 0 {
				ui.Text(t("没有匹配文件", "No matching files")).Style(s.FontSize(11), s.TextColor(p.Muted), s.Padding(8))
				return
			}
			selected := bindStringUI(func() string { return a.previewPath })
			// Use the toolkit's virtual list to avoid mounting every repository file.
			listUI(nil, len(paths), func(i int) { a.fileRow(project, paths[i], 0, selected) }).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			return
		}
		if query == "" && !a.pickSt().open && (data.lazy != nil || len(data.files) == 0) {
			a.fileLazyRows(project, data, view.scope, 0)
			return
		}
		a.fileTreeRows(project, studioFilesInScope(listed, view.scope), view.scope, 0)
	})
}

// fileTreeRowIndent is how far one level of the file tree sits from the last.
const fileTreeRowIndent = 12

// fileTreeChevronRoom is the room a folder row spends on its chevron and gap,
// so a file's icon starts under the folder icon above it instead of left of it.
const fileTreeChevronRoom float32 = 16

// fileFolder is one directory row of a tree level: its name, its slash path,
// and, in whole-tree mode, the paths that live below it.
type fileFolder struct {
	name  string
	dir   string
	paths []string
}

// fileTreeRows draws one level of a whole-tree list: its folders, then its
// files. prefix is the folder this level belongs to, slash separated, empty at
// the project root.
func (a *App) fileTreeRows(project projects.Project, paths []string, prefix string, depth int) {
	watchUI(func() string {
		keys := make([]string, 0, len(a.openDirs))
		for dir := range a.openDirs {
			if dir == prefix || prefix == "" || strings.HasPrefix(dir, prefix+"/") {
				keys = append(keys, dir)
			}
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, dir := range keys {
			fmt.Fprintf(&b, "%s=%t;", dir, a.openDirs[dir])
		}
		return fmt.Sprintf("%s|%d|%s|%s|%t|%s", prefix, len(paths), strings.Join(paths, "\x00"), strings.TrimSpace(a.fileQuery), a.pickSt().open, b.String())
	}, func(string) {
		a.fileTreeRowsBody(project, paths, prefix, depth)
	})
}

func (a *App) fileTreeRowsBody(project projects.Project, paths []string, prefix string, depth int) {
	var folders []fileFolder
	index := map[string]int{}
	var files []string
	for _, path := range paths {
		rel := path
		if prefix != "" {
			rel = strings.TrimPrefix(strings.TrimPrefix(path, prefix), "/")
		}
		name, _, nested := strings.Cut(rel, "/")
		if !nested {
			files = append(files, path)
			continue
		}
		dir := name
		if prefix != "" {
			dir = prefix + "/" + name
		}
		if at, ok := index[dir]; ok {
			folders[at].paths = append(folders[at].paths, path)
			continue
		}
		index[dir] = len(folders)
		folders = append(folders, fileFolder{name: name, dir: dir, paths: []string{path}})
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i].name < folders[j].name })
	sort.Strings(files)
	a.fileTreeLevel(project, folders, files, depth, nil)
}

// fileLazyRows draws one transferred level of a remote tree, fetching it on
// first open: the same rows a whole-tree list draws, from one ReadDir answer.
func (a *App) fileLazyRows(project projects.Project, data *panelData, prefix string, depth int) {
	// ListDir replaces the slice as a unit. Only direct child expansion
	// changes should remount this level, not a toggle deeper in the tree.
	type levelKey struct {
		first    *files.Entry
		count    int
		loaded   bool
		expanded string
	}
	watchUI(func() levelKey {
		entries := data.lazy[prefix]
		key := levelKey{count: len(entries), loaded: entries != nil}
		if len(entries) > 0 {
			key.first = &entries[0]
		}
		var opened strings.Builder
		for _, e := range entries {
			if !e.Dir {
				continue
			}
			dir := e.Name
			if prefix != "" {
				dir = prefix + "/" + dir
			}
			if a.openDirs[dir] {
				opened.WriteString(e.Name)
				opened.WriteByte(0)
			}
		}
		key.expanded = opened.String()
		return key
	}, func(levelKey) { a.fileLazyRowsView(project, data, prefix, depth) })
}

func (a *App) fileLazyRowsView(project projects.Project, data *panelData, prefix string, depth int) {
	a.ensureLazyDir(project, data, prefix)
	entries := data.lazy[prefix]
	if entries == nil {
		// An expanded directory shows its own status on its existing row.
		// Only the project root has no parent row available.
		if prefix == "" {
			watchUI(func() *hostFailure { return data.lazyErrors[prefix] }, func(err *hostFailure) {
				if err != nil {
					ui.Row().Style(s.Padding(10), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(t("读取失败", "Read failed")).Style(s.FontSize(metaFont), s.TextColor(a.palette.Muted)).Tooltip(err.diagnostic)
						ui.Button(t("重试", "Retry")).OnClick(func() { a.fetchLazyDir(project, data, prefix) })
					})
				} else {
					a.explorerRootLoading()
				}
			})
		}
		return
	}
	var folders []fileFolder
	var files []string
	for _, entry := range entries {
		dir := entry.Name
		if prefix != "" {
			dir = prefix + "/" + entry.Name
		}
		if entry.Dir {
			folders = append(folders, fileFolder{name: entry.Name, dir: dir})
		} else {
			files = append(files, dir)
		}
	}
	a.fileTreeLevel(project, folders, files, depth, data)
}

// fileTreeLevel draws the rows of one level: folders fold to the level below,
// files open. lazy non-nil means a remote browse, where children come from the
// next transferred level instead of from a whole-tree path list.
func (a *App) fileTreeLevel(project projects.Project, folders []fileFolder, files []string, depth int, lazy *panelData) {
	p := a.palette
	query := strings.TrimSpace(a.fileQuery)
	if a.pickSt().open {
		// The picker browses the whole tree, not the explorer's last query.
		query = ""
	}
	inDrawer := !a.pickSt().open
	hoverFill, faintColor := p.Hover, p.Faint
	if inDrawer {
		hoverFill, faintColor = p.DrawerHover, p.DrawerFaint
	}
	left := float32(6 + fileTreeRowIndent*depth)
	for _, entry := range folders {
		// Folders start folded, as the Swift file panel shows them; a search
		// opens the folder that holds a hit.
		opened := a.openDirs[entry.dir]
		if query != "" {
			opened = true
		}
		row := ui.Row().Key("d:"+entry.dir).Style(s.Height(treeRowHeight), s.PaddingStart(left), s.PaddingEnd(6), s.Gap(6), s.Radius(rowRadius), s.Align(s.Center))
		row.Style(s.Hover(s.Background(hoverFill)))
		row.Children(func() {
			arrow := "chevron-right"
			if opened {
				arrow = "chevron-down"
			}
			if svg := Chrome(arrow); svg != nil {
				ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(faintColor))
			}
			if inDrawer {
				a.studioFileGlyph(entry.name, true, opened, 14)
			} else if svg := FileIcon(entry.name, true, opened, p.Dark); svg != nil {
				ui.Image(svg).Style(s.Width(14), s.Height(14))
			}
			labelColor := p.Ink
			if strings.HasPrefix(entry.name, ".") {
				labelColor = p.Muted
			}
			ui.Text(entry.name).Style(s.FontSize(listItemFont), s.TextColor(labelColor), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
			// A top-level checkout wears its branch; counts are gone entirely,
			// so a checkout whose branch read failed shows air, not a number.
			if depth == 0 {
				if branch := a.panelsFor(project.ID).repoBranches[filepath.Clean(filepath.Join(project.Path, entry.dir))]; branch != "" {
					ui.Text(branch).Style(s.Font(homeMonoFont), s.FontSize(badgeFont), s.TextColor(faintColor), s.MaxWidth(140), s.SingleLine(true), s.Ellipsis("…"))
				}
			}
			if lazy != nil && opened {
				a.explorerFolderLoadStatus(project, lazy, entry.dir, faintColor)
			}
		})
		if !a.pickSt().open {
			row.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(m, project, entry.dir, true) })
		}
		row.OnClick(func() {
			if a.openDirs == nil {
				a.openDirs = map[string]bool{}
			}
			a.openDirs[entry.dir] = !opened
			if lazy != nil {
				if opened {
					lazy.cancelLazyDirs(entry.dir, false)
				} else if lazy.lazyErrors[entry.dir] != nil {
					a.fetchLazyDir(project, lazy, entry.dir)
				} else {
					a.ensureLazyDir(project, lazy, entry.dir)
				}
			}
		})
		if opened {
			if lazy != nil {
				a.fileLazyRows(project, lazy, entry.dir, depth+1)
			} else {
				a.fileTreeRows(project, entry.paths, entry.dir, depth+1)
			}
		}
	}
	// Keep row identities stable between the first click and a double click.
	selected := bindStringUI(func() string { return a.previewPath })
	for _, path := range files {
		a.fileRow(project, path, left, selected)
	}
}

// explorerRootLoading is only used when a first read has no directory row.
func (a *App) explorerRootLoading() {
	ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Gap(6), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
		ui.Spinner().Style(s.FontSize(12), s.TextColor(a.palette.Faint), s.NoShrink(true))
		ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(metaFont), s.TextColor(a.palette.Faint))
	})
}

// Mount only the trailing status; the directory row and its siblings keep
// their height and position while the read is pending.
func (a *App) explorerFolderLoadStatus(project projects.Project, data *panelData, dir string, faint s.Color) {
	type state struct {
		busy bool
		err  *hostFailure
	}
	watchUI(func() state { return state{data.lazyBusy[dir], data.lazyErrors[dir]} }, func(st state) {
		if st.busy {
			label := t("读取中…", "Loading…")
			ui.Spinner().Style(s.FontSize(12), s.TextColor(faint), s.NoShrink(true)).Label(label).Tooltip(label)
		} else if st.err != nil {
			label := t("读取失败，重试", "Read failed, retry")
			btn := ui.ButtonBase().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(a.palette.Hover))).Label(label).Tooltip(label + "\n" + st.err.diagnostic)
			btn.Children(func() { ui.Icon(Chrome("alert")).Style(s.Width(12), s.Height(12), s.TextColor(a.palette.Red)) })
			btn.OnClick(func() { a.fetchLazyDir(project, data, dir) })
		}
	})
}

// explorerFile identifies the source of a drag from the project tree.
type explorerFile struct{ projectID, path string }

// Only an unedited, disposable preview may be replaced by another click.
func (a *App) previewExplorerFile(projectID, path string, pin bool) {
	existing := a.findReaderTab(projectID, path, false)
	var previous *readerTab
	if existing == nil {
		for _, tab := range a.readerTabs {
			if tab.transient && tab.projectID == projectID {
				if a.readerTabDirty(tab) || tab.conflict || tab.saveErr != "" {
					tab.transient = false
					continue
				}
				previous = tab
				break
			}
		}
	}
	a.openPreview(projectID, path)
	if tab := a.readerActive; tab != nil && (existing == nil || pin) {
		tab.transient = !pin
	}
	if previous != nil {
		a.closeReaderTab(previous)
	}
}

func (a *App) fileRow(project projects.Project, path string, left float32, selected *ui.Signal[string]) {
	p := a.palette
	inDrawer := !a.pickSt().open
	row := ui.Row().Key("f:"+path).Style(s.Height(treeRowHeight), s.Padding(0, 6), s.Gap(6), s.Radius(rowRadius), s.Align(s.Center), s.PaddingStart(left+fileTreeChevronRoom))
	if inDrawer {
		row.Style(s.BorderWidth(1), s.BorderColor(s.Transparent), s.Background(func() s.Color {
			if selected.Get() == path {
				return p.SelectedRow
			}
			return s.Color{}
		}), s.Hover(s.Background(p.DrawerHover)))
	} else if a.pickSt().chosen[path] || path == a.previewPath {
		row.Style(s.Background(p.SelectedRow))
	} else {
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	if !a.pickSt().open {
		row.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(m, project, path, false) })
	}
	row.Children(func() {
		if inDrawer {
			a.studioFileGlyph(path, false, false, 14)
		} else if icon := FileIcon(path, false, false, p.Dark); icon != nil {
			ui.Image(icon).Style(s.Width(14), s.Height(14))
		}
		baseName := filepath.Base(path)
		labelColor := p.Ink
		if strings.HasPrefix(baseName, ".") {
			labelColor = p.Muted
		}
		nameTxt := ui.Text(baseName).Style(s.FontSize(listItemFont), s.TextColor(labelColor), s.Grow(1), s.Ellipsis("…"))
		if inDrawer {
			nameTxt.Style(s.FontWeight(func() s.Weight {
				if selected.Get() == path {
					return 500
				}
				return 400
			}))
		}
		if inDrawer && a.mode() == workspace.Code && a.studioFileViews[project.ID].flat {
			dir := filepath.Dir(path)
			if dir != "." {
				ui.Text(dir).Style(s.FontSize(10), s.TextColor(p.Faint), s.MaxWidth(82), s.SingleLine(true), s.Ellipsis("…")).Tooltip(dir)
			}
		}
		if a.fileHitBody[path] {
			if svg := Chrome("search"); svg != nil {
				cFaint := p.Faint
				if inDrawer {
					cFaint = p.DrawerFaint
				}
				ui.Icon(svg).Style(s.Width(9), s.Height(9), s.TextColor(cFaint))
			}
		}
		if a.pickSt().open && a.pickSt().chosen[path] {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Brand))
			}
		}
	})
	pin := false
	if inDrawer {
		row.Drag(explorerFile{project.ID, path})
		row.OnPointer(func(e ui.PointerEvent) {
			if e.Kind == ui.PointerPress && e.Button == 0 {
				pin = e.Clicks == 2
			}
		})
	}
	row.OnClick(func() {
		if st := a.pickSt(); st.open {
			// Picking checks the row; the confirm under the tree sends the set.
			if st.chosen == nil {
				st.chosen = map[string]bool{}
			}
			st.chosen[path] = !st.chosen[path]
			return
		}
		// Opening a content match lands on the line the query is on.
		a.previewFind = ""
		a.previewMatchLine = -1
		if a.fileHitBody[path] {
			a.previewFind = strings.TrimSpace(a.fileQuery)
		}
		a.previewExplorerFile(project.ID, path, pin)
	})
}

// openFileCreate asks for the name of a file or a folder to make in dir.
func (a *App) openFileCreate(dir string, folder bool) {
	st := a.dockSt()
	st.createOpen, st.createDir, st.createIn, st.createName = true, folder, dir, ""
}

// fileCreateDialog asks for that name: the tree makes the entry when it closes.
func (a *App) fileCreateDialog() {
	st := a.dockSt()
	if !st.createOpen {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		st.createOpen = false
		return
	}
	p := a.palette
	title := t("新建文件", "New File")
	where := t("项目根目录下", "in the project root")
	if st.createDir {
		title = t("新建文件夹", "New Folder")
	}
	if st.createIn != "" {
		where = st.createIn + "/"
	}
	modalUI(&st.createOpen, func() {
		draft := bindUI(&st.createName)
		panelForm(360).Children(func() {
			a.desktopDialogHeader(title, t("关闭", "Close"), func() { st.createOpen = false })
			ui.Text(where).Style(s.FontSize(10), s.TextColor(p.Faint), s.Ellipsis("…"))
			panelTextInput(p, draft).Placeholder(t("名称", "Name")).AutoFocus().Style(s.Width(s.Fill))
			panelActions().Children(func() {
				dialogSecondaryButton(p, t("取消", "Cancel")).OnClick(func() {
					st.createOpen = false
				})
				create := dialogPrimaryButton(t("创建", "Create")).Disabled(func() bool { return strings.TrimSpace(draft.Get()) == "" })
				create.OnClick(func() {
					name := strings.TrimSpace(draft.Get())
					if name != "" {
						st.createOpen = false
						a.createEntry(project, st.createIn, name, st.createDir)
					}
				})
			})
		})
	})
}

// createEntry makes an empty file or a folder in the project, then shows it:
// its folder opens in the tree and a new file opens in the reader.
func (a *App) createEntry(project projects.Project, dir, name string, folder bool) {
	if project.Path == "" {
		a.dockFinish(t("新建失败：项目没有目录。", "Could not create it: the project has no folder."), true)
		return
	}
	// A name belongs in the folder it was asked in: it may not walk out of it,
	// and it may not land on an entry already there.
	if strings.Contains(name, "/") || name == "." || name == ".." {
		a.dockFinish(t("新建失败：名字里不能有路径。", "Could not create it: a name cannot hold a path."), true)
		return
	}
	rel := name
	if dir != "" {
		rel = dir + "/" + name
	}
	a.fileOp(project, t("新建失败：", "Could not create it: "), t("已新建 ", "Created ")+rel,
		func(ctx context.Context, svc fileService) error {
			if _, err := svc.Stat(ctx, project.Path, rel); err == nil {
				return errors.New(t("已存在：", "Already there: ") + rel)
			}
			if folder {
				return svc.Mkdir(ctx, project.Path, rel)
			}
			if err := svc.Mkdir(ctx, project.Path, dir); err != nil {
				return err
			}
			return svc.Write(ctx, project.Path, rel, "")
		}, func() {
			if a.openDirs == nil {
				a.openDirs = map[string]bool{}
			}
			if dir != "" {
				a.openDirs[dir] = true
			}
			if !folder {
				a.openPreview(project.ID, rel)
			}
		})
}

// runFileSearch asks the files service for the query's matches: names first,
// then the content of what is left, as the Swift panel searches both.
func (a *App) runFileSearch(project projects.Project, data *panelData, query string) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		a.fileHits, a.fileHitBody = nil, nil
		return
	}
	a.fileHitsID++
	generation := a.fileHitsID
	// A remote server searches its own disk: shipping the window's path list
	// up would transfer the whole tree the lazy explorer never fetched.
	var paths []string
	if project.Remote == "" {
		paths = make([]string, len(data.files))
		copy(paths, data.files)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if project.Remote != "" {
			if _, err := a.ensureRemoteBackend(project.Remote); err != nil {
				return
			}
		}
		matches, err := a.filesFor(project.ID).Search(ctx, project.Path, trimmed, paths)
		a.post(func() {
			if generation != a.fileHitsID {
				return
			}
			if err != nil {
				return
			}
			body := make(map[string]bool, len(matches.Content))
			for _, path := range matches.Content {
				body[path] = true
			}
			hits := make([]string, 0, len(matches.Name)+len(matches.Content))
			hits = append(hits, matches.Name...)
			hits = append(hits, matches.Content...)
			a.fileHitBody = body
			a.fileHits = hits
		})
	}()
}
