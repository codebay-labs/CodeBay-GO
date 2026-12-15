package app

import "github.com/codebay-labs/codebay-go/internal/agentsession"

// SeedSessionsForRender replaces one project's sessions and expands it in the
// session sidebar, for the headless mock screenshot harness. Call it after any
// pending project scan has finished, since a scan rewrites sessions from disk.
func (a *App) SeedSessionsForRender(projectID string, list []agentsession.AgentSession) {
	if a.sessions == nil {
		a.sessions = map[string][]agentsession.AgentSession{}
	}
	a.sessions[projectID] = list
	if a.expanded == nil {
		a.expanded = map[string]bool{}
	}
	a.expanded["p:"+projectID] = true
	a.activeProject = projectID
}

// OpenChannelsForRender switches to the Channels mode and focuses one channel
// topic, for the headless mock screenshot harness.
func (a *App) OpenChannelsForRender(channelID, topicID string) {
	a.SetModeForRender(3)
	a.ensureChannelsLoaded()
	if channelID == "" {
		return
	}
	if topicID == "" {
		a.selectChannel(channelID)
		return
	}
	a.selectTopic(channelID, topicID)
}
