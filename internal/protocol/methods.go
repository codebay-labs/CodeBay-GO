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

	MethodFilesList   = "files.list"
	MethodFilesSearch = "files.search"
	MethodFilesRead   = "files.read"

	MethodSettingsGet     = "settings.get"
	MethodSettingsPatch   = "settings.patch"
	MethodSettingsReplace = "settings.replace"

	MethodAgentsList = "agents.list"
	MethodAgentsScan = "agents.scan"

	MethodAIComplete = "ai.complete"

	MethodAttentionAck = "attention.ack"
)
