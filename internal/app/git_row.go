package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// stageOne stages one row's change.
func (a *App) stageOne(project projects.Project, change gitread.FileChange) {
	path := change.Path
	a.dockWrite(t("暂存失败", "Staging failed"), fmt.Sprintf(t("已暂存 %s", "Staged %s"), path), project, func(ctx context.Context, w *gitwrite.Writer) error {
		return w.Stage(ctx, project.Path, []string{path})
	}, a.afterGitChange)
}

// unstageOne takes one row out of the index.
func (a *App) unstageOne(project projects.Project, change gitread.FileChange) {
	path := change.Path
	a.dockWrite(t("取消暂存失败", "Unstaging failed"), fmt.Sprintf(t("已取消暂存 %s", "Unstaged %s"), path), project, func(ctx context.Context, w *gitwrite.Writer) error {
		return w.Unstage(ctx, project.Path, []string{path})
	}, a.afterGitChange)
}

// discardOne plans a revert of one path and asks before spending it.
func (a *App) discardOne(project projects.Project, change gitread.FileChange) {
	if !a.dockBegin(t("正在检查丢弃影响…", "Checking what discarding would affect…")) {
		return
	}
	path := change.Path
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := a.gitWriter()
		var plan gitwrite.Plan
		if err == nil {
			plan, err = writer.PlanDiscard(ctx, project.Path, []string{path})
		}
		if err != nil {
			a.post(func() {
				a.dockFinish(t("检查丢弃影响失败：", "Could not check the discard impact: ")+err.Error(), true)
				a.refreshDock(project)
			})
			return
		}
		details := []string{fmt.Sprintf(t("路径：%s", "Path: %s"), path)}
		if plan.Impact.Tracked > 0 {
			details = append(details, fmt.Sprintf(t("已跟踪文件：%d", "Tracked files: %d"), plan.Impact.Tracked))
		}
		if plan.Impact.Untracked > 0 {
			details = append(details, fmt.Sprintf(t("未跟踪文件：%d", "Untracked files: %d"), plan.Impact.Untracked))
		}
		confirm := dockConfirm{
			open:    true,
			title:   t("丢弃改动？", "Discard Changes?"),
			action:  t("确认丢弃", "Discard"),
			details: details,
			warning: t("丢弃后这些文件回到上次提交的样子，无法撤销。", "Discarded files return to what they were at the last commit; this cannot be undone."),
			token:   plan.Token,
			writer:  writer,
			project: project,
			done:    fmt.Sprintf(t("已丢弃 %s", "Discarded %s"), path),
			failure: t("丢弃失败", "Discard failed"),
			after:   a.afterGitChange,
		}
		a.post(func() {
			st := a.dockSt()
			st.busy = false
			st.confirm = confirm
			st.status, st.failed = t("等待确认。", "Waiting for confirmation."), false
		})
	}()
}

// afterGitChange keeps the workbench honest when the dock writes: both views
// read the same index, and the one that is open should not show a stale one.
func (a *App) afterGitChange() {
	if a.workbench != nil {
		a.refreshWorkbench()
	}
}

// gitRowMenu is the row's secondary click: preview, reveal, then the writes a
// non-conflicted path allows.
func (a *App) gitRowMenu(m *ui.Menu, project projects.Project, change gitread.FileChange) {
	full := filepath.Join(project.Path, change.Path)
	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		m.Item(t("打开预览", "Open Preview")).OnClick(func() {
			a.openPreviewAt(project.ID, change.Path, 0)
		})
	}
	m.Item(t("在文件管理器中显示", "Reveal in File Manager")).OnClick(func() {
		mygo.Shell.ShowItemInFolder(full)
	})
	if change.Area == gitread.Conflicted {
		return
	}
	m.Separator()
	switch change.Area {
	case gitread.Staged:
		m.Item(t("取消暂存", "Unstage")).OnClick(func() {
			a.unstageOne(project, change)
		})
	case gitread.UntrackedArea:
		m.Item(t("暂存", "Stage")).OnClick(func() {
			a.stageOne(project, change)
		})
	default:
		m.Item(t("暂存", "Stage")).OnClick(func() {
			a.stageOne(project, change)
		})
	}
	if change.Area != gitread.UntrackedArea {
		m.Separator()
		if change.Area == gitread.Staged {
			m.Item(t("丢弃暂存的改动…", "Discard Staged Changes…")).OnClick(func() {
				a.discardOne(project, change)
			})
		} else {
			m.Item(t("丢弃改动…", "Discard Changes…")).OnClick(func() {
				a.discardOne(project, change)
			})
		}
	}
}
