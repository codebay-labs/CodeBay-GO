package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/aiapi"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// stageAll stages every change the dock lists.
func (a *App) stageAll(project projects.Project) {
	data := a.panelsFor(project.ID)
	paths := make([]string, 0, len(data.changes))
	for _, change := range data.changes {
		if change.Area == gitread.Unstaged || change.Area == gitread.UntrackedArea {
			paths = append(paths, change.Path)
		}
	}
	if len(paths) == 0 {
		a.commitStatus = "没有可暂存的改动"
		return
	}
	a.writerDo("暂存失败", func(ctx context.Context, writer *gitwrite.Writer) error {
		return writer.Stage(ctx, project.Path, paths)
	}, project)
}

// commitIndex commits what is staged.
func (a *App) commitIndex(project projects.Project, message string) {
	if message == "" {
		a.commitStatus = "先写提交信息"
		return
	}
	a.writerDo("提交失败", func(ctx context.Context, writer *gitwrite.Writer) error {
		_, err := writer.Commit(ctx, project.Path, message)
		return err
	}, project)
	a.commitDraft = ""
	a.commitStatus = "已提交"
}

// writerDo runs one git write and refreshes the dock afterwards.
func (a *App) writerDo(failure string, run func(context.Context, *gitwrite.Writer) error, project projects.Project) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		writer, err := gitwrite.New()
		if err != nil {
			a.post(func() { a.commitStatus = failure + "：" + err.Error() })
			return
		}
		if err := run(ctx, writer); err != nil {
			a.post(func() { a.commitStatus = failure + "：" + err.Error() })
			return
		}
		a.post(func() { a.refreshPanels(project) })
	}()
}

// generateCommitMessage asks the configured model for a message from the
// staged diff.
func (a *App) generateCommitMessage(project projects.Project) {
	a.commitBusy = true
	a.commitStatus = "正在生成…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		params, err := json.Marshal(map[string]any{
			"mode":      "commit_message",
			"directory": project.Path,
			"settings":  a.aiSettings(),
		})
		if err != nil {
			a.post(func() { a.commitBusy = false; a.commitStatus = err.Error() })
			return
		}
		result, err := aiapi.New().Complete(ctx, params)
		if err != nil {
			a.post(func() { a.commitBusy = false; a.commitStatus = "生成失败：" + err.Error() })
			return
		}
		a.post(func() {
			if text, ok := result.(interface{ GetText() string }); ok {
				a.commitDraft = text.GetText()
			}
			a.commitBusy = false
			a.commitStatus = "已生成，检查后提交"
		})
	}()
}

// aiSettings reads the AI block of settings.json.
func (a *App) aiSettings() ai.Settings {
	settings := ai.DefaultSettings()
	if obj, ok := a.settingsValues["ai"].(map[string]any); ok {
		if v, ok := obj["baseURL"].(string); ok && v != "" {
			settings.BaseURL = v
		}
		if v, ok := obj["model"].(string); ok && v != "" {
			settings.Model = v
		}
	}
	return settings
}
