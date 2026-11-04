package app

import (
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

func agentClaude() (launch.Agent, error) { return launch.Builtin(launch.Claude) }

func projectFallback(dir string) projects.Project {
	return projects.Project{ID: "probe", Name: "probe", Path: dir}
}

func newSpec(agent launch.Agent, project projects.Project, dir string) (launch.Spec, error) {
	return launch.New(launch.Request{
		Agent:     agent,
		Project:   launch.Project{Name: project.Name, Path: project.Path},
		Directory: dir,
	}, "")
}
