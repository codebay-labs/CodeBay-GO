package app

import "github.com/egoist/mygo/plugins/terminal"

// StartClaudeForProbe starts a real Claude Code session, for the launch probe.
func (a *App) StartClaudeForProbe(dir string) error {
	project, ok := a.project(a.activeProject)
	if !ok {
		project = projectFallback(dir)
	}
	agent, err := agentClaude()
	if err != nil {
		return err
	}
	spec, err := newSpec(agent, project, dir)
	if err != nil {
		return err
	}
	tab, err := a.runs.Open(spec, project.ID, agent.Name, "", "")
	if err != nil {
		return err
	}
	a.setActiveRun(tab.ID)
	return nil
}

// ProbeFrame asks for a frame, for headless probes.
func (a *App) ProbeFrame() { a.post(func() {}) }

// ActiveTermText is the active tab's screen text, for headless probes.
func (a *App) ActiveTermText() string {
	tab := a.runs.Get(a.activeTab)
	if tab == nil || tab.Term() == nil {
		return ""
	}
	return tab.Term().Text()
}

var _ = terminal.Options{}
