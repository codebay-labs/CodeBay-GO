package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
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

	// agentSplit is the worktree pane's height above the session's Git pane in
	// Agent mode; codeSplit the references pane's height above the working
	// tree's grouped changes in Code mode, codeGitOpen the expanded groups.
	agentSplit  float32
	codeSplit   float32
	codeGitOpen map[string]bool

	// headClose is consumed by the first header row of the frame: the close
	// button rides that row, never the panes below it.
	headClose bool

	// hist* is the file history the dock shows while a patch is in front.
	histPath    string
	histQuery   string
	histCommits []gitlog.Commit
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
	writer  *gitwrite.Writer
	project projects.Project
	done    string
	failure string
	after   func()
}

// dockSt returns the dock state, creating it on first use.
func (a *App) dockSt() *dockUI {
	if st, ok := a.dockState.(*dockUI); ok {
		return st
	}
	st := &dockUI{branches: map[string]*branchPanel{}, worktreeTreeOpen: true,
		agentSplit: 220, codeSplit: 240, codeGitOpen: map[string]bool{}}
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

func (a *App) dockSplit(c *ui.Context, workspace func()) {
	a.restoreDockWidth()
	if splitTab := a.activeSplitDiffTab(); splitTab != nil {
		if splitTab.agentSplitDiffWidth <= 0 {
			splitTab.agentSplitDiffWidth = 440
		}
		splitTab.agentSplitDiffWidth = float32(settingsClamp(float64(splitTab.agentSplitDiffWidth), 300, 720))
		ui.Row(c).Direction(ui.RightToLeft).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
			ui.Split(c, &splitTab.agentSplitDiffWidth, func() {
				a.dockBody(c)
			}, workspace).Grow(1).MinWidth(0)
		})
		return
	}
	a.dockWidth = dockWidthClamp(a.resolvedDockWidth())
	// The direction goes on the row the split is built in, before the split builds
	// itself: the split reads it as it goes, and the dock, its first pane, lands
	// on the right. The split fills the row: with no width of its own it would
	// size to its content and leave the card's right hand empty.
	ui.Row(c).Direction(ui.RightToLeft).Grow(1).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		ui.Split(c, &a.dockWidth, func() {
			a.dockBody(c)
		}, workspace).Grow(1).MinWidth(0)
	})
	a.saveSettledDockWidth(c)
}

// saveSettledDockWidth stores the dock's width once a drag has stopped moving
// it: the split writes every step of the drag into the width, and one write of
// the settings per drag is enough.
func (a *App) saveSettledDockWidth(c *ui.Context) {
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
		c.After(dockSaveDelay)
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
func (a *App) dockBody(c *ui.Context) {
	p := a.palette
	a.restoreDockWidth()
	if a.mode() == workspace.Channels {
		// Channels owns its horizontal padding so dividers can span edge to
		// edge and the scroll bar can sit at the dock edge.
		ui.Column(c).Direction(ui.LeftToRight).Fill().
			Padding(0, 0, 10, 0).Gap(0).Children(func() {
			a.channelsDock(c)
		})
		return
	}
	ui.Column(c).Direction(ui.LeftToRight).Fill().
		Padding(0, 10, 10, 10).Gap(8).Children(func() {
		project, ok := a.project(a.activeProject)
		if !ok {
			ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, t("先添加一个项目。", "Add a project first.")).FontSize(12).TextColor(p.Muted).Grow(1)
				a.dockCloseButton(c)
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
			a.commitBranchFace(c, a.commitActive)
		case "branch":
			a.branchLogFace(c, a.branchActive)
		case "diff":
			a.fileHistoryFace(c, project)
		case "reader":
			a.codeStack(c, data)
		case "run":
			if tab != nil && tab.Term() != nil {
				ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
					a.shellFace(c, project)
				})
			} else if tab != nil && tab.IsAgent() {
				a.agentInspectorSwitcher(c, tab)
				switch agentInspectorKind(tab) {
				case agentInspectorDiff:
					a.agentSplitDiffFace(c, tab)
				case agentInspectorFile:
					a.agentInspectorFileFace(c, tab, false)
				default:
					a.agentStack(c, project, data, tab)
				}
			} else {
				a.agentStack(c, project, data, tab)
			}
		default:
			switch a.mode() {
			case workspace.Code:
				a.codeStack(c, data)
			case workspace.Git:
				ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
					a.codeGitFace(c, data)
				})
			default:
				a.agentStack(c, project, data, tab)
			}
		}
	})
}

// agentStack is the session tab's dock: worktrees above, the session's own
// changes below, with a draggable line between them.
func (a *App) agentStack(c *ui.Context, project projects.Project, data *panelData, tab *Tab) {
	st := a.dockSt()
	ui.SplitVertical(c, &st.agentSplit, func() {
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
			a.worktreesFace(c, project, data)
		})
	}, func() {
		a.agentGitFace(c, tab, project, data)
	}).Grow(1).MinHeight(0)
}

// codeStack is the file tab's dock: references above, the working tree's
// changes grouped per repository below, with a draggable line between them.
func (a *App) codeStack(c *ui.Context, data *panelData) {
	st := a.dockSt()
	ui.SplitVertical(c, &st.codeSplit, func() {
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
			a.referencesFace(c)
		})
	}, func() {
		a.codeGitFace(c, data)
	}).Grow(1).MinHeight(0)
}

// fileHistoryFace is the dock while a patch is in front: the commits that
// touched that file, newest first. A row opens the commit's own patch for the
// file -- the same click the workbench's commit file list uses.
func (a *App) fileHistoryFace(c *ui.Context, project projects.Project) {
	p := a.palette
	st := a.dockSt()
	path := strings.TrimPrefix(a.diffActive.change.Path, "file://")
	if path != st.histPath || (len(st.histCommits) == 0 && st.histErr == "" && !st.histBusy) {
		a.loadFileHistory(project, path)
	}
	a.dockHeader(c, t("文件历史", "File history"), filepath.Base(path))
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
		ui.SearchField(c, &st.histQuery).Label(t("搜索提交", "Search commits")).
			Placeholder(t("标题或内容…", "Subject or body…"))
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
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(8)
		case st.histErr != "":
			ui.Text(c, st.histErr).FontSize(11).TextColor(p.Red).MaxLines(3).Padding(8)
		case len(st.histCommits) == 0:
			ui.Text(c, t("这个文件还没有提交记录。", "No commits touch this file yet.")).
				FontSize(11).TextColor(p.Faint).Padding(8)
		case len(commits) == 0:
			ui.Text(c, t("没有匹配的提交。", "No matching commits.")).
				FontSize(11).TextColor(p.Faint).Padding(8)
		default:
			ui.Scroll(c).Grow(1).Gap(1).Children(func() {
				for _, commit := range commits {
					row := ui.Row(c).FillWidth().Height(30).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
					if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						short := commit.Hash
						if len(short) > 7 {
							short = short[:7]
						}
						ui.Text(c, short).FontSize(10).TextColor(p.Faint).Width(52)
						ui.Text(c, commit.Subject).FontSize(11).TextColor(p.Ink).
							Grow(1).MaxLines(1).Ellipsis("…")
						ui.Text(c, commit.AuthoredAt.Format("01-02 15:04")).FontSize(9.5).TextColor(p.Faint)
					})
					if row.Clicked() {
						a.openCommitDiff(project, commit.Hash, path)
					}
				}
			})
		}
	})
}

// loadFileHistory reads one file's log into the dock, off the main thread.
func (a *App) loadFileHistory(project projects.Project, path string) {
	st := a.dockSt()
	st.histPath, st.histCommits, st.histErr, st.histBusy = path, nil, "", true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		reader, err := a.gitLog()
		if err != nil {
			a.post(func() { st.histBusy = false; st.histErr = err.Error() })
			return
		}
		abs := path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(project.Path, abs)
		}
		root := project.Path
		if git, e := a.gitReader(); e == nil {
			if r, e := git.RepositoryRoot(ctx, filepath.Dir(abs)); e == nil {
				root = r
			}
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			rel = path
		}
		commits, err := reader.FileHistory(ctx, root, filepath.ToSlash(rel), 100)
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
func (a *App) agentGitFace(c *ui.Context, tab *Tab, project projects.Project, data *panelData) {
	p := a.palette
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
		if tab == nil || len(tab.agentChanges) == 0 {
			a.dockHeader(c, t("Git", "Git"), data.branch)
			ui.Text(c, t("本轮会话还没有改动。", "No changes from this session yet.")).
				FontSize(11).TextColor(p.Faint).Padding(8)
			return
		}
		a.dockHeader(c, t("Git", "Git"), fmt.Sprintf(t("本轮 %d 个文件", "%d files this turn"), len(tab.agentChanges)))
		ui.Scroll(c).Grow(1).Gap(1).Children(func() {
			for _, f := range tab.agentChanges {
				row := ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
				hovered := row.Hovered()
				if hovered {
					row.Background(p.Hover)
				}
				splitClicked := false
				row.Children(func() {
					ui.Text(c, filepath.Base(f.Path)).FontSize(11).TextColor(p.Ink).
						Grow(1).MaxLines(1).Ellipsis("…").Tooltip(f.Path)
					ui.Text(c, fmt.Sprintf("+%d", f.Added)).FontSize(9.5).TextColor(p.Green)
					ui.Text(c, fmt.Sprintf("−%d", f.Removed)).FontSize(9.5).TextColor(p.Red)
					if hovered && tab.IsAgent() {
						sp := ui.ButtonBase(c).Width(18).Height(18).Radius(4).
							Label(t("分屏审阅", "Split diff")).Tooltip(t("在对话右侧分屏查看 Diff", "Open side-by-side next to chat"))
						if sp.Hovered() {
							sp.Background(p.ChipHover)
						}
						sp.Children(func() {
							if svg := Chrome("columns"); svg != nil {
								ui.Icon(c, svg).Size(11, 11).TextColor(p.Muted)
							}
						})
						if sp.Clicked() {
							splitClicked = true
							a.agentOpenSplitDiff(tab, f.Path, f.Area)
						}
					}
				})
				if !splitClicked && row.Clicked() {
					a.agentOpenChange(tab, f.Path, f.Area)
				}
			}
		})
	})
}

// codeGitFace is the dock's lower pane in Code mode: the working tree of every
// repository under the project, one collapsed group per checkout, each file
// opening the middle diff tab.
func (a *App) codeGitFace(c *ui.Context, data *panelData) {
	p := a.palette
	st := a.dockSt()
	a.ensureWorkbench()
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
		a.dockHeader(c, t("Git", "Git"), data.branch)
		wb := a.workbench
		if wb == nil || wb.loading {
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(8)
			return
		}
		if len(wb.repos) == 0 {
			ui.Text(c, t("这个范围内没有 Git 仓库。", "No Git repositories in this scope.")).
				FontSize(11).TextColor(p.Faint).Padding(8)
			return
		}
		ui.Scroll(c).Grow(1).Gap(2).Children(func() {
			for _, repo := range wb.repos {
				key := filepath.Clean(repo.project.Path)
				open := st.codeGitOpen[key]
				header := ui.Row(c).FillWidth().Height(treeRowHeight).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
				if header.Hovered() {
					header.Background(p.Hover)
				}
				header.Children(func() {
					chevron := "chevron-right"
					if open {
						chevron = "chevron-down"
					}
					if svg := Chrome(chevron); svg != nil {
						ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
					}
					ui.Text(c, repo.displayName()).FontSize(listItemFont).FontWeight(600).TextColor(p.Ink).
						Grow(1).MaxLines(1).Ellipsis("…")
					if repo.branch != "" {
						ui.Text(c, "⎇ "+repo.branch).FontSize(badgeFont).MaxWidthPercent(46).Ellipsis("…").Tooltip(repo.branch).TextColor(p.Faint).MaxLines(1)
					}
					ui.Text(c, fmt.Sprintf("%d", len(repo.changes))).FontSize(badgeFont).TextColor(p.Faint)
				})
				if header.Clicked() {
					st.codeGitOpen[key] = !open
				}
				if !open {
					continue
				}
				switch {
				case repo.loading:
					ui.Text(c, t("读取中…", "Loading…")).FontSize(metaFont).TextColor(p.Faint).Padding(0, 8)
				case repo.err != "":
					ui.Text(c, repo.err).FontSize(metaFont).TextColor(p.Red).Padding(0, 8).MaxLines(3)
				case len(repo.changes) == 0:
					ui.Text(c, t("工作区干净。", "Working tree clean.")).FontSize(metaFont).TextColor(p.Faint).Padding(0, 8)
				default:
					for _, area := range gitAreaOrder {
						changes := changesInArea(repo.changes, area)
						if len(changes) == 0 {
							continue
						}
						ui.Text(c, gitAreaTitle(area)).FontSize(badgeFont).LetterSpacing(0.3).
							TextColor(p.Muted).Padding(2, 8, 0, 8)
						for _, change := range changes {
							// Read-only here: no index checkbox, no staging --
							// the row's one job is opening the middle patch.
							row := ui.Row(c).FillWidth().Height(treeRowHeight).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
							if row.Hovered() {
								row.Background(p.Hover)
							}
							row.Children(func() {
								ui.Text(c, markOf(change)).FontSize(badgeFont).Bold().TextColor(colorOf(p, change)).Width(11).TextAlign(ui.Center)
								ui.Text(c, filepath.Base(change.Path)).FontSize(listItemFont).TextColor(p.Ink).
									Grow(1).MaxLines(1).Ellipsis("…").Tooltip(change.Path)
								if change.Added != nil || change.Removed != nil {
									ui.Text(c, counts(change)).FontSize(badgeFont).TextColor(p.Faint)
								}
							})
							if row.Clicked() {
								a.jumpToMode(workspace.Git, t("返回 Code", "Back to Code"))
								a.openDiff(repo.project, change)
							}
						}
					}
				}
			}
		})
	})
}

// referencesFace is the dock's reference list while coding: the places the
// active name is used, found by the language server, clickable to open.
func (a *App) referencesFace(c *ui.Context) {
	p := a.palette
	detail := ""
	if a.usagesName != "" {
		detail = a.usagesName
	}
	a.dockHeader(c, t("引用", "References"), detail)
	ui.Scroll(c).Grow(1).Gap(1).Children(func() {
		switch {
		case a.usagesError != "":
			ui.Text(c, a.usagesError).FontSize(metaFont).TextColor(p.Red).MaxLines(4)
		case len(a.usages) == 0:
			a.dockEmpty(c, t("还没有查询引用。", "No references yet."),
				t("把光标放在名字上，按 Alt+F7。", "Put the caret on a name, then press Alt+F7."))
		default:
			for _, usage := range a.usages {
				row := ui.Row(c).Height(dockRowHeight-4).Padding(0, 6).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
				if row.Hovered() {
					row.Background(p.Hover)
				}
				row.Children(func() {
					ui.Text(c, filepath.Base(usage.Path)).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
					ui.Text(c, fmt.Sprintf("%d", usage.Line)).Font(homeMonoFont).FontSize(metaFont).TextColor(p.Faint)
				})
				if row.Clicked() {
					a.openUsage(usage)
				}
			}
		}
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
func (a *App) dockDialogs(c *ui.Context) {
	a.confirmDialog(c)
	a.newWorktreeDialog(c)
	a.newBranchDialog(c)
	a.renameBranchDialog(c)
	a.branchesDialog(c)
	a.fileCreateDialog(c)
	a.fileOpDialog(c)
}

// confirmDialog is the reusable second stage of every destructive action: what
// the plan found, then one button that spends it.
func (a *App) confirmDialog(c *ui.Context) {
	st := a.dockSt()
	confirm := &st.confirm
	if !confirm.open {
		return
	}
	p := a.palette
	ui.Modal(c, &confirm.open, func() {
		ui.Column(c).Width(400).Gap(10).Children(func() {
			ui.Text(c, confirm.title).FontSize(15).Bold().TextColor(p.Ink)
			ui.Column(c).Gap(2).Children(func() {
				for _, line := range confirm.details {
					ui.Text(c, line).FontSize(11).TextColor(p.Muted).MaxLines(2)
				}
			})
			if confirm.warning != "" {
				ui.Text(c, confirm.warning).FontSize(11).TextColor(p.Amber).MaxLines(3)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					confirm.open = false
				}
				action := confirm.action
				if action == "" {
					action = t("确认", "Confirm")
				}
				if ui.Button(c, action).Background(p.Red).TextColor(hex(0xFFFFFF)).Clicked() {
					a.applyDockConfirm()
				}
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
	run func(context.Context, *gitwrite.Writer) error, after func()) {
	if !a.dockBegin(t("正在执行…", "Working…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			err = run(ctx, writer)
		}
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
	if confirm.writer == nil || confirm.token == "" || !a.dockBegin(t("正在执行…", "Working…")) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		result, err := confirm.writer.Apply(ctx, confirm.token)
		if err != nil {
			a.post(func() {
				a.dockFinish(confirm.failure+t("：", ": ")+dockPlanError(err), true)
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
	case errors.Is(err, gitwrite.ErrTokenExpired):
		return t("确认已过期，请重新发起。", "The confirmation expired; start the action again.")
	case errors.Is(err, gitwrite.ErrTokenUnknown):
		return t("确认已失效，请重新发起。", "The confirmation is no longer valid; start the action again.")
	}
	return err.Error()
}

// refreshDock re-reads the git facts and drops the branch cache after a write.
func (a *App) refreshDock(project projects.Project) {
	root := a.branchRepoRoot(project)
	a.refreshPanels(project)
	if st, ok := a.dockState.(*dockUI); ok {
		delete(st.branches, project.ID)
		if root != "" {
			delete(st.branches, branchCacheKey(project.ID, root))
		}
	}
}

// dockStatusLine is the dock's last word: a failure in red, a result faint.
func (a *App) dockStatusLine(c *ui.Context) {
	st := a.dockSt()
	if st.status == "" {
		return
	}
	color := a.palette.Muted
	if st.failed {
		color = a.palette.Red
	}
	ui.Text(c, st.status).FontSize(10).TextColor(color).MaxLines(2).Ellipsis("…")
}

func (a *App) dockHeader(c *ui.Context, title, detail string) {
	p := a.palette
	ui.Row(c).Height(dockRowHeight).AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Text(c, title).FontSize(sectionTitleFont).FontWeight(600).TextColor(p.Ink).Grow(1)
		if detail != "" {
			ui.Text(c, detail).FontSize(metaFont).TextColor(p.Faint).Ellipsis("…")
		}
		if st := a.dockSt(); st.headClose {
			st.headClose = false
			a.dockCloseButton(c)
		}
	})
}

// dockCloseButton collapses the dock; it rides the first header row.
func (a *App) dockCloseButton(c *ui.Context) {
	a.iconButton(c, "x", t("收起右栏", "Collapse the dock"), func() { a.dockCollapsed = true }).MinWidth(0)
}

// gitAreaOrder is the order a list draws: conflicts first, untracked last.
var gitAreaOrder = []gitread.Area{gitread.Conflicted, gitread.Staged, gitread.Unstaged, gitread.UntrackedArea}

// changesInArea keeps git's own order inside one section.
func changesInArea(changes []gitread.FileChange, area gitread.Area) []gitread.FileChange {
	var rows []gitread.FileChange
	for _, change := range changes {
		if change.Area == area {
			rows = append(rows, change)
		}
	}
	return rows
}

func gitAreaTitle(area gitread.Area) string {
	switch area {
	case gitread.Conflicted:
		return t("冲突", "Conflicts")
	case gitread.Staged:
		return t("已暂存", "Staged")
	case gitread.Unstaged:
		return t("变更", "Changes")
	case gitread.UntrackedArea:
		return t("未跟踪", "Untracked")
	}
	return ""
}

func (a *App) shellFace(c *ui.Context, project projects.Project) {
	p := a.palette
	a.dockHeader(c, "shell", "")
	ui.Text(c, shorten(project.Path)).FontSize(10).TextColor(p.Faint).Padding(2)
	if ui.Button(c, t("在这个目录打开 shell", "Open a Shell in This Directory")).Clicked() {
		a.openShell(project.Path)
	}
	ui.Text(c, t("shell 会在中间列开一个新标签。", "The shell opens as a new tab in the middle column.")).FontSize(10).TextColor(p.Faint).Padding(2)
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

func markOf(change gitread.FileChange) string {
	switch change.Kind {
	case gitread.Added:
		return "A"
	case gitread.Deleted:
		return "D"
	case gitread.Renamed:
		return "R"
	case gitread.Untracked:
		return "?"
	case gitread.Unmerged:
		return "!"
	}
	return "M"
}

func colorOf(p Palette, change gitread.FileChange) ui.Color {
	switch change.Kind {
	case gitread.Added, gitread.Untracked:
		return p.Green
	case gitread.Deleted:
		return p.Red
	case gitread.Unmerged:
		return p.Red
	}
	return p.Amber
}

func counts(change gitread.FileChange) string {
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
func (a *App) fileSearchRow(c *ui.Context) {
	p := a.palette
	clear := hexa(0x000000, 0)
	inDrawer := !a.pickSt().open
	wellFill, wellEdge, iconColor := p.Chip, p.Chip, p.Faint
	if inDrawer {
		wellFill, wellEdge, iconColor = p.DrawerWell, p.DrawerWellEdge, p.DrawerFaint
	}
	ui.Row(c).Height(36).Padding(2, 12).AlignItems(ui.Center).Children(func() {
		well := ui.Row(c).Height(30).PaddingStart(9).PaddingEnd(7).Gap(6).
			Radius(rowRadius).Background(wellFill).Border(1, wellEdge).FillWidth().AlignItems(ui.Center)
		well.Children(func() {
			if svg := Chrome("search"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(iconColor)
			}
			if ui.TextInput(c, &a.fileQuery).Placeholder(t("搜索文件", "Search files")).FontSize(12).
				FillWidth().Background(clear).Border(0, clear).Changed() {
				if project, ok := a.project(a.activeProject); ok {
					a.runFileSearch(project, a.panelsFor(project.ID), a.fileQuery)
				}
			}
			if strings.TrimSpace(a.fileQuery) != "" {
				a.iconButton(c, "x", t("清空搜索", "Clear search"), func() {
					a.fileQuery = ""
					if project, ok := a.project(a.activeProject); ok {
						a.runFileSearch(project, a.panelsFor(project.ID), "")
					}
				})
			}
		})
	})
}

// fileRows is the project's file tree, shared by the dock's face and the
// reader: folders fold to their own level, and the query keeps only the names
// that match. A remote browse transfers one level at a time; the picker and
// the search still match across the whole tree.
func (a *App) fileRows(c *ui.Context, project projects.Project, data *panelData) {
	p := a.palette
	if a.pickSt().open {
		a.ensureFullFiles(project, data)
		if data.files == nil {
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
	}
	if data.loading && !data.loaded {
		ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(6)
		return
	}
	listed := data.files
	if strings.TrimSpace(a.fileQuery) != "" && !a.pickSt().open {
		listed = a.fileHits
	}
	tree := ui.Column(c).Grow(1).FillWidth().Gap(0)
	if !a.pickSt().open {
		tree.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(c, m, project, "", false) })
	}
	tree.Children(func() {
		if project.Remote != "" && strings.TrimSpace(a.fileQuery) == "" && !a.pickSt().open {
			a.fileLazyRows(c, project, data, "", 0)
			return
		}
		a.fileTreeRows(c, project, listed, "", 0)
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
func (a *App) fileTreeRows(c *ui.Context, project projects.Project, paths []string, prefix string, depth int) {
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
	a.fileTreeLevel(c, project, folders, files, depth, nil)
}

// fileLazyRows draws one transferred level of a remote tree, fetching it on
// first open: the same rows a whole-tree list draws, from one ReadDir answer.
func (a *App) fileLazyRows(c *ui.Context, project projects.Project, data *panelData, prefix string, depth int) {
	a.ensureLazyDir(project, data, prefix)
	entries := data.lazy[prefix]
	if entries == nil {
		ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(a.palette.Faint).Padding(6)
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
	a.fileTreeLevel(c, project, folders, files, depth, data)
}

// fileTreeLevel draws the rows of one level: folders fold to the level below,
// files open. lazy non-nil means a remote browse, where children come from the
// next transferred level instead of from a whole-tree path list.
func (a *App) fileTreeLevel(c *ui.Context, project projects.Project, folders []fileFolder, files []string, depth int, lazy *panelData) {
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
		row := ui.Row(c).Key("d:" + entry.dir).Height(treeRowHeight).
			PaddingStart(left).PaddingEnd(6).Gap(6).Radius(rowRadius).AlignItems(ui.Center)
		if row.Hovered() {
			row.Background(hoverFill)
		}
		row.Children(func() {
			arrow := "chevron-right"
			if opened {
				arrow = "chevron-down"
			}
			if svg := Chrome(arrow); svg != nil {
				ui.Icon(c, svg).Size(10, 10).TextColor(faintColor)
			}
			if svg := FileIcon(entry.name, true, opened, p.Dark); svg != nil {
				ui.Image(c, svg).Size(14, 14)
			}
			ui.Text(c, entry.name).FontSize(listItemFont).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			// A top-level checkout wears its branch; counts are gone entirely,
			// so a checkout whose branch read failed shows air, not a number.
			if depth == 0 {
				if branch := a.panelsFor(project.ID).repoBranches[filepath.Clean(filepath.Join(project.Path, entry.dir))]; branch != "" {
					ui.Text(c, branch).Font(homeMonoFont).FontSize(badgeFont).TextColor(faintColor).MaxWidth(140).SingleLine().Ellipsis("…")
				}
			}
		})
		if !a.pickSt().open {
			row.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(c, m, project, entry.dir, true) })
		}
		if row.Clicked() {
			if a.openDirs == nil {
				a.openDirs = map[string]bool{}
			}
			a.openDirs[entry.dir] = !opened
			if lazy != nil && !opened {
				a.ensureLazyDir(project, lazy, entry.dir)
			}
		}
		if opened {
			if lazy != nil {
				a.fileLazyRows(c, project, lazy, entry.dir, depth+1)
			} else {
				a.fileTreeRows(c, project, entry.paths, entry.dir, depth+1)
			}
		}
	}
	for _, path := range files {
		a.fileRow(c, project, path, left)
	}
}

// fileRow is one file: its icon and its name, indented to its folder.
func (a *App) fileRow(c *ui.Context, project projects.Project, path string, left float32) {
	p := a.palette
	inDrawer := !a.pickSt().open
	row := ui.Row(c).Key("f:"+path).Height(treeRowHeight).Padding(0, 6).Gap(6).
		Radius(rowRadius).AlignItems(ui.Center).PaddingStart(left + fileTreeChevronRoom)
	selected := false
	switch {
	case a.pickSt().open && a.pickSt().chosen[path]:
		row.Background(p.SelectedRow)
	case inDrawer && path == a.previewPath:
		selected = true
		row.Background(p.DrawerSelected).Border(1, p.DrawerSelectedEdge).
			Shadow(0, 1, 3, 0, p.DrawerSelectedShadow)
	case !inDrawer && path == a.previewPath:
		row.Background(p.SelectedRow)
	case row.Hovered():
		if inDrawer {
			row.Background(p.DrawerHover).Border(1, hexa(0x000000, 0))
		} else {
			row.Background(p.Hover)
		}
	default:
		if inDrawer {
			row.Border(1, hexa(0x000000, 0))
		}
	}
	if !a.pickSt().open {
		row.ContextMenu(func(m *ui.Menu) { a.fileTreeMenu(c, m, project, path, false) })
	}
	row.Children(func() {
		if icon := FileIcon(path, false, false, p.Dark); icon != nil {
			ui.Image(c, icon).Size(14, 14)
		}
		nameTxt := ui.Text(c, filepath.Base(path)).FontSize(listItemFont).TextColor(p.Ink).Grow(1).Ellipsis("…")
		if selected {
			nameTxt.FontWeight(500)
		}
		if a.fileHitBody[path] {
			if svg := Chrome("search"); svg != nil {
				cFaint := p.Faint
				if inDrawer {
					cFaint = p.DrawerFaint
				}
				ui.Icon(c, svg).Size(9, 9).TextColor(cFaint)
			}
		}
		if a.pickSt().open && a.pickSt().chosen[path] {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(c, svg).Size(12, 12).TextColor(p.Brand)
			}
		}
	})
	if row.Clicked() {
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
		a.openPreview(project.ID, path)
	}
}

// openFileCreate asks for the name of a file or a folder to make in dir.
func (a *App) openFileCreate(dir string, folder bool) {
	st := a.dockSt()
	st.createOpen, st.createDir, st.createIn, st.createName = true, folder, dir, ""
}

// fileCreateDialog asks for that name: the tree makes the entry when it closes.
func (a *App) fileCreateDialog(c *ui.Context) {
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
	ui.Modal(c, &st.createOpen, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, where).FontSize(10).TextColor(p.Faint).Ellipsis("…")
			ui.TextInput(c, &st.createName).AutoFocus().Placeholder(t("名称", "Name")).FillWidth()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					st.createOpen = false
				}
				name := strings.TrimSpace(st.createName)
				create := ui.PrimaryButton(c, t("创建", "Create")).Disabled(name == "")
				if create.Clicked() && name != "" {
					st.createOpen = false
					a.createEntry(project, st.createIn, name, st.createDir)
				}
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
