package app

import (
	"context"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// panelData is what the right dock shows of one project, loaded off the main
// thread and cached until the project changes.
type panelData struct {
	loading   bool
	loaded    bool
	root      string
	branch    string
	changes   []gitread.FileChange
	worktrees []gitread.Worktree
	files     []string
	err       string
}

func (a *App) panelsFor(projectID string) *panelData {
	if a.panels == nil {
		a.panels = map[string]*panelData{}
	}
	if data, ok := a.panels[projectID]; ok {
		return data
	}
	data := &panelData{}
	a.panels[projectID] = data
	return data
}

// ensurePanels loads a project's git facts and file tree once.
func (a *App) ensurePanels(project projects.Project) {
	data := a.panelsFor(project.ID)
	if data.loading || data.loaded {
		return
	}
	data.loading = true
	filesService := files.New()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		result := &panelData{loaded: true}
		if tree, err := filesService.List(ctx, project.Path); err == nil {
			result.files = tree.Paths
		} else {
			result.err = err.Error()
		}
		if reader, err := gitread.New(); err == nil {
			if status, err := reader.ReadStatus(ctx, project.Path); err == nil {
				result.branch = status.Branch
				result.root = status.RepositoryRoot
				result.changes = status.Changes
				if result.root != "" {
					result.worktrees, _ = reader.Worktrees(ctx, result.root)
				}
			}
		}
		a.post(func() {
			a.panels[project.ID] = result
		})
	}()
}

// refreshPanels drops the cache for a project and loads it again.
func (a *App) refreshPanels(project projects.Project) {
	a.panels[project.ID] = &panelData{}
	a.ensurePanels(project)
}
