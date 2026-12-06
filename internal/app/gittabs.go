package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// commitTab is one commit in the global strip: its facts, its files and the
// branches that contain it, kept so the cross and ⌘W close it like any tab.
type commitTab struct {
	id        string
	projectID string
	project   projects.Project
	hash      string
	title     string

	meta     *gitlog.Commit
	files    []gitread.CommitFile
	branches []string
	loading  bool
	err      string
}

// branchTab is one branch in the global strip: its facts and its commit log.
type branchTab struct {
	id        string
	projectID string
	project   projects.Project
	name      string
	branch    gitread.Branch

	commits []gitlog.Commit
	loading bool
	err     string
}

func (a *App) commitTabFor(project projects.Project, hash string) *commitTab {
	for _, t := range a.commitTabs {
		if t.projectID == project.ID && t.hash == hash {
			return t
		}
	}
	a.commitSeq++
	t := &commitTab{
		id:        fmt.Sprintf("commit-%d", a.commitSeq),
		projectID: project.ID,
		project:   project,
		hash:      hash,
		title:     wbShortHash(hash),
	}
	a.commitTabs = append(a.commitTabs, t)
	return t
}

// openCommitTab puts one commit in front, reading its facts once.
func (a *App) openCommitTab(project projects.Project, hash string) {
	t := a.commitTabFor(project, hash)
	a.commitActive = t
	a.front = "commit"
	if t.meta == nil && !t.loading && t.err == "" {
		a.loadCommitTab(t)
	}
}

func (a *App) activateCommitTab(t *commitTab) {
	a.commitActive = t
	a.front = "commit"
}

func (a *App) closeCommitTab(t *commitTab) {
	if t == nil {
		return
	}
	for i, cand := range a.commitTabs {
		if cand == t {
			a.commitTabs = append(a.commitTabs[:i], a.commitTabs[i+1:]...)
			break
		}
	}
	if a.commitActive != t {
		return
	}
	a.commitActive = nil
	if a.front == "commit" {
		a.front = ""
	}
	if len(a.commitTabs) > 0 {
		a.activateCommitTab(a.commitTabs[len(a.commitTabs)-1])
	}
}

// loadCommitTab reads the commit's own record, its files and its branch
// relation off the main thread, into the tab itself.
func (a *App) loadCommitTab(t *commitTab) {
	t.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var meta *gitlog.Commit
		var files []gitread.CommitFile
		var branches []string
		var errs []string
		if log, err := a.gitLog(); err != nil {
			errs = append(errs, err.Error())
		} else if page, err := log.Log(ctx, t.project.Path, gitlog.Options{Revision: t.hash, Limit: 1}); err != nil {
			errs = append(errs, err.Error())
		} else if len(page.Commits) > 0 {
			meta = &page.Commits[0]
		}
		if git, err := a.gitReader(); err != nil {
			errs = append(errs, err.Error())
		} else {
			if fs, err := git.CommitFiles(ctx, t.project.Path, t.hash); err != nil {
				errs = append(errs, err.Error())
			} else {
				files = fs
			}
			if bs, err := git.BranchesContaining(ctx, t.project.Path, t.hash); err != nil {
				errs = append(errs, err.Error())
			} else {
				branches = bs
			}
		}
		a.post(func() {
			t.loading = false
			t.err = strings.Join(errs, "; ")
			t.meta, t.files, t.branches = meta, files, branches
			if meta != nil {
				t.title = meta.Subject
			}
		})
	}()
}

func (a *App) branchTabFor(project projects.Project, branch gitread.Branch) *branchTab {
	for _, t := range a.branchTabs {
		if t.projectID == project.ID && t.name == branch.Name {
			return t
		}
	}
	a.branchSeq++
	t := &branchTab{
		id:        fmt.Sprintf("branch-%d", a.branchSeq),
		projectID: project.ID,
		project:   project,
		name:      branch.Name,
		branch:    branch,
	}
	a.branchTabs = append(a.branchTabs, t)
	return t
}

// openBranchTab puts one branch in front, reading its log once.
func (a *App) openBranchTab(project projects.Project, branch gitread.Branch) {
	t := a.branchTabFor(project, branch)
	a.branchActive = t
	a.front = "branch"
	if len(t.commits) == 0 && !t.loading && t.err == "" {
		a.loadBranchTab(t)
	}
}

func (a *App) activateBranchTab(t *branchTab) {
	a.branchActive = t
	a.front = "branch"
}

func (a *App) closeBranchTab(t *branchTab) {
	if t == nil {
		return
	}
	for i, cand := range a.branchTabs {
		if cand == t {
			a.branchTabs = append(a.branchTabs[:i], a.branchTabs[i+1:]...)
			break
		}
	}
	if a.branchActive != t {
		return
	}
	a.branchActive = nil
	if a.front == "branch" {
		a.front = ""
	}
	if len(a.branchTabs) > 0 {
		a.activateBranchTab(a.branchTabs[len(a.branchTabs)-1])
	}
}

func (a *App) loadBranchTab(t *branchTab) {
	t.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var commits []gitlog.Commit
		var errText string
		if log, err := a.gitLog(); err != nil {
			errText = err.Error()
		} else if page, err := log.Log(ctx, t.project.Path, gitlog.Options{Revision: t.name, Limit: 100}); err != nil {
			errText = err.Error()
		} else {
			commits = page.Commits
		}
		a.post(func() {
			t.loading = false
			t.err = errText
			t.commits = commits
		})
	}()
}

// OpenCommitForRender opens the newest commit as a tab, for the renderer.
func (a *App) OpenCommitForRender() {
	p, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	log, err := a.gitLog()
	if err != nil {
		return
	}
	page, err := log.Log(context.Background(), p.Path, gitlog.Options{Limit: 1})
	if err != nil || len(page.Commits) == 0 {
		return
	}
	a.openCommitTab(p, page.Commits[0].Hash)
}

// OpenBranchForRender opens one branch as a tab, for the renderer.
func (a *App) OpenBranchForRender(name string) {
	if p, ok := a.project(a.activeProject); ok {
		a.openBranchTab(p, gitread.Branch{Name: name})
	}
}

// workbenchTabChip draws the Git workbench as a tab like any other: its name,
// and a cross on hover or while active that closes it.
func (a *App) workbenchTabChip(c *ui.Context) {
	p := a.palette
	active := a.frontKind() == "workbench"
	chip := ui.Row(c).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(itemRadius).
		Label(t("工作台标签页", "Workbench tab"))
	switch {
	case active:
		chip.Background(p.SelectedRow)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	closed := false
	chip.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(c, t("Git 工作台", "Git workbench")).FontSize(12).TextColor(ink).Grow(1).SingleLine()
		if active || chip.Hovered() {
			close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label(t("关闭工作台", "Close workbench"))
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				ui.Box(c).Width(16).Height(16).Center().Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
					}
				})
			})
			if close.Clicked() {
				closed = true
			}
		} else {
			ui.Box(c).Width(16).Height(16).Shrink(0)
		}
	})
	if closed {
		a.closeWorkbenchTab()
		return
	}
	if chip.Clicked() {
		a.front = "workbench"
	}
}

// commitTabChip draws one open commit as a tab in the global strip.
func (a *App) commitTabChip(c *ui.Context, tab *commitTab) {
	p := a.palette
	active := a.commitActive == tab && a.frontKind() == "commit"
	chip := ui.Row(c).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case active:
		chip.Background(p.SelectedRow)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	closed := false
	chip.Children(func() {
		if svg := Chrome("stack"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(c, tab.title).FontSize(12).TextColor(ink).Grow(1).SingleLine().Ellipsis("…").Tooltip(tab.hash)
		ui.Text(c, wbShortHash(tab.hash)).FontSize(9).TextColor(p.Faint)
		if active || chip.Hovered() {
			close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label(t("关闭提交", "Close commit"))
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				ui.Box(c).Width(16).Height(16).Center().Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
					}
				})
			})
			if close.Clicked() {
				closed = true
			}
		} else {
			ui.Box(c).Width(16).Height(16).Shrink(0)
		}
	})
	if closed {
		a.closeCommitTab(tab)
		return
	}
	if chip.Clicked() {
		a.activateCommitTab(tab)
	}
}

// branchTabChip draws one open branch as a tab in the global strip.
func (a *App) branchTabChip(c *ui.Context, tab *branchTab) {
	p := a.palette
	active := a.branchActive == tab && a.frontKind() == "branch"
	chip := ui.Row(c).Height(tabHeight).MinWidth(tabMinWidth).MaxWidth(tabMaxWidth).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Radius(itemRadius)
	switch {
	case active:
		chip.Background(p.SelectedRow)
	case chip.Hovered():
		chip.Background(p.Hover)
	}
	closed := false
	chip.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(c, svg).Size(12, 12).TextColor(p.Muted)
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(c, tab.name).FontSize(12).TextColor(ink).Grow(1).SingleLine().Ellipsis("…")
		if active || chip.Hovered() {
			close := ui.Row(c).Width(16).Height(16).Radius(4).Shrink(0).Label(t("关闭分支", "Close branch"))
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				ui.Box(c).Width(16).Height(16).Center().Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
					}
				})
			})
			if close.Clicked() {
				closed = true
			}
		} else {
			ui.Box(c).Width(16).Height(16).Shrink(0)
		}
	})
	if closed {
		a.closeBranchTab(tab)
		return
	}
	if chip.Clicked() {
		a.activateBranchTab(tab)
	}
}

// commitTabView is the middle column for a commit tab: its message, then the
// files it touched, each opening the commit's patch for that file.
func (a *App) commitTabView(c *ui.Context) {
	p := a.palette
	tab := a.commitActive
	if tab == nil {
		return
	}
	ui.Column(c).Fill().Children(func() {
		switch {
		case tab.loading:
			ui.Text(c, t("读取中…", "Loading…")).FontSize(12).TextColor(p.Faint).Padding(16)
		case tab.err != "" && tab.meta == nil:
			ui.Text(c, tab.err).FontSize(12).TextColor(p.Red).Padding(16).MaxLines(4)
		case tab.meta == nil:
			ui.Text(c, t("没有这个提交。", "No such commit.")).FontSize(12).TextColor(p.Muted).Padding(16)
		default:
			commit := *tab.meta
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
					if commit.Body != "" {
						ui.Text(c, commit.Body).FontSize(11).TextColor(p.Muted).MaxLines(20)
					}
					ui.Box(c).Height(1).Background(p.Separator)
					if tab.err != "" {
						ui.Text(c, tab.err).FontSize(10).TextColor(p.Red).MaxLines(3).Ellipsis("…")
					}
					ui.Text(c, fmt.Sprintf(t("文件 %d", "%d files"), len(tab.files))).FontSize(10).LetterSpacing(0.3).TextColor(p.Muted)
					for _, file := range tab.files {
						a.wbCommitFileRow(c, tab.project, commit, file)
					}
					if len(tab.files) == 0 {
						ui.Text(c, t("这个提交没有文件变更。", "This commit changed no files.")).FontSize(10).TextColor(p.Faint)
					}
				})
			})
		}
	})
}

// branchTabView is the middle column for a branch tab: its facts, the way to
// check it out, and its commit log, each commit opening its own tab.
func (a *App) branchTabView(c *ui.Context) {
	p := a.palette
	tab := a.branchActive
	if tab == nil {
		return
	}
	current := tab.name == a.panelsFor(tab.project.ID).branch
	ui.Column(c).Fill().Children(func() {
		ui.Row(c).Height(tabStripHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
			}
			ui.Text(c, tab.name).FontSize(13).Bold().TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
			a.tintButton(c, "git-branch", t("检出", "Check out"), p.Brand, current, func() {
				a.checkoutBranch(tab.project, tab.branch)
			})
			a.chromeButton(c, "x", toolButtonSize, t("关闭", "Close"), false, func() {
				a.closeBranchTab(tab)
			})
		})
		ui.Box(c).Height(1).Background(p.Separator)
		switch {
		case tab.loading:
			ui.Text(c, t("读取中…", "Loading…")).FontSize(12).TextColor(p.Faint).Padding(16)
		case tab.err != "":
			ui.Text(c, tab.err).FontSize(12).TextColor(p.Red).Padding(16).MaxLines(4)
		default:
			ui.Scroll(c).Grow(1).Padding(6, 10).Children(func() {
				ui.Column(c).Gap(2).Children(func() {
					if meta := branchMeta(tab.branch, current); meta != "" {
						ui.Text(c, meta).FontSize(10).TextColor(p.Faint).Padding(0, 2, 4, 2)
					}
					for _, commit := range tab.commits {
						a.gitLogRow(c, tab.project, commit)
					}
					if len(tab.commits) == 0 {
						ui.Text(c, t("这个分支还没有提交。", "No commits on this branch yet.")).FontSize(11).TextColor(p.Faint).Padding(8)
					}
				})
			})
		}
	})
}

// gitLogRow is one commit line: short hash, subject, date; a click opens the
// commit's own tab. The dock's two faces and the branch tab share it.
func (a *App) gitLogRow(c *ui.Context, project projects.Project, commit gitlog.Commit) {
	p := a.palette
	row := ui.Row(c).FillWidth().Height(30).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		ui.Text(c, wbShortHash(commit.Hash)).FontSize(10).TextColor(p.Faint).Width(52)
		ui.Text(c, commit.Subject).FontSize(11).TextColor(p.Ink).
			Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, commit.AuthoredAt.Format("01-02 15:04")).FontSize(9.5).TextColor(p.Faint)
	})
	if row.Clicked() {
		a.openCommitTab(project, commit.Hash)
	}
}

// commitBranchFace is the dock while a commit tab is in front: the branches
// that contain it and its parents, each opening its own tab.
func (a *App) commitBranchFace(c *ui.Context, tab *commitTab) {
	p := a.palette
	a.dockHeader(c, t("分支关系", "Branch relations"), wbShortHash(tab.hash))
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
		switch {
		case tab.loading:
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(8)
		case tab.err != "" && tab.meta == nil:
			ui.Text(c, tab.err).FontSize(11).TextColor(p.Red).MaxLines(3).Padding(8)
		default:
			ui.Scroll(c).Grow(1).Gap(1).Children(func() {
				ui.Text(c, t("包含此提交的分支", "Branches containing this commit")).FontSize(9).
					LetterSpacing(0.3).TextColor(p.Muted).Padding(2, 8, 0, 8)
				for _, name := range tab.branches {
					row := ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
					if row.Hovered() {
						row.Background(p.Hover)
					}
					row.Children(func() {
						if svg := Chrome("git-branch"); svg != nil {
							ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
						}
						ui.Text(c, name).FontSize(11).TextColor(p.Ink).Grow(1).MaxLines(1).Ellipsis("…")
					})
					if row.Clicked() {
						a.openBranchTab(tab.project, gitread.Branch{Name: name})
					}
				}
				if len(tab.branches) == 0 {
					ui.Text(c, t("没有分支包含此提交。", "No branch contains this commit.")).
						FontSize(10).TextColor(p.Faint).Padding(0, 8)
				}
				if tab.meta != nil {
					ui.Text(c, t("父提交", "Parents")).FontSize(9).
						LetterSpacing(0.3).TextColor(p.Muted).Padding(6, 8, 0, 8)
					for _, parent := range tab.meta.Parents {
						parent := parent
						row := ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(6).AlignItems(ui.Center).Radius(6)
						if row.Hovered() {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ui.Text(c, wbShortHash(parent)).Font("SF Mono").FontSize(10).TextColor(p.Ink).Grow(1)
						})
						if row.Clicked() {
							a.openCommitTab(tab.project, parent)
						}
					}
					if len(tab.meta.Parents) == 0 {
						ui.Text(c, t("根提交，没有父提交。", "Root commit, no parents.")).
							FontSize(10).TextColor(p.Faint).Padding(0, 8)
					}
				}
			})
		}
	})
}

// branchLogFace is the dock while a branch tab is in front: that branch's
// commits, each opening its own tab.
func (a *App) branchLogFace(c *ui.Context, tab *branchTab) {
	p := a.palette
	a.dockHeader(c, t("提交记录", "Commits"), tab.name)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Gap(6).Children(func() {
		switch {
		case tab.loading:
			ui.Text(c, t("读取中…", "Loading…")).FontSize(11).TextColor(p.Faint).Padding(8)
		case tab.err != "":
			ui.Text(c, tab.err).FontSize(11).TextColor(p.Red).MaxLines(3).Padding(8)
		case len(tab.commits) == 0:
			ui.Text(c, t("这个分支还没有提交。", "No commits on this branch yet.")).
				FontSize(11).TextColor(p.Faint).Padding(8)
		default:
			ui.Scroll(c).Grow(1).Gap(1).Children(func() {
				for _, commit := range tab.commits {
					a.gitLogRow(c, tab.project, commit)
				}
			})
		}
	})
}
