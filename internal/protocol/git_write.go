package protocol

import (
	"strings"
	"time"
)

// GitAction names one operation a plan describes.
type GitAction string

const (
	// GitActionDiscard restores paths to HEAD, throwing uncommitted work away.
	GitActionDiscard GitAction = "discard"
	// GitActionClean deletes untracked files and directories from disk.
	GitActionClean GitAction = "clean"
	// GitActionWorktreeRemove deletes a worktree's directory and admin entry.
	GitActionWorktreeRemove GitAction = "worktree.remove"
	// GitActionWorktreeGroupAdd creates one worktree per repository, all or nothing.
	GitActionWorktreeGroupAdd GitAction = "worktree.groupAdd"
	// GitActionBranchDelete deletes a branch ref.
	GitActionBranchDelete GitAction = "branch.delete"
	// GitActionMergeFastForward moves a checkout forward, without a merge commit.
	GitActionMergeFastForward GitAction = "branch.mergeFastForward"
	// GitActionMerge brings a branch into the current checkout, with a merge commit
	// when the histories diverged.
	GitActionMerge GitAction = "branch.merge"
	// GitActionRebase replays the current branch onto another revision.
	GitActionRebase GitAction = "branch.rebase"
	// GitActionPush publishes a branch to a remote.
	GitActionPush GitAction = "network.push"
	// GitActionPull brings a remote branch in.
	GitActionPull GitAction = "network.pull"
	// GitActionOperationContinue resumes a stopped merge, rebase, cherry-pick or revert.
	GitActionOperationContinue GitAction = "operation.continue"
	// GitActionOperationAbort abandons one and returns the worktree to where it started.
	GitActionOperationAbort GitAction = "operation.abort"
	// GitActionOperationSkip drops the commit the operation stopped on and resumes.
	GitActionOperationSkip GitAction = "operation.skip"
	// GitActionCherryPick applies one commit onto the current branch.
	GitActionCherryPick GitAction = "history.cherryPick"
	// GitActionRevert reverses one commit with a new commit.
	GitActionRevert GitAction = "history.revert"
	// GitActionReset moves the branch to another commit, keeping what the mode keeps.
	GitActionReset GitAction = "history.reset"
	// GitActionUncommit undoes the newest commit and keeps its changes staged.
	GitActionUncommit GitAction = "history.uncommit"
	// GitActionStashPush stashes the tracked changes.
	GitActionStashPush GitAction = "stash.push"
	// GitActionStashPop restores the newest stash.
	GitActionStashPop GitAction = "stash.pop"
	// GitActionStashApply applies a stash entry without dropping it.
	GitActionStashApply GitAction = "stash.apply"
	// GitActionStashDrop deletes a stash entry.
	GitActionStashDrop GitAction = "stash.drop"
	// GitActionTagCreate creates a tag, lightweight or annotated.
	GitActionTagCreate GitAction = "tag.create"
	// GitActionTagDelete deletes a tag locally.
	GitActionTagDelete GitAction = "tag.delete"
)

// GitImpact is what a plan says the action would touch.
type GitImpact struct {
	// Branch is HEAD's branch, empty on a detached HEAD.
	Branch     string
	Dirty      bool
	Tracked    int
	Untracked  int
	Conflicted int
	// Paths are the paths the action rewrites or deletes.
	Paths []string
	// Creates are the worktrees and branches the action would add.
	Creates []string
	// WorktreePath and WorktreeBranch name the worktree a removal is about.
	WorktreePath   string
	WorktreeBranch string
	// RunningSessions belongs to the caller: a session holding files open in the
	// worktree is a reason to hesitate, and only the caller can count them.
	RunningSessions int
	// Moves are the refs the action would move, spelled "ref -> target".
	Moves []string
	// LostCommits counts the commits the action would leave unreachable.
	LostCommits int
}

// Total is every changed path the impact counted.
func (i GitImpact) Total() int { return i.Tracked + i.Untracked + i.Conflicted }

// GitCommand is one git invocation a plan would run. It is data, never a shell
// string: the same words reach exec as separate arguments.
type GitCommand struct {
	Dir  string
	Args []string
}

// String renders the command for display only; nothing here is handed to a
// shell.
func (c GitCommand) String() string {
	parts := []string{"git"}
	if c.Dir != "" {
		parts = append(parts, "-C", quoteForDisplay(c.Dir))
	}
	for _, arg := range c.Args {
		parts = append(parts, quoteForDisplay(arg))
	}
	return strings.Join(parts, " ")
}

func quoteForDisplay(arg string) string {
	if arg == "" {
		return "''"
	}
	if strings.ContainsAny(arg, " \t\n\"'$&|;<>()*?[]{}") {
		return "'" + strings.ReplaceAll(arg, "'", "'\\\\''") + "'"
	}
	return arg
}

// GitPlan is a destructive operation described but not performed. Applying it
// needs the token, which is good for exactly one call.
type GitPlan struct {
	Token          string
	Action         GitAction
	RepositoryRoot string
	// Destructive is always true: only operations that can lose work are planned.
	Destructive bool
	Impact      GitImpact
	Commands    []GitCommand
	ExpiresAt   time.Time
}

// GitResult is what applying a plan or running a direct write did.
type GitResult struct {
	Action GitAction
	// Detail is git's own summary text, trimmed; empty for a silent command.
	Detail string
	// Paths are the worktrees or paths the action touched.
	Paths []string
}

// GitCommitResult is what a successful commit published.
type GitCommitResult struct {
	Hash string
	// Summary is git's own first line, e.g. "[main abc1234] add a file".
	Summary string
}

// GitCommitOptions is one commit's message and the flags git offers around it.
type GitCommitOptions struct {
	Message    string
	Amend      bool
	SignOff    bool
	AllowEmpty bool
	// Author overrides the commit author as "Name <email>"; empty keeps the
	// configured identity.
	Author string `json:"author,omitempty"`
}

// GitPushOptions is the refspec and safety level of one push.
type GitPushOptions struct {
	Remote         string
	Branch         string
	TargetBranch   string
	SetUpstream    bool
	ForceWithLease bool
	Tags           bool
}

// GitPullOptions is the remote, refspec and strategy of one pull.
type GitPullOptions struct {
	Remote    string
	Branch    string
	Rebase    bool
	Autostash bool
}

// GitStash is one stash entry.
type GitStash struct {
	// Ref names the entry: "stash@{0}" for the newest.
	Ref     string
	Message string
}

// GitStashPushOptions is what a stash push should keep.
type GitStashPushOptions struct {
	Message string
	// IncludeUntracked keeps untracked files too; the default stash leaves them.
	IncludeUntracked bool
	// Paths restricts the stash to these pathspecs; empty stashes everything.
	Paths []string
}

// GitResetMode is how much of the working tree a reset keeps.
type GitResetMode int

const (
	// GitResetSoft moves HEAD and leaves the index and worktree alone: changes
	// come back staged.
	GitResetSoft GitResetMode = iota
	// GitResetMixed moves HEAD and resets the index, keeping the worktree: changes
	// come back unstaged.
	GitResetMixed
	// GitResetHard moves HEAD and resets the index and worktree: changes are gone.
	GitResetHard
)

// GitRebaseEntry is one line of an interactive rebase plan.
type GitRebaseEntry struct {
	// Action is pick, reword, edit, squash, fixup or drop.
	Action  string `json:"action"`
	Hash    string `json:"hash"`
	Subject string `json:"subject,omitempty"`
	// Message replaces the commit message for reword and squash.
	Message string `json:"message,omitempty"`
}

// GitConflictSide names which side of a conflicted file to keep.
type GitConflictSide int

const (
	// GitConflictOurs keeps the current branch's version.
	GitConflictOurs GitConflictSide = iota
	// GitConflictTheirs keeps the incoming branch's version.
	GitConflictTheirs
)

// GitAddWorktreeOptions is one worktree to add. Path may be empty to let the
// managed location be chosen.
type GitAddWorktreeOptions struct {
	RepositoryRoot string
	Path           string
	Branch         string
	StartPoint     string
}

// GitAddedWorktree is the worktree an add created or reused.
type GitAddedWorktree struct {
	RepositoryRoot string
	Path           string
	Branch         string
	// CreatedBranch reports that the branch did not exist and was created from
	// StartPoint.
	CreatedBranch bool
	// Reused reports that an existing worktree at Path was returned instead of a
	// new one being created.
	Reused bool
}

// GitGroupMember is one repository of a worktree group.
type GitGroupMember struct {
	RepositoryRoot string `json:"repository_root"`
	// Path is where this member's worktree goes; empty means Root/Directory.
	Path string `json:"path,omitempty"`
	// Directory is the leaf name under the group root.
	Directory string `json:"directory,omitempty"`
}

// GitGroupOptions is one worktree group: several repositories on one branch
// under one directory.
type GitGroupOptions struct {
	// Root is the directory the members go under; the caller names it.
	Root       string
	Branch     string
	StartPoint string
	Members    []GitGroupMember
}
