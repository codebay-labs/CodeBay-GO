package app

import (
	"context"
	"fmt"
	pathpkg "path"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// stageOne stages one row's change.
func (a *App) stageOne(project projects.Project, change protocol.GitFileChange) {
	path := change.Path
	a.dockWrite(t("暂存失败", "Staging failed"), fmt.Sprintf(t("已暂存 %s", "Staged %s"), path), project, func(ctx context.Context, w *gitGateway) error {
		return w.Stage(ctx, project.Path, []string{path})
	}, a.afterGitChange)
}

// unstageOne takes one row out of the index.
func (a *App) unstageOne(project projects.Project, change protocol.GitFileChange) {
	path := change.Path
	a.dockWrite(t("取消暂存失败", "Unstaging failed"), fmt.Sprintf(t("已取消暂存 %s", "Unstaged %s"), path), project, func(ctx context.Context, w *gitGateway) error {
		return w.Unstage(ctx, project.Path, []string{path})
	}, a.afterGitChange)
}

// discardOne opens the confirmation dialog immediately without blocking on
// remote SSH round trips; the plan+apply runs only after the user confirms.
func (a *App) discardOne(project projects.Project, change protocol.GitFileChange) {
	st := a.dockSt()
	switch {
	case st.confirm.open:
		st.status, st.failed = t("先处理当前的确认对话框。", "Finish the confirmation dialog first."), true
		return
	case st.busy:
		st.status, st.failed = t("上一个操作还没完成。", "The previous operation is still running."), true
		return
	}
	untracked := change.Area == protocol.GitAreaUntracked
	path := change.Path
	confirm := dockConfirm{
		open:          true,
		title:         t("丢弃改动？", "Discard Changes?"),
		action:        t("确认丢弃", "Discard"),
		details:       []string{fmt.Sprintf(t("路径：%s", "Path: %s"), path)},
		warning:       t("丢弃后这些文件回到上次提交的样子，无法撤销。", "Discarded files return to what they were at the last commit; this cannot be undone."),
		project:       project,
		done:          fmt.Sprintf(t("已丢弃 %s", "Discarded %s"), path),
		failure:       t("丢弃失败", "Discard failed"),
		progressTitle: t("正在丢弃改动…", "Discarding changes…"),
		progressDesc:  path,
		after:         func() { a.refreshWorkbenchAfterChange(project, path) },
		run: func(ctx context.Context, writer *gitGateway) (string, error) {
			var (
				plan protocol.GitPlan
				err  error
			)
			if untracked {
				plan, err = writer.PlanCleanUntracked(ctx, project.Path, []string{path})
			} else {
				plan, err = writer.PlanDiscard(ctx, project.Path, []string{path})
			}
			if err != nil {
				return "", err
			}
			res, err := writer.Apply(ctx, plan.Token)
			if err != nil {
				return "", err
			}
			return res.Detail, nil
		},
	}
	if untracked {
		confirm.title = t("删除未跟踪文件？", "Delete Untracked File?")
		confirm.action = t("确认删除", "Delete")
		confirm.warning = t("此操作将永久删除磁盘上的该未跟踪文件或目录，无法撤销。", "This permanently deletes the untracked file or directory from disk and cannot be undone.")
		confirm.done = fmt.Sprintf(t("已删除 %s", "Deleted %s"), path)
		confirm.failure = t("删除失败", "Delete failed")
		confirm.progressTitle = t("正在删除未跟踪文件…", "Deleting untracked file…")
		confirm.progressDesc = path
	}
	st.confirm = confirm
	st.status, st.failed = t("等待确认。", "Waiting for confirmation."), false
}

// afterGitChange keeps the workbench honest when the dock writes: both views
// read the same index, and the one that is open should not show a stale one.
func (a *App) afterGitChange() {
	if project, ok := a.project(a.activeProject); ok {
		forgetBranch(project.Path)
	}
	if repo := a.wbActiveRepo(); repo != nil {
		forgetBranch(repo.root)
		forgetBranch(repo.project.Path)
	}
	if a.workbench != nil {
		a.refreshWorkbench()
	}
}

// canOpenChangeSource reports whether a change's source file can be opened in
// the reader. Local checkouts stat disk; remote checkouts are read over SSH so
// we never call local os.Stat on a remote path.
func (a *App) canOpenChangeSource(project projects.Project, change protocol.GitFileChange) bool {
	if change.Kind == protocol.GitChangeDeleted || strings.HasSuffix(change.Path, "/") {
		return false
	}
	if project.Remote != "" {
		return true
	}
	full := filepath.Join(project.Path, change.Path)
	info, err := a.localInfo(full)
	return err == nil && !info.Dir
}

// projectRelPath maps a repository-relative path into a path relative to its
// owning project root, handling both local and remote sub-repositories.
func (a *App) projectRelPath(repoProject projects.Project, relPath string) string {
	parent, ok := a.project(repoProject.ID)
	if !ok || repoProject.Path == "" || parent.Path == "" {
		return relPath
	}
	if repoProject.Remote != "" {
		base := pathpkg.Clean(parent.Path)
		sub := pathpkg.Clean(repoProject.Path)
		if sub == base {
			return relPath
		}
		if strings.HasPrefix(sub, base+"/") {
			prefix := strings.TrimPrefix(sub, base+"/")
			return pathpkg.Join(prefix, strings.TrimPrefix(relPath, "/"))
		}
		return relPath
	}
	relDir, err := filepath.Rel(parent.Path, repoProject.Path)
	if err != nil || relDir == "." || relDir == ".." || strings.HasPrefix(relDir, ".."+string(filepath.Separator)) {
		return relPath
	}
	return filepath.ToSlash(filepath.Join(relDir, filepath.FromSlash(relPath)))
}

// gitRowMenu is the row's secondary click: preview, copy path, optional local
// reveal, then the writes a non-conflicted path allows.
func (a *App) gitRowMenu(m *ui.Menu, project projects.Project, change protocol.GitFileChange) {
	if a.canOpenChangeSource(project, change) {
		m.Item(t("打开预览", "Open Preview")).OnClick(func() {
			a.openPreviewAt(project.ID, a.projectRelPath(project, change.Path), 0)
		})
	}
	m.Item(t("复制路径", "Copy Path")).OnClick(func() {
		a.copyEntryPath(project, change.Path, false)
	})
	if project.Remote == "" {
		full := filepath.Join(project.Path, change.Path)
		m.Item(t("在文件管理器中显示", "Reveal in File Manager")).OnClick(func() {
			mygo.Shell.ShowItemInFolder(full)
		})
	}
	if change.Area == protocol.GitAreaConflicted {
		return
	}
	m.Separator()
	switch change.Area {
	case protocol.GitAreaStaged:
		m.Item(t("取消暂存", "Unstage")).OnClick(func() {
			a.unstageOne(project, change)
		})
	case protocol.GitAreaUntracked:
		m.Item(t("暂存", "Stage")).OnClick(func() {
			a.stageOne(project, change)
		})
	default:
		m.Item(t("暂存", "Stage")).OnClick(func() {
			a.stageOne(project, change)
		})
	}
	m.Separator()
	switch change.Area {
	case protocol.GitAreaUntracked:
		m.Item(t("删除未跟踪文件…", "Delete Untracked File…")).Danger().OnClick(func() {
			a.discardOne(project, change)
		})
	case protocol.GitAreaStaged:
		m.Item(t("丢弃暂存的改动…", "Discard Staged Changes…")).Danger().OnClick(func() {
			a.discardOne(project, change)
		})
	default:
		m.Item(t("丢弃改动…", "Discard Changes…")).Danger().OnClick(func() {
			a.discardOne(project, change)
		})
	}
}
