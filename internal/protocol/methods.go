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
	// MethodBiliStatus reports Node.js (>= 22) and billion-context installation state on this machine.
	MethodBiliStatus = "bili.status"
	// MethodBiliInstall installs Node.js (>= 22) and billion-context into this machine's managed directory.
	MethodBiliInstall = "bili.install"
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

	// Channel collaboration control-plane RPCs hosted by the local daemon.
	MethodFeishuRPC               = "feishu.rpc"
	MethodFeishuRPCV2             = "feishu.rpc.v2"
	MethodFeishuRPCV3             = "feishu.rpc.v3"
	MethodFeishuRPCV4             = "feishu.rpc.v4"
	MethodChannelsList            = "channels.list"
	MethodChannelsGet             = "channels.get"
	MethodChannelsCreate          = "channels.create"
	MethodChannelsUpdate          = "channels.update"
	MethodChannelsDelete          = "channels.delete"
	MethodChannelsTopicCreate     = "channels.topic.create"
	MethodChannelsTopicUpdate     = "channels.topic.update"
	MethodChannelsTopicDelete     = "channels.topic.delete"
	MethodChannelsTopicClear      = "channels.topic.clear"
	MethodChannelsMemberAdd       = "channels.member.add"
	MethodChannelsMemberUpdate    = "channels.member.update"
	MethodChannelsMemberDelete    = "channels.member.delete"
	MethodChannelsPolicyAdd       = "channels.policy.add"
	MethodChannelsPolicyUpdate    = "channels.policy.update"
	MethodChannelsPolicyRemove    = "channels.policy.remove"
	MethodChannelsMessagesList    = "channels.messages.list"
	MethodChannelsMessagesPage    = "channels.messages.page"
	MethodChannelsSend            = "channels.send"
	MethodChannelsSideStart       = "channels.side.start"
	MethodChannelsSidePoll        = "channels.side.poll"
	MethodChannelsSideCancel      = "channels.side.cancel"
	MethodChannelsSideMetrics     = "channels.side.metrics"
	MethodChannelsEditAndRerun    = "channels.editAndRerun"
	MethodChannelsResend          = "channels.resend"
	MethodChannelsDeleteMessage   = "channels.deleteMessage"
	MethodChannelsCancelTopic     = "channels.cancelTopic"
	MethodChannelsCancelMember    = "channels.cancelMember"
	MethodChannelsPause           = "channels.pause"
	MethodChannelsResetMember     = "channels.resetMember"
	MethodChannelsQueuePromote    = "channels.queue.promote"
	MethodChannelsQueueRemove     = "channels.queue.remove"
	MethodChannelsQueueClear      = "channels.queue.clear"
	MethodChannelsWorkspaceGet    = "channels.workspace.get"
	MethodChannelsCloseNote       = "channels.workspace.closeNote"
	MethodChannelsSearch          = "channels.workspace.search"
	MethodChannelsArtifacts       = "channels.workspace.artifacts"
	MethodChannelsPublishFile     = "channels.workspace.publishFile"
	MethodChannelsReadArtifact    = "channels.workspace.readArtifact"
	MethodChannelsRemoveWorktree  = "channels.workspace.removeWorktree"
	MethodChannelsRuntimeSnapshot = "channels.runtime.snapshot"
	MethodChannelsRemoteStatus    = "channels.remote.status"
	MethodChannelsProfilesList    = "channels.profiles.list"
	MethodChannelsProfilesSave    = "channels.profiles.save"
	MethodChannelsProfilesDelete  = "channels.profiles.delete"
	MethodChannelsKnowledgeList   = "channels.knowledge.list"
	MethodChannelsKnowledgeSave   = "channels.knowledge.save"
	MethodChannelsKnowledgeDelete = "channels.knowledge.delete"
	MethodChannelsKnowledgeSearch = "channels.knowledge.search"
	MethodChannelsArchivesList    = "channels.archives.list"
	MethodChannelsArchiveGet      = "channels.archives.get"
	MethodChannelsArchiveDelete   = "channels.archives.delete"
	MethodChannelsSnapshotList    = "channels.snapshot.list"
	MethodChannelsSnapshotDiff    = "channels.snapshot.diff"
	MethodChannelsSnapshotRevert  = "channels.snapshot.revert"

	MethodSnapshotCapture = "snapshot.capture"
	MethodSnapshotRevert  = "snapshot.revert"
	MethodSnapshotDiff    = "snapshot.diff"

	MethodCronList   = "cron.list"
	MethodCronSave   = "cron.save"
	MethodCronDelete = "cron.delete"
	MethodCronToggle = "cron.toggle"
	MethodCronRunNow = "cron.runNow"
	MethodCronRuns   = "cron.runs"

	MethodAttentionAck = "attention.ack"

	// Android QR pairing lifecycle RPCs hosted by the app-managed local daemon.
	MethodChatPairStart    = "chat.pair.start"
	MethodChatPairSnapshot = "chat.pair.snapshot"
	MethodChatPairRefresh  = "chat.pair.refresh"
	MethodChatPairStop     = "chat.pair.stop"
)
