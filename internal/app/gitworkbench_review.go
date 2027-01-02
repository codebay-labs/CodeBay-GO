package app

import (
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type wbReviewEntry struct {
	selected, collapsed bool
	message             string
}

func (st *workbench) clearCommitReview() {
	st.review = nil
	st.failedRepos = nil
	st.failedMsg = ""
}

func (a *App) wbOpenReview() {
	st := a.workbench
	if st == nil || st.busy || st.stagePending > 0 || (st.commitReviewOpen && st.review != nil) {
		return
	}
	if len(st.failedRepos) == 0 {
		st.review = map[string]*wbReviewEntry{}
		for _, repo := range a.wbStagedRepos() {
			st.review[repo.key()] = &wbReviewEntry{selected: true}
		}
	}
	a.resetScrollState("wb-review")
	st.commitReviewOpen = true
	a.refreshModel()
}

func (st *workbench) reviewSelected(repo *wbRepo) bool {
	if st.review == nil || (!st.commitReviewOpen && len(st.failedRepos) == 0) {
		return true
	}
	entry := st.review[repo.key()]
	return entry != nil && entry.selected
}

func (st *workbench) commitMessage(repo *wbRepo) string {
	if entry := st.review[repo.key()]; entry != nil && (st.commitReviewOpen || len(st.failedRepos) > 0) {
		if msg := strings.TrimSpace(entry.message); msg != "" {
			return msg
		}
	}
	return strings.TrimSpace(st.draft)
}

// Resolve failures against the latest scan, never against stale checkout pointers.
func (a *App) wbRetryTargets() []*wbRepo {
	var targets []*wbRepo
	for _, repo := range a.wbCommitTargets() {
		if a.workbench.failedRepos[repo.key()] {
			targets = append(targets, repo)
		}
	}
	return targets
}

func (a *App) wbReviewList() {
	st, p := a.workbench, a.palette
	watchModel(a, func() int { return st.treeRevision }, func(int) {
		scoped := map[string]bool{}
		for _, repo := range st.repos {
			scoped[repo.key()] = true
		}
		var outside []*wbRepo
		for _, repo := range st.allRepos {
			if !scoped[repo.key()] && repo.hasStaged() {
				outside = append(outside, repo)
			}
		}
		staged := a.wbStagedRepos()
		if len(staged)+len(outside) == 0 {
			return
		}
		if st.review == nil {
			st.review = map[string]*wbReviewEntry{}
		}
		panelDialogList(p, a.scrollState("wb-review"), 265, 350, func() {
			if a.gitQuery() != "" {
				ui.Text(t("文件搜索不限制提交，每个所选仓库会提交全部暂存文件。", "Search does not limit commits. All staged files in each selected repo will be committed.")).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
			}
			for _, repo := range staged {
				entry := st.review[repo.key()]
				if entry == nil {
					entry = &wbReviewEntry{}
					st.review[repo.key()] = entry
				}
				files := wbPathsInArea(repo.changes, protocol.GitAreaStaged)
				host := repo.project.Remote
				if host == "" {
					host = t("本机", "Local")
				}
				name := repo.displayName()
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Height(26)).Children(func() {
					a.wbTreeChevron(entry.collapsed, t("文件详情 ", "File details ")+name, func() { entry.collapsed = !entry.collapsed; st.treeRevision++; a.refreshModel() })
					ui.Checkbox(bindUI(&entry.selected), name).Label(t("选择仓库 ", "Select repository ")+name).Style(s.FontSize(12), s.MaxWidth(165)).Tooltip(repo.project.Path).Disabled(st.busy).OnChange(func() { st.amend = false; a.refreshModel() })
					ui.Text(host+" · "+repo.branchLabel()).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1), s.SingleLine(true), s.Ellipsis("…"))
					ui.Text(fmt.Sprintf(t("%d 个文件", "%d files"), len(files))).Style(s.FontSize(11), s.TextColor(p.Muted))
				})
				if entry.collapsed {
					continue
				}
				for _, file := range files {
					ui.Text(file).Style(s.FontSize(11), s.TextColor(p.Muted), s.PaddingStart(24), s.SingleLine(true), s.Ellipsis("…")).Tooltip(file)
				}
				panelTextInput(p, bindUI(&entry.message)).Placeholder(t("留空使用共用提交说明", "Leave blank to use the shared message")).Label(t("提交说明 ", "Commit message ")+name).Style(s.Width(s.Fill), s.Height(29), s.FontSize(12)).Disabled(st.busy)
			}
			for _, repo := range outside {
				ui.Text(t("范围外已暂存，不会提交 · ", "Staged outside scope, excluded · ")+a.wbRepoScopeLabel(repo)).Style(s.FontSize(11), s.TextColor(p.Amber), s.MaxLines(2))
			}
		})
	})
}
