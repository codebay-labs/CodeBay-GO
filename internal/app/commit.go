package app

import (
	"context"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// stageAll stages every change the commit box can commit.
func (a *App) stageAll(project projects.Project) {
	data := a.panelsFor(project.ID)
	paths := make([]string, 0, len(data.changes))
	for _, change := range data.changes {
		if change.Area == gitread.Unstaged || change.Area == gitread.UntrackedArea {
			paths = append(paths, change.Path)
		}
	}
	a.stagePaths(project, paths)
}

// stagePaths stages one section's paths, so a bulk stage acts on what its
// header names.
func (a *App) stagePaths(project projects.Project, paths []string) {
	if len(paths) == 0 {
		a.commitStatus = t("没有可暂存的改动", "Nothing to stage")
		return
	}
	a.writerDo(t("暂存失败", "Staging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Stage(ctx, project.Path, paths)
	}, project)
}

// unstageAll takes every staged path back out of the index.
func (a *App) unstageAll(project projects.Project) {
	data := a.panelsFor(project.ID)
	paths := make([]string, 0, len(data.changes))
	for _, change := range data.changes {
		if change.Area == gitread.Staged {
			paths = append(paths, change.Path)
		}
	}
	if len(paths) == 0 {
		a.commitStatus = t("没有可取消暂存的改动", "Nothing to unstage")
		return
	}
	a.writerDo(t("取消暂存失败", "Unstaging failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Unstage(ctx, project.Path, paths)
	}, project)
}

// commitIndex commits what is staged.
func (a *App) commitIndex(project projects.Project, message string) {
	if message == "" {
		a.commitStatus = t("先写提交信息", "Write a commit message first")
		return
	}
	a.writerDo(t("提交失败", "Commit failed"), func(ctx context.Context, writer *gitwrite.Writer) error {
		_, err := writer.Commit(ctx, project.Path, message)
		return err
	}, project)
	a.commitDraft = ""
	a.commitStatus = t("已提交", "Committed")
}

// writerDo runs one git write and refreshes the dock afterwards.
func (a *App) writerDo(failure string, run func(context.Context, *gitwrite.Writer) error, project projects.Project) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		if err != nil {
			a.post(func() { a.commitStatus = failure + t("：", ": ") + err.Error() })
			return
		}
		if err := run(ctx, writer); err != nil {
			a.post(func() { a.commitStatus = failure + t("：", ": ") + err.Error() })
			return
		}
		a.post(func() {
			// A commit moved HEAD: every open file's change bars are stale.
			a.forgetDiffBases()
			a.refreshPanels(project)
		})
	}()
}

// generateCommitMessage asks the configured model for a message from the
// staged diff.
func (a *App) generateCommitMessage(project projects.Project) {
	a.commitBusy = true
	a.commitStatus = t("正在生成…", "Generating…")
	go func() {
		result, err := a.aiComplete(map[string]any{
			"mode":      "commit_message",
			"directory": project.Path,
			"settings":  a.aiSettings(),
		}, 120*time.Second)
		if err != nil {
			a.post(func() {
				a.commitBusy = false
				a.commitStatus = t("生成失败：", "Generation failed: ") + err.Error()
			})
			return
		}
		a.post(func() {
			a.commitDraft = result.Text
			a.commitBusy = false
			a.commitStatus = t("已生成，检查后提交", "Generated; review before committing")
		})
	}()
}
