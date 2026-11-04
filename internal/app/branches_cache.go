package app

import (
	"sync"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// branchCache holds each project's HEAD branch. Reading it is one file read, but
// the rail draws every frame, so the answer is kept.
var branchCache sync.Map // project path -> string

// branchOfProject is the branch shown at the end of a project row.
func (a *App) branchOfProject(project projects.Project) string {
	if cached, ok := branchCache.Load(project.Path); ok {
		return cached.(string)
	}
	branch, _ := gitread.CurrentBranch(project.Path)
	branchCache.Store(project.Path, branch)
	return branch
}
