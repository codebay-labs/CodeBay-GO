package app

import (
	"context"
	"path/filepath"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
)

// wbConfirm is a whole-repository history write waiting for its second yes.
// The workbench draws its own modal because the dock's is not on screen here.
type wbConfirm struct {
	open   bool
	title  string
	body   string
	action string
	danger bool
	done   string
	apply  func(context.Context) error
}

// wbRepoByRoot finds the workbench row whose checkout is root.
func (a *App) wbRepoByRoot(root string) *wbRepo {
	st := a.workbench
	if st == nil {
		return nil
	}
	clean := filepath.Clean(root)
	for _, repo := range st.repos {
		if filepath.Clean(repo.root) == clean {
			return repo
		}
	}
	return nil
}

// wbConfirmModal draws the pending history write.
func (a *App) wbConfirmModal() {
	st := a.workbench
	if st == nil || st.confirm == nil {
		return
	}
	confirm := st.confirm
	p := a.palette
	modalUI(&confirm.open, func() {
		ui.Column().Style(s.Width(440), s.Gap(10)).Children(func() {
			color := p.Ink
			if confirm.danger {
				color = p.Red
			}
			ui.Text(confirm.title).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(color))
			ui.Text(confirm.body).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(6))
			ui.Row().Style(s.Gap(8), s.Justify(s.End)).Children(func() {
				ui.Button(t("取消", "Cancel")).OnClick(func() {
					confirm.open = false
					st.confirm = nil
				})
				button := ui.Button(confirm.action)
				if confirm.danger {
					button.Style(s.Background(p.Red), s.TextColor(p.Canvas))
				}
				button.Disabled(st.busy).OnClick(func() {
					confirm.open = false
					st.confirm = nil
					a.wbApplyConfirm(confirm)
				})
			})
		})
	})
}

// wbApplyConfirm runs the planned write and rereads everything it could have
// changed: the index, the branch, and the history.
func (a *App) wbApplyConfirm(confirm *wbConfirm) {
	st := a.workbench
	if st == nil || st.busy || confirm == nil || confirm.apply == nil {
		return
	}
	st.busy = true
	st.status = t("正在执行…", "Working…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		err := confirm.apply(ctx)
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("操作失败：", "Operation failed: ") + err.Error()
				return
			}
			st.status = confirm.done
			st.log = nil
			st.logGeneration++
			a.refreshWorkbench()
		})
	}()
}

// wbPlanReset describes a reset first and confirms it with the plan's token.
func (a *App) wbPlanReset(repo *wbRepo, hash string, mode gitwrite.ResetMode) {
	st := a.workbench
	if st == nil || st.busy || repo == nil {
		return
	}
	st.busy = true
	st.status = t("正在检查重置影响…", "Checking what the reset would affect…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var plan gitwrite.Plan
		if err == nil {
			plan, err = writer.PlanReset(ctx, repo.project.Path, hash, mode)
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("无法重置：", "Could not reset: ") + err.Error()
				return
			}
			title, body, danger := t("重置当前分支？", "Reset the branch?"), "", false
			switch mode {
			case gitwrite.ResetSoft:
				body = t("提交会从历史里移除，改动留在暂存区。", "The commits leave the history; their changes stay staged.")
			case gitwrite.ResetMixed:
				body = t("提交会从历史里移除，改动留在工作区，不再暂存。", "The commits leave the history; their changes stay in the worktree, unstaged.")
			default:
				body = t("提交、暂存区和工作区的改动都会丢失，无法撤销。", "The commits, the index and the worktree changes are lost; this cannot be undone.")
				danger = true
			}
			st.status = ""
			st.confirm = &wbConfirm{
				open:   true,
				title:  title,
				body:   body,
				action: t("重置", "Reset"),
				danger: danger,
				done:   t("已重置当前分支", "Branch reset"),
				apply: func(ctx context.Context) error {
					_, err := writer.Apply(ctx, plan.Token)
					return err
				},
			}
		})
	}()
}

// wbPlanRevert describes the commit that undoes hash, then confirms it.
func (a *App) wbPlanRevert(repo *wbRepo, hash string) {
	st := a.workbench
	if st == nil || st.busy || repo == nil {
		return
	}
	st.busy = true
	st.status = t("正在检查还原影响…", "Checking what the revert would affect…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var plan gitwrite.Plan
		if err == nil {
			plan, err = writer.PlanRevert(ctx, repo.project.Path, hash)
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("无法还原：", "Could not revert: ") + err.Error()
				return
			}
			st.status = ""
			st.confirm = &wbConfirm{
				open:   true,
				title:  t("还原这个提交？", "Revert this commit?"),
				body:   t("会新建一个提交，把它的改动反向应用。", "A new commit is made that applies its changes backwards."),
				action: t("还原", "Revert"),
				done:   t("已还原提交", "Commit reverted"),
				apply: func(ctx context.Context) error {
					_, err := writer.Apply(ctx, plan.Token)
					return err
				},
			}
		})
	}()
}

// wbPlanUncommit takes HEAD apart and keeps its changes staged.
func (a *App) wbPlanUncommit(repo *wbRepo) {
	st := a.workbench
	if st == nil || st.busy || repo == nil {
		return
	}
	st.busy = true
	st.status = t("正在检查撤销影响…", "Checking what uncommitting would affect…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var plan gitwrite.Plan
		if err == nil {
			plan, err = writer.PlanUncommit(ctx, repo.project.Path)
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("无法撤销提交：", "Could not uncommit: ") + err.Error()
				return
			}
			st.status = ""
			st.confirm = &wbConfirm{
				open:   true,
				title:  t("撤销最近一次提交？", "Uncommit the last commit?"),
				body:   t("提交会从历史里移除，它的改动留在暂存区。", "The commit leaves the history; its changes stay staged."),
				action: t("撤销提交", "Uncommit"),
				done:   t("已撤销最近一次提交", "Last commit uncommitted"),
				apply: func(ctx context.Context) error {
					_, err := writer.Apply(ctx, plan.Token)
					return err
				},
			}
		})
	}()
}

// wbCherryPick applies one commit onto the active branch. A conflict leaves
// the operation banner in the commit column.
func (a *App) wbCherryPick(repo *wbRepo, hash string) {
	st := a.workbench
	if st == nil || st.busy || repo == nil {
		return
	}
	st.busy = true
	st.status = t("正在拣选…", "Cherry-picking…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		if err == nil {
			_, err = writer.CherryPick(ctx, repo.project.Path, hash)
		}
		a.post(func() {
			if a.workbench != st {
				return
			}
			st.busy = false
			if err != nil {
				st.status = t("拣选失败：", "Cherry-pick failed: ") + err.Error()
				return
			}
			st.status = t("已拣选提交", "Commit cherry-picked")
			st.log = nil
			st.logGeneration++
			a.refreshWorkbench()
		})
	}()
}

// wbCommitMenuExtra adds the history writes to a log row's menu.
func (a *App) wbCommitMenuExtra(m *ui.Menu, log *wbLog, index int) {
	if log == nil || index < 0 || index >= len(log.entries) {
		return
	}
	entry := log.entries[index]
	repo := entry.repo
	if repo == nil {
		return
	}
	commit := entry.commit
	m.Item(t("拣选到当前分支 (Cherry-Pick)", "Cherry-Pick onto Current Branch")).OnClick(func() {
		a.wbCherryPick(repo, commit.Hash)
	})
	m.Item(t("还原此提交 (Revert)…", "Revert Commit…")).OnClick(func() {
		a.wbPlanRevert(repo, commit.Hash)
	})
	m.Submenu(t("重置当前分支到此处 (Reset)", "Reset Current Branch to Here"), func(sub *ui.Menu) {
		modes := []struct {
			label string
			mode  gitwrite.ResetMode
		}{
			{t("保留暂存区与工作区 (soft)", "Keep Index and Worktree (soft)"), gitwrite.ResetSoft},
			{t("保留工作区 (mixed)", "Keep Worktree (mixed)"), gitwrite.ResetMixed},
			{t("丢弃全部改动 (hard)", "Discard Everything (hard)"), gitwrite.ResetHard},
		}
		for _, entry := range modes {
			sub.Item(entry.label).OnClick(func() {
				a.wbPlanReset(repo, commit.Hash, entry.mode)
			})
		}
	})
	if index == 0 && !log.multi {
		m.Item(t("撤销最近一次提交 (Undo Commit)…", "Undo Last Commit…")).OnClick(func() {
			a.wbPlanUncommit(repo)
		})
	}
}
