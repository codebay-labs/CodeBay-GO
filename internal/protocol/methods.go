package protocol

// Control-plane method names, grouped by domain. They stay plain strings because
// Swift and TypeScript clients send the same values.
const (
	MethodPing    = "ping"
	MethodVersion = "version"

	MethodProjectsList     = "projects.list"
	MethodProjectsAdd      = "projects.add"
	MethodProjectsRemove   = "projects.remove"
	MethodProjectsRename   = "projects.rename"
	MethodProjectsRelocate = "projects.relocate"
	MethodProjectsTouch    = "projects.touch"
	MethodProjectsSetGroup = "projects.setGroupPath"

	MethodSessionsList    = "sessions.list"
	MethodSessionsSearch  = "sessions.search"
	MethodSessionsArchive = "sessions.archive"

	MethodTabsList            = "tabs.list"
	MethodTabsSave            = "tabs.save"
	MethodTabsRemoveWorkspace = "tabs.removeWorkspace"

	MethodWorkspacesList   = "workspaces.list"
	MethodWorkspacesCreate = "workspaces.create"
	MethodWorkspacesPrune  = "workspaces.prune"

	MethodBranchesList       = "branches.list"
	MethodBranchesCheckout   = "branches.checkout"
	MethodBranchesRename     = "branches.rename"
	MethodBranchesFetch      = "branches.fetch"
	MethodBranchesDeletePlan = "branches.delete.plan"

	MethodGitStatus  = "git.status"
	MethodGitDiff    = "git.diff"
	MethodGitStage   = "git.stage"
	MethodGitUnstage = "git.unstage"
	MethodGitCommit  = "git.commit"

	MethodFilesList    = "files.list"
	MethodFilesListDir = "files.listDir"
	MethodFilesSearch  = "files.search"
	MethodFilesRead    = "files.read"
	MethodFilesWrite   = "files.write"
	MethodFilesStat    = "files.stat"
	MethodFilesRemove  = "files.remove"
	MethodFilesRename  = "files.rename"
	MethodFilesMkdir   = "files.mkdir"
	MethodFilesCopy    = "files.copy"

	MethodSettingsGet     = "settings.get"
	MethodSettingsPatch   = "settings.patch"
	MethodSettingsReplace = "settings.replace"

	MethodAgentsList    = "agents.list"
	MethodAgentsScan    = "agents.scan"
	MethodAgentsResolve = "agents.resolve"
	// MethodSkillsList discovers the skills an agent can invoke on this machine.
	MethodSkillsList = "skills.list"

	// ACP agent sessions: the conversation itself, not a terminal running the
	// agent's CLI.
	MethodAgentStart       = "agent.start"
	MethodAgentPrompt      = "agent.prompt"
	MethodAgentApprove     = "agent.approve"
	MethodAgentCancel      = "agent.cancel"
	MethodAgentClose       = "agent.close"
	MethodAgentList        = "agent.list"
	MethodAgentSetConfig   = "agent.setConfig"
	MethodAgentAutoApprove = "agent.autoApprove"
	// MethodAgentSetPolicies swaps a live session's prohibitions: a rule change
	// must reach the next turn without discarding the conversation.
	MethodAgentSetPolicies = "agent.setPolicies"
	MethodAgentPendingPerm = "agent.pendingPermission"
	MethodAgentQueue       = "agent.queue"
	MethodAgentSteer       = "agent.steer"
	MethodAgentElicit      = "agent.elicit"
	MethodAgentStderr      = "agent.stderr"
	MethodAgentRevert      = "agent.revert"
	MethodAgentTurnDiff    = "agent.turnDiff"

	MethodAIComplete = "ai.complete"

	MethodQuotaSnapshot = "quota.snapshot"
	MethodQuotaTest     = "quota.test"

	// MethodVerifyRun runs a topic's acceptance check on this machine.
	MethodVerifyRun = "verify.run"

	MethodAttentionAck = "attention.ack"
)
