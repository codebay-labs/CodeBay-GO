package protocol

// IsSSHDataGitRead is the typed SSH data plane allowlist. All other methods
// retain their owning daemon path, including writes and stateful git metadata.
func IsSSHDataGitRead(method string) bool {
	switch method {
	case MethodGitStatus, MethodGitDiff, MethodGitLog, MethodGitGraph, MethodGitBlame, MethodGitShow,
		MethodGitFileHistory, MethodGitFileAtHead, MethodGitUnpushed, MethodGitRemotes, MethodGitTags,
		MethodGitCurrentBranch, MethodBranchesList, MethodGitBranchesContaining, MethodGitConflictVersions,
		MethodWorkspacesList, MethodGitRepos:
		return true
	}
	return false
}
