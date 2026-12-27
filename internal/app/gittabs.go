package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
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
		if wbSameProjectRepo(t.project, project) && t.hash == hash {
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
		if wbSameProjectRepo(t.project, project) && t.name == branch.Name {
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
	t.branch = branch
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
func (a *App) workbenchTabChip() {
	p := a.palette
	active := a.frontKind() == "workbench"
	chip := panelTab(p, active).
		Label(t("工作台标签页", "Workbench tab"))
	hover := ui.NewSignal(false)
	chip.OnHover(func(in bool) { hover.Set(in) })
	chip.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(t("Git 工作台", "Git workbench")).Style(s.FontSize(12), s.TextColor(ink), s.Grow(1), s.SingleLine(true))
		ui.Dynamic(func() {
			if active || hover.Get() {
				close := ui.Row().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true)).Label(t("关闭工作台", "Close workbench"))
				close.Style(s.Hover(s.Background(p.Hover)))
				close.Children(func() {
					ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if svg := Chrome("x"); svg != nil {
							ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
						}
					})
				})
				close.OnClick(func() {
					a.closeWorkbenchTab()
				})
			} else {
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
			}
		})
	})

	chip.OnClick(func() {
		a.front = "workbench"
	})
}

// commitTabChip draws one open commit as a tab in the global strip.
func (a *App) commitTabChip(tab *commitTab) {
	p := a.palette
	active := a.commitActive == tab && a.frontKind() == "commit"
	chip := panelTab(p, active)
	hover := ui.NewSignal(false)
	chip.OnHover(func(in bool) { hover.Set(in) })
	chip.Children(func() {
		if svg := Chrome("stack"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		ui.Text(tab.title).Style(s.FontSize(12), s.TextColor(ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…")).Tooltip(tab.hash)
		ui.Text(wbShortHash(tab.hash)).Style(s.FontSize(9), s.TextColor(p.Faint))
		ui.Dynamic(func() {
			if active || hover.Get() {
				close := ui.Row().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true)).Label(t("关闭提交", "Close commit"))
				close.Style(s.Hover(s.Background(p.Hover)))
				close.Children(func() {
					ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if svg := Chrome("x"); svg != nil {
							ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
						}
					})
				})
				close.OnClick(func() {
					a.closeCommitTab(tab)
				})
			} else {
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
			}
		})
	})

	chip.OnClick(func() {
		a.activateCommitTab(tab)
	})
}

// branchTabRepoName names the repository a branch tab belongs to.
func (a *App) branchTabRepoName(tab *branchTab) string {
	if tab == nil {
		return ""
	}
	if tab.project.Name != "" {
		return tab.project.Name
	}
	return filepath.Base(tab.project.Path)
}

// branchTabHasDuplicateName reports whether another open tab shows the same
// branch name, so multi-repo tabs must show their repository too.
func (a *App) branchTabHasDuplicateName(tab *branchTab) bool {
	for _, other := range a.branchTabs {
		if other != tab && other.name == tab.name {
			return true
		}
	}
	return false
}

// branchTabChip draws one open branch as a tab in the global strip.
func (a *App) branchTabChip(tab *branchTab) {
	p := a.palette
	active := a.branchActive == tab && a.frontKind() == "branch"
	chip := panelTab(p, active)
	hover := ui.NewSignal(false)
	chip.OnHover(func(in bool) { hover.Set(in) })
	chip.Children(func() {
		if svg := Chrome("git-branch"); svg != nil {
			ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Muted))
		}
		ink := p.Muted
		if active {
			ink = p.Ink
		}
		repo := a.branchTabRepoName(tab)
		label := tab.name
		if a.branchTabHasDuplicateName(tab) && repo != "" {
			label = repo + " · " + tab.name
		}
		nameText := ui.Text(label).Style(s.FontSize(12), s.TextColor(ink), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
		if repo != "" {
			nameText.Tooltip(repo + " · " + tab.name)
		}
		ui.Dynamic(func() {
			if active || hover.Get() {
				close := ui.Row().Style(s.Width(16), s.Height(16), s.Radius(4), s.NoShrink(true)).Label(t("关闭分支", "Close branch"))
				close.Style(s.Hover(s.Background(p.Hover)))
				close.Children(func() {
					ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if svg := Chrome("x"); svg != nil {
							ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Faint))
						}
					})
				})
				close.OnClick(func() {
					a.closeBranchTab(tab)
				})
			} else {
				ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true))
			}
		})
	})

	chip.OnClick(func() {
		a.activateBranchTab(tab)
	})
}

// commitTabView is the middle column for a commit tab: its message, then the
// files it touched, each opening the commit's patch for that file.
func (a *App) commitTabView() {
	p := a.palette
	tab := a.commitActive
	if tab == nil {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		switch {
		case tab.loading:
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(12), s.TextColor(p.Faint), s.Padding(16))
		case tab.err != "" && tab.meta == nil:
			ui.Text(tab.err).Style(s.FontSize(12), s.TextColor(p.Red), s.Padding(16), s.MaxLines(4))
		case tab.meta == nil:
			ui.Text(t("没有这个提交。", "No such commit.")).Style(s.FontSize(12), s.TextColor(p.Muted), s.Padding(16))
		default:
			commit := *tab.meta
			ui.ScrollView().TrackScroll(a.scrollState("commit-tab:"+tab.projectID+":"+filepath.Clean(tab.project.Path)+":"+tab.hash)).Style(s.Grow(1), s.Padding(10, 12)).Children(func() {
				ui.Column().Style(s.Gap(8)).Children(func() {
					ui.Text(commit.Subject).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.MaxLines(3))
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(wbShortHash(commit.Hash)).Style(s.Font("SF Mono"), s.FontSize(10), s.TextColor(p.Muted))
						ui.Text("·").Style(s.FontSize(10), s.TextColor(p.Faint))
						ui.Text(commit.AuthorName).Style(s.FontSize(10), s.TextColor(p.Muted), s.MaxLines(1), s.Ellipsis("…"))
					})
					ui.Text(wbCommitDate(commit)).Style(s.FontSize(9), s.TextColor(p.Faint))
					if len(commit.Refs) > 0 {
						ui.Text(strings.Join(commit.Refs, "  ")).Style(s.FontSize(9), s.TextColor(p.Brand), s.MaxLines(2), s.Ellipsis("…"))
					}
					if commit.Body != "" {
						ui.Text(commit.Body).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(20))
					}
					ui.Box().Style(s.Height(1), s.Background(p.Separator))
					if tab.err != "" {
						ui.Text(tab.err).Style(s.FontSize(10), s.TextColor(p.Red), s.MaxLines(3), s.Ellipsis("…"))
					}
					ui.Textf(t("文件 %d", "%d files"), len(tab.files)).Style(s.FontSize(10), s.LetterSpacing(0.3), s.TextColor(p.Muted))
					for _, file := range tab.files {
						a.wbCommitFileRow(tab.project, commit, file)
					}
					if len(tab.files) == 0 {
						ui.Text(t("这个提交没有文件变更。", "This commit changed no files.")).Style(s.FontSize(10), s.TextColor(p.Faint))
					}
				})
			})
		}
	})
}

// branchTabView is the middle column for a branch tab: its facts, the way to
// check it out, and its commit log, each commit opening its own tab.
func (a *App) branchTabView() {
	p := a.palette
	tab := a.branchActive
	if tab == nil {
		return
	}
	current := tab.name == a.projectCurrentBranch(tab.project)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Height(tabStripHeight), s.Padding(0, 10), s.Gap(8), s.Align(s.Center)).Children(func() {
			if svg := Chrome("git-branch"); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Muted))
			}
			ui.Text(tab.name).Style(s.FontSize(13), s.FontWeight(s.Bold), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
			if a.workbench != nil && (len(a.workbench.allRepos) > 1 || len(a.workbench.repos) > 1) {
				if repoName := a.branchTabRepoName(tab); repoName != "" {
					panelPill(p, repoName, p.Muted)
				}
			}
			watchModel(a, func() string { return a.projectCurrentBranch(tab.project) }, func(currentBranch string) {
				a.tintButton("git-branch", t("检出", "Check out"), p.Brand, tab.name == currentBranch, func() {
					a.checkoutBranch(tab.project, tab.branch)
				})
			})
			a.chromeButton("x", toolButtonSize, t("关闭", "Close"), false, func() {
				a.closeBranchTab(tab)
			})
		})
		ui.Box().Style(s.Height(1), s.Background(p.Separator))
		switch {
		case tab.loading:
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(12), s.TextColor(p.Faint), s.Padding(16))
		case tab.err != "":
			ui.Text(tab.err).Style(s.FontSize(12), s.TextColor(p.Red), s.Padding(16), s.MaxLines(4))
		default:
			ui.ScrollView().TrackScroll(a.scrollState("branch-tab:"+tab.projectID+":"+filepath.Clean(tab.project.Path)+":"+tab.name)).Style(s.Grow(1), s.Padding(6, 10)).Children(func() {
				ui.Column().Style(s.Gap(2)).Children(func() {
					if meta := branchMeta(tab.branch, current); meta != "" {
						ui.Text(meta).Style(s.FontSize(10), s.TextColor(p.Faint), s.Padding(0, 2, 4, 2))
					}
					for _, commit := range tab.commits {
						a.gitLogRow(tab.project, commit)
					}
					if len(tab.commits) == 0 {
						ui.Text(t("这个分支还没有提交。", "No commits on this branch yet.")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
					}
				})
			})
		}
	})
}

// gitLogRow is one commit line: short hash, subject, date; a click opens the
// commit's own tab. The dock's two faces and the branch tab share it.
func (a *App) gitLogRow(project projects.Project, commit gitlog.Commit) {
	p := a.palette
	row := ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
	row.Style(s.Hover(s.Background(p.Hover)))
	row.Children(func() {
		ui.Text(wbShortHash(commit.Hash)).Style(s.FontSize(10), s.TextColor(p.Faint), s.Width(52))
		ui.Text(commit.Subject).Style(s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
		ui.Text(commit.AuthoredAt.Format("01-02 15:04")).Style(s.FontSize(9.5), s.TextColor(p.Faint))
	})
	row.OnClick(func() {
		a.openCommitTab(project, commit.Hash)
	})
}

// commitBranchFace is the dock while a commit tab is in front: the branches
// that contain it and its parents, each opening its own tab.
func (a *App) commitBranchFace(tab *commitTab) {
	p := a.palette
	a.dockHeader(t("分支关系", "Branch relations"), wbShortHash(tab.hash))
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
		switch {
		case tab.loading:
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
		case tab.err != "" && tab.meta == nil:
			ui.Text(tab.err).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3), s.Padding(8))
		default:
			ui.ScrollView().TrackScroll(a.scrollState("commit-branch-face:"+tab.projectID+":"+filepath.Clean(tab.project.Path)+":"+tab.hash)).Style(s.Grow(1), s.Gap(1)).Children(func() {
				ui.Text(t("包含此提交的分支", "Branches containing this commit")).Style(s.FontSize(9), s.LetterSpacing(0.3), s.TextColor(p.Muted), s.Padding(2, 8, 0, 8))
				for _, name := range tab.branches {
					row := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
					row.Style(s.Hover(s.Background(p.Hover)))
					row.Children(func() {
						if svg := Chrome("git-branch"); svg != nil {
							ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.Faint))
						}
						ui.Text(name).Style(s.FontSize(11), s.TextColor(p.Ink), s.Grow(1), s.MaxLines(1), s.Ellipsis("…"))
					})
					row.OnClick(func() {
						a.openBranchTab(tab.project, gitread.Branch{Name: name})
					})
				}
				if len(tab.branches) == 0 {
					ui.Text(t("没有分支包含此提交。", "No branch contains this commit.")).
						Style(s.FontSize(10), s.TextColor(p.Faint), s.Padding(0, 8))
				}
				if tab.meta != nil {
					ui.Text(t("父提交", "Parents")).Style(s.FontSize(9), s.LetterSpacing(0.3), s.TextColor(p.Muted), s.Padding(6, 8, 0, 8))
					for _, parent := range tab.meta.Parents {
						parent := parent
						row := ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 6), s.Gap(6), s.Align(s.Center), s.Radius(6))
						row.Style(s.Hover(s.Background(p.Hover)))
						row.Children(func() {
							ui.Text(wbShortHash(parent)).Style(s.Font("SF Mono"), s.FontSize(10), s.TextColor(p.Ink), s.Grow(1))
						})
						row.OnClick(func() {
							a.openCommitTab(tab.project, parent)
						})
					}
					if len(tab.meta.Parents) == 0 {
						ui.Text(t("根提交，没有父提交。", "Root commit, no parents.")).
							Style(s.FontSize(10), s.TextColor(p.Faint), s.Padding(0, 8))
					}
				}
			})
		}
	})
}

// branchLogFace is the dock while a branch tab is in front: that branch's
// commits, each opening its own tab.
func (a *App) branchLogFace(tab *branchTab) {
	p := a.palette
	a.dockHeader(t("提交记录", "Commits"), tab.name)
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
		switch {
		case tab.loading:
			ui.Text(t("读取中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
		case tab.err != "":
			ui.Text(tab.err).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3), s.Padding(8))
		case len(tab.commits) == 0:
			ui.Text(t("这个分支还没有提交。", "No commits on this branch yet.")).
				Style(s.FontSize(11), s.TextColor(p.Faint), s.Padding(8))
		default:
			ui.ScrollView().TrackScroll(a.scrollState("branch-log-face:"+tab.projectID+":"+filepath.Clean(tab.project.Path)+":"+tab.name)).Style(s.Grow(1), s.Gap(1)).Children(func() {
				for _, commit := range tab.commits {
					a.gitLogRow(tab.project, commit)
				}
			})
		}
	})
}
