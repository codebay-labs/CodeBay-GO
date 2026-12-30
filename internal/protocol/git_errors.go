package protocol

import "errors"

// Machine-readable git refusal reasons carried in Error.Data["reason"].
//
// The error code classifies the refusal (invalid_params, not_found, conflict,
// ...); the reason names the exact condition so a client can decide whether to
// retry with force, ask the user to regenerate a plan, or show a localized
// hint without importing the daemon's write layer.
const (
	GitReasonDirtyWorktree        = "dirty_worktree"
	GitReasonBranchNotMerged      = "branch_not_merged"
	GitReasonMainWorktree         = "main_worktree"
	GitReasonNotAWorktree         = "not_a_worktree"
	GitReasonPathExists           = "path_exists"
	GitReasonManagedWorktreeLimit = "managed_worktree_limit"
	GitReasonConflicted           = "conflicted"
	GitReasonTokenUnknown         = "token_unknown"
	GitReasonTokenExpired         = "token_expired"
	GitReasonUnknownRevision      = "unknown_revision"
	GitReasonInvalidOption        = "invalid_option"
	GitReasonNothingToCommit      = "nothing_to_commit"
	GitReasonNoUpstream           = "no_upstream"
	GitReasonNonFastForward       = "non_fast_forward"
	GitReasonAuthFailed           = "auth_failed"
	GitReasonNetwork              = "network"
	GitReasonFetchFailed          = "fetch_failed"
	GitReasonNoIdentity           = "no_identity"
	GitReasonNoHead               = "no_head"
	GitReasonNotFastForward       = "not_fast_forward"
	GitReasonEmptyMessage         = "empty_message"
	GitReasonUntracked            = "untracked"
	GitReasonNoPaths              = "no_paths"
	GitReasonInvalidPath          = "invalid_path"
	GitReasonNoDirectory          = "no_directory"
	GitReasonInvalidBranch        = "invalid_branch"
	GitReasonNotRepository        = "not_a_repository"
)

// NewGitError builds a git refusal that carries a machine-readable reason.
func NewGitError(code, reason, format string, args ...any) *Error {
	err := Errorf(code, format, args...)
	if reason != "" {
		err.Data = map[string]any{"reason": reason}
	}
	return err
}

// GitErrorReason returns the reason attached by NewGitError, or "" when err is
// not a git protocol error carrying one.
func GitErrorReason(err error) string {
	var pe *Error
	if !errors.As(err, &pe) || pe == nil {
		return ""
	}
	data, ok := pe.Data.(map[string]any)
	if !ok {
		return ""
	}
	reason, _ := data["reason"].(string)
	return reason
}
