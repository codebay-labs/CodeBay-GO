package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// scanProject re-reads every agent's session store for one project and writes
// the index. The index is the only writer, so the scan is safe to repeat.
func (a *App) scanProject(project projects.Project) {
	if a.index == nil {
		return
	}
	service := agentsapi.New(a.index)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		raw, err := json.Marshal(agentsapi.ScanParams{
			ProjectID:   project.ID,
			ProjectPath: project.Path,
			Custom:      a.scanDefinitions(),
		})
		if err != nil {
			return
		}
		if _, err := service.Scan(ctx, raw); err != nil {
			a.post(func() { a.err = "扫描会话失败：" + err.Error() })
			return
		}
		if a.index == nil {
			return
		}
		list, err := a.index.Load(ctx, project.ID, nil, 400)
		if err != nil {
			return
		}
		a.post(func() {
			a.sessions[project.ID] = list
		})
	}()
}

// rescan refreshes every project in the background.
func (a *App) rescan() {
	for _, project := range a.projectList {
		a.scanProject(project)
	}
}
