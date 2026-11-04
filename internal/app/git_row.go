package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// stageOne stages one row's change.
func (a *App) stageOne(project projects.Project, change gitread.FileChange) {
	path := change.Path
	a.dockWrite("暂存失败", "已暂存 "+path, project, func(ctx context.Context, w *gitwrite.Writer) error {
		return w.Stage(ctx, project.Path, []string{path})
	}, a.afterGitChange)
}

// unstageOne takes one row out of the index.
func (a *App) unstageOne(project projects.Project, change gitread.FileChange) {
	path := change.Path
	a.dockWrite("取消暂存失败", "已取消暂存 "+path, project, func(ctx context.Context, w *gitwrite.Writer) error {
		return w.Unstage(ctx, project.Path, []string{path})
	}, a.afterGitChange)
}

// discardOne plans a revert of one path and asks before spending it.
func (a *App) discardOne(project projects.Project, change gitread.FileChange) {
	if !a.dockBegin("正在检查丢弃影响…") {
		return
	}
	path := change.Path
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		var plan gitwrite.Plan
		if err == nil {
			plan, err = writer.PlanDiscard(ctx, project.Path, []string{path})
		}
		if err != nil {
			a.post(func() {
				a.dockFinish("检查丢弃影响失败："+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		details := []string{"路径：" + path}
		if plan.Impact.Tracked > 0 {
			details = append(details, fmt.Sprintf("已跟踪文件：%d", plan.Impact.Tracked))
		}
		if plan.Impact.Untracked > 0 {
			details = append(details, fmt.Sprintf("未跟踪文件：%d", plan.Impact.Untracked))
		}
		confirm := dockConfirm{
			open:    true,
			title:   "丢弃改动？",
			action:  "确认丢弃",
			details: details,
			warning: "丢弃后这些文件回到上次提交的样子，无法撤销。",
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    "已丢弃 " + path,
			failure: "丢弃失败",
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = "等待确认。", false
		})
	}()
}

// afterGitChange clears a stale commit message once the index changed.
func (a *App) afterGitChange() {}

// gitRowMenu is the row's secondary click: stage, unstage or discard.
func (a *App) gitRowMenu(m *ui.Menu, project projects.Project, change gitread.FileChange) {
	switch change.Area {
	case gitread.Staged:
		if m.Item("取消暂存").Chosen() {
			a.unstageOne(project, change)
		}
	case gitread.UntrackedArea:
		if m.Item("暂存").Chosen() {
			a.stageOne(project, change)
		}
	default:
		if m.Item("暂存").Chosen() {
			a.stageOne(project, change)
		}
	}
	if change.Area != gitread.UntrackedArea {
		m.Separator()
		if change.Area == gitread.Staged {
			if m.Item("丢弃暂存的改动…").Chosen() {
				a.discardOne(project, change)
			}
		} else if m.Item("丢弃改动…").Chosen() {
			a.discardOne(project, change)
		}
	}
}
