package protocol

import "time"

// Git RPC method names and their request/response DTOs.
//
// Methods already declared in methods.go (git.status, git.diff, git.stage,
// git.unstage, git.commit, branches.list, branches.create, branches.checkout,
// branches.rename, branches.fetch, branches.delete.plan, workspaces.list,
// workspaces.create, workspaces.prune) keep their existing constants there;
// only methods introduced with the Git RPC surface live in this file.

// Git read methods.
const (
	// MethodGitLog reads a page of commit history.
	MethodGitLog = "git.log"
	// MethodGitGraph reads a page of commit history with lane layout rows.
	MethodGitGraph = "git.graph"
	// MethodGitBlame attributes every line of a file to a commit.
	MethodGitBlame = "git.blame"
	// MethodGitShow reads one commit: metadata, changed files and optionally its patch.
	MethodGitShow = "git.show"
	// MethodGitFileHistory reads the commits that touched one file.
	MethodGitFileHistory = "git.fileHistory"
	// MethodGitFileAtHead reads a file's text at HEAD.
	MethodGitFileAtHead = "git.fileAtHead"
	// MethodGitUnpushed reads commits local branches have not pushed.
	MethodGitUnpushed = "git.unpushed"
	// MethodGitOperation reports a merge, rebase, cherry-pick or revert in progress.
	MethodGitOperation = "git.operation"
	// MethodGitRemotes lists configured remotes.
	MethodGitRemotes = "git.remotes"
	// MethodGitStashList lists stash entries.
	MethodGitStashList = "git.stash.list"
	// MethodGitStashFiles lists the files one stash entry touches.
	MethodGitStashFiles = "git.stash.files"
	// MethodGitTags lists tags.
	MethodGitTags = "git.tags"
	// MethodGitCurrentBranch reads the checked-out branch without scanning status.
	MethodGitCurrentBranch = "git.currentBranch"
	// MethodGitBranchesContaining lists branches whose history contains a commit.
	MethodGitBranchesContaining = "git.branches.containing"
	// MethodGitConflictVersions reads the base, ours and theirs sides of a conflict.
	MethodGitConflictVersions = "git.conflict.versions"
	// MethodGitRepos discovers repositories under a project root.
	MethodGitRepos = "git.repos"
	// MethodGitRun is the legacy raw git invocation. It is kept only for local
	// compatibility and is never routed to a remote host or exposed to paired
	// devices; new code must use the dedicated methods.
	MethodGitRun = "git.run"
)

// Git plan and write methods.
const (
	// MethodGitDiscardPlan plans restoring tracked paths to HEAD.
	MethodGitDiscardPlan = "git.discard.plan"
	// MethodGitCleanPlan plans deleting untracked files.
	MethodGitCleanPlan = "git.clean.plan"
	// MethodGitPlanApply applies a previously planned operation by token.
	MethodGitPlanApply = "git.plan.apply"
	// MethodGitResetPlan plans moving HEAD to another commit.
	MethodGitResetPlan = "git.reset.plan"
	// MethodGitRevertPlan plans reverting a commit with a new commit.
	MethodGitRevertPlan = "git.revert.plan"
	// MethodGitUncommitPlan plans undoing the newest commit, keeping its changes staged.
	MethodGitUncommitPlan = "git.uncommit.plan"
	// MethodGitCherryPick applies one commit onto the current branch.
	MethodGitCherryPick = "git.cherry.pick"
	// MethodGitRebaseInteractive replays commits with an interactive plan.
	MethodGitRebaseInteractive = "git.rebase.interactive"
	// MethodGitOperationContinue resumes a stopped merge, rebase, cherry-pick or revert.
	MethodGitOperationContinue = "git.operation.continue"
	// MethodGitOperationSkip skips the commit a stopped operation is on.
	MethodGitOperationSkip = "git.operation.skip"
	// MethodGitOperationAbort abandons a stopped operation.
	MethodGitOperationAbort = "git.operation.abort"
	// MethodGitStashPush stashes changes.
	MethodGitStashPush = "git.stash.push"
	// MethodGitStashPop restores a stash entry and drops it.
	MethodGitStashPop = "git.stash.pop"
	// MethodGitStashApply restores a stash entry without dropping it.
	MethodGitStashApply = "git.stash.apply"
	// MethodGitStashDrop deletes a stash entry.
	MethodGitStashDrop = "git.stash.drop"
	// MethodGitPush pushes a branch to a remote.
	MethodGitPush = "git.push"
	// MethodGitPull pulls a remote branch in.
	MethodGitPull = "git.pull"
	// MethodGitTagCreate creates a tag.
	MethodGitTagCreate = "git.tag.create"
	// MethodGitTagDelete deletes a local tag.
	MethodGitTagDelete = "git.tag.delete"
	// MethodGitUpstreamSet sets a branch's upstream tracking ref.
	MethodGitUpstreamSet = "git.upstream.set"
	// MethodGitConflictResolve resolves one conflicted path to one side.
	MethodGitConflictResolve = "git.conflict.resolve"
	// MethodGitStagePatch stages or un-stages one hunk patch.
	MethodGitStagePatch = "git.stage.patch"
	// MethodGitRevertPatch reverts a hunk patch in the worktree.
	MethodGitRevertPatch = "git.revert.patch"
	// MethodBranchesCreate creates a branch without checking it out.
	MethodBranchesCreate = "branches.create"
	// MethodBranchesFastForward fast-forwards the checkout to a revision.
	MethodBranchesFastForward = "branches.fastForward"
	// MethodBranchesMerge merges a revision into the current checkout.
	MethodBranchesMerge = "branches.merge"
	// MethodBranchesRebase rebases the current branch onto a revision.
	MethodBranchesRebase = "branches.rebase"
	// MethodWorkspacesRemovePlan plans removing one worktree.
	MethodWorkspacesRemovePlan = "workspaces.remove.plan"
	// MethodGitWorktreeGroupPlan plans creating one worktree per repository.
	MethodGitWorktreeGroupPlan = "git.worktree.group.plan"
	// MethodGitWorktreeGroupRemovePlan plans removing every worktree of a group.
	MethodGitWorktreeGroupRemovePlan = "git.worktree.group.remove.plan"
	// MethodGitWorktreeGroupRemoveApply applies all removal plans of a group and
	// removes the empty group directory.
	MethodGitWorktreeGroupRemoveApply = "git.worktree.group.remove.apply"
)

// GitDirectoryParams identifies a repository or working directory. Directory is
// the existing spelling; RepositoryRoot is accepted as an alias so clients can
// use one shape for both read and write calls.
type GitDirectoryParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitStatusResult is the result of git.status.
type GitStatusResult = GitStatus

// GitDiffParams requests a worktree, index, untracked or commit patch.
//
// The legacy form is {directory, path, staged}. New callers may instead name an
// area, request whitespace-insensitive or wider-context diffs, or ask for a
// commit's patch.
type GitDiffParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Path           string `json:"path"`
	// Staged is the legacy spelling for Area "staged".
	Staged bool `json:"staged,omitempty"`
	// Area is unstaged, staged, untracked or conflicted; empty falls back to
	// Staged and then "unstaged".
	Area string `json:"area,omitempty"`
	// Commit, when set, reads the patch of Path inside that commit.
	Commit string `json:"commit,omitempty"`
	// IgnoreWhitespace ignores whitespace-only changes.
	IgnoreWhitespace bool `json:"ignore_whitespace,omitempty"`
	// ContextLines is the number of context lines around each hunk; zero means git's
	// default.
	ContextLines int `json:"context_lines,omitempty"`
	// OriginalPath is the source path of a rename or copy.
	OriginalPath string `json:"original_path,omitempty"`
}

// GitLogParams requests a page of commit history.
type GitLogParams struct {
	Directory      string    `json:"directory,omitempty"`
	RepositoryRoot string    `json:"repository_root,omitempty"`
	Revision       string    `json:"revision,omitempty"`
	Limit          int       `json:"limit,omitempty"`
	Skip           int       `json:"skip,omitempty"`
	Paths          []string  `json:"paths,omitempty"`
	Author         string    `json:"author,omitempty"`
	Grep           string    `json:"grep,omitempty"`
	Since          time.Time `json:"since,omitempty"`
	Until          time.Time `json:"until,omitempty"`
	NoMerges       bool      `json:"no_merges,omitempty"`
	Regex          bool      `json:"regex,omitempty"`
	IgnoreCase     bool      `json:"ignore_case,omitempty"`
	Topo           bool      `json:"topo,omitempty"`
}

// GitGraphResult is the result of git.graph: the page plus its lane layout.
type GitGraphResult struct {
	Commits   []GitCommit   `json:"commits"`
	Rows      []GitGraphRow `json:"rows"`
	HasMore   bool          `json:"has_more"`
	Truncated bool          `json:"truncated"`
}

// GitBlameParams requests the blame of one file. Path may be repository-relative
// or absolute; an absolute path must be inside the repository.
type GitBlameParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Path           string `json:"path"`
}

// GitBlameResult is the result of git.blame.
type GitBlameResult struct {
	Lines []GitBlameLine `json:"lines"`
	Count int            `json:"count"`
}

// GitShowParams requests one commit. Path limits the returned patch to one file;
// IncludePatch asks for the whole-commit patch when Path is empty.
type GitShowParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Hash           string `json:"hash"`
	Path           string `json:"path,omitempty"`
	IncludePatch   bool   `json:"include_patch,omitempty"`
}

// GitShowResult is the result of git.show.
type GitShowResult struct {
	Commit GitCommit       `json:"commit"`
	Files  []GitCommitFile `json:"files"`
	// Patch is the patch of Path when a path was given; nil otherwise.
	Patch *GitDiffPatch `json:"patch,omitempty"`
	// Patches holds one patch per changed file when IncludePatch was requested
	// without a path.
	Patches []GitDiffPatch `json:"patches,omitempty"`
}

// GitRemotesResult is the result of git.remotes.
type GitRemotesResult struct {
	Remotes []GitRemote `json:"remotes"`
	Count   int         `json:"count"`
}

// GitStashListResult is the result of git.stash.list.
type GitStashListResult struct {
	Stashes []GitStash `json:"stashes"`
	Count   int        `json:"count"`
}

// GitTagsResult is the result of git.tags.
type GitTagsResult struct {
	Tags  []GitTag `json:"tags"`
	Count int      `json:"count"`
}

// GitFileHistoryParams requests the commits touching one file.
type GitFileHistoryParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Path           string `json:"path"`
	Limit          int    `json:"limit,omitempty"`
}

// GitHistoryResult is a list of commits with its count.
type GitHistoryResult struct {
	Commits []GitCommit `json:"commits"`
	Count   int         `json:"count"`
}

// GitUnpushedParams requests the commits not yet pushed to upstream.
type GitUnpushedParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	Limit          int    `json:"limit,omitempty"`
}

// GitFileAtHeadParams requests one file's text at HEAD.
type GitFileAtHeadParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Path           string `json:"path"`
}

// GitFileAtHeadResult is the result of git.fileAtHead. Text is empty when the
// file is not in HEAD (a new untracked or staged-only file).
type GitFileAtHeadResult struct {
	Text string `json:"text"`
}

// GitBranchesListParams requests branch rows and their merge status against
// Target (for example "HEAD").
type GitBranchesListParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Target         string `json:"target,omitempty"`
}

// GitBranchesContainingParams requests branches containing Hash.
type GitBranchesContainingParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Hash           string `json:"hash"`
}

// GitBranchesContainingResult is the result of git.branches.containing.
type GitBranchesContainingResult struct {
	Branches []string `json:"branches"`
	Count    int      `json:"count"`
}

// GitCurrentBranchResult is the result of git.currentBranch. OK is false when
// the directory is not a repository; Branch then holds a short detached OID when
// HEAD is detached.
type GitCurrentBranchResult struct {
	Branch string `json:"branch"`
	OK     bool   `json:"ok"`
}

// GitConflictVersionsParams requests the three sides of a conflicted file.
type GitConflictVersionsParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Path           string `json:"path"`
}

// GitStashFilesParams requests the files one stash entry touches.
type GitStashFilesParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Ref            string `json:"ref"`
}

// GitFilesResult is a list of paths.
type GitFilesResult struct {
	Files []string `json:"files"`
	Count int      `json:"count"`
}

// GitReposParams requests repository discovery under a project root.
type GitReposParams struct {
	Directory string   `json:"directory"`
	MaxDepth  int      `json:"maxDepth,omitempty"`
	Repos     []string `json:"repos,omitempty"`
	Ignore    []string `json:"ignore,omitempty"`
}

// GitStageParams requests staging or un-staging paths. The same paths list
// carries single-file and stage-all calls.
type GitStageParams struct {
	Directory      string   `json:"directory,omitempty"`
	RepositoryRoot string   `json:"repository_root,omitempty"`
	Paths          []string `json:"paths"`
}

// GitStagePatchParams requests staging (or un-staging when Reverse is set) one
// hunk patch.
type GitStagePatchParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Patch          string `json:"patch"`
	Reverse        bool   `json:"reverse,omitempty"`
}

// GitRevertPatchParams requests reverting one hunk patch in the worktree.
type GitRevertPatchParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Patch          string `json:"patch"`
}

// GitPatchResult is the result of git.stage.patch and git.revert.patch.
type GitPatchResult struct {
	Applied bool `json:"applied"`
}

// GitCommitParams requests a commit. Message stays required, matching the
// existing git.commit contract.
type GitCommitParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Message        string `json:"message"`
	Amend          bool   `json:"amend,omitempty"`
	SignOff        bool   `json:"sign_off,omitempty"`
	AllowEmpty     bool   `json:"allow_empty,omitempty"`
	// Author overrides the commit author as "Name <email>".
	Author string `json:"author,omitempty"`
}

// GitDiscardPlanParams requests a discard or clean plan for Paths.
type GitDiscardPlanParams struct {
	Directory      string   `json:"directory,omitempty"`
	RepositoryRoot string   `json:"repository_root,omitempty"`
	Paths          []string `json:"paths"`
}

// GitPlanApplyParams requests applying a plan by its single-use token.
type GitPlanApplyParams struct {
	Token string `json:"token"`
}

// GitResetPlanParams requests a reset plan. Mode is soft, mixed or hard; empty
// means mixed.
type GitResetPlanParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Revision       string `json:"revision"`
	Mode           string `json:"mode,omitempty"`
}

// GitRevertPlanParams requests a revert plan for one commit.
type GitRevertPlanParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Hash           string `json:"hash"`
}

// GitUncommitPlanParams requests an uncommit plan.
type GitUncommitPlanParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
}

// GitCherryPickParams requests applying one commit onto the current branch.
type GitCherryPickParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Hash           string `json:"hash"`
}

// GitRebaseInteractiveParams requests an interactive rebase.
type GitRebaseInteractiveParams struct {
	Directory      string           `json:"directory,omitempty"`
	RepositoryRoot string           `json:"repository_root,omitempty"`
	Base           string           `json:"base"`
	Entries        []GitRebaseEntry `json:"entries"`
}

// GitOperationParams names the operation kind for continue, skip or abort.
type GitOperationParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Kind           string `json:"kind"`
}

// GitStashPushParams requests a stash push.
type GitStashPushParams struct {
	Directory        string   `json:"directory,omitempty"`
	RepositoryRoot   string   `json:"repository_root,omitempty"`
	Message          string   `json:"message,omitempty"`
	IncludeUntracked bool     `json:"include_untracked,omitempty"`
	Paths            []string `json:"paths,omitempty"`
}

// GitStashRefParams names a stash entry for pop, apply or drop. Ref is optional
// for pop, where empty pops the newest entry.
type GitStashRefParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Ref            string `json:"ref,omitempty"`
}

// GitPushParams requests a push.
type GitPushParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote,omitempty"`
	Branch         string `json:"branch,omitempty"`
	TargetBranch   string `json:"target_branch,omitempty"`
	SetUpstream    bool   `json:"set_upstream,omitempty"`
	ForceWithLease bool   `json:"force_with_lease,omitempty"`
	Tags           bool   `json:"tags,omitempty"`
}

// GitPullParams requests a pull.
type GitPullParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote,omitempty"`
	Branch         string `json:"branch,omitempty"`
	Rebase         bool   `json:"rebase,omitempty"`
	Autostash      bool   `json:"autostash,omitempty"`
}

// GitTagCreateParams requests creating a tag. Revision empty means HEAD.
type GitTagCreateParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Name           string `json:"name"`
	Revision       string `json:"revision,omitempty"`
	Message        string `json:"message,omitempty"`
}

// GitTagDeleteParams requests deleting a local tag.
type GitTagDeleteParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Name           string `json:"name"`
}

// GitUpstreamSetParams requests setting a branch's upstream. LocalBranch empty
// means the current branch; Branch is the remote branch name.
type GitUpstreamSetParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Remote         string `json:"remote"`
	Branch         string `json:"branch"`
	LocalBranch    string `json:"local_branch,omitempty"`
}

// GitConflictResolveParams requests resolving one conflicted path. Side is
// "ours" or "theirs".
type GitConflictResolveParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Path           string `json:"path"`
	Side           string `json:"side"`
}

// GitConflictResolveResult is the result of git.conflict.resolve.
type GitConflictResolveResult struct {
	Path string `json:"path"`
	Side string `json:"side"`
}

// GitCreateBranchParams requests creating a branch without checking it out.
type GitCreateBranchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Name           string `json:"name"`
	StartPoint     string `json:"start_point,omitempty"`
}

// GitCheckoutParams requests checking out an existing or new branch. StartPoint
// empty means an existing branch (or HEAD when creating from the current tip).
type GitCheckoutParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Name           string `json:"name"`
	StartPoint     string `json:"start_point,omitempty"`
}

// GitRenameBranchParams requests renaming a branch.
type GitRenameBranchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Name           string `json:"name"`
	NewName        string `json:"new_name"`
}

// GitFetchParams requests a fetch. When Remote is set only that remote/refspec
// is fetched; otherwise all remotes are fetched.
type GitFetchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Remote         string `json:"remote,omitempty"`
	Refspec        string `json:"refspec,omitempty"`
}

// GitDeleteBranchParams requests a branch-delete plan.
type GitDeleteBranchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Name           string `json:"name"`
	Force          bool   `json:"force,omitempty"`
}

// GitFastForwardParams requests fast-forwarding the checkout to StartPoint.
// Revision is accepted as an alias for StartPoint.
type GitFastForwardParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	StartPoint     string `json:"start_point"`
	Revision       string `json:"revision,omitempty"`
}

// GitMergeParams requests merging Revision into the current checkout.
type GitMergeParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Revision       string `json:"revision"`
}

// GitRebaseParams requests rebasing the current branch onto Revision.
type GitRebaseParams struct {
	Directory      string `json:"directory,omitempty"`
	RepositoryRoot string `json:"repository_root,omitempty"`
	Revision       string `json:"revision"`
}

// GitAddWorktreeParams requests adding one worktree.
type GitAddWorktreeParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Path           string `json:"path"`
	Branch         string `json:"branch"`
	StartPoint     string `json:"start_point,omitempty"`
}

// GitRemoveWorktreeParams requests a worktree-removal plan.
type GitRemoveWorktreeParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
	Path           string `json:"path"`
	Force          bool   `json:"force,omitempty"`
}

// GitPruneWorktreesParams requests pruning stale worktree entries.
type GitPruneWorktreesParams struct {
	RepositoryRoot string `json:"repository_root"`
	Directory      string `json:"directory,omitempty"`
}

// GitWorktreeGroupPlanParams requests a worktree-group plan.
type GitWorktreeGroupPlanParams struct {
	Root       string           `json:"root"`
	Branch     string           `json:"branch"`
	StartPoint string           `json:"start_point,omitempty"`
	Members    []GitGroupMember `json:"members"`
}

// GitWorktreeGroupRemovePlanParams requests one removal plan per member path.
// Paths are worktree or repository directories; the main repository root is
// resolved for each. Dirty worktrees are planned with force and counted.
type GitWorktreeGroupRemovePlanParams struct {
	Root  string   `json:"root,omitempty"`
	Paths []string `json:"paths"`
	Force bool     `json:"force,omitempty"`
}

// GitWorktreeGroupRemovePlanResult is the result of
// git.worktree.group.remove.plan.
type GitWorktreeGroupRemovePlanResult struct {
	Plans []GitPlan `json:"plans"`
	// Dirty is how many members needed a forced plan because they had uncommitted
	// changes.
	Dirty int    `json:"dirty"`
	Root  string `json:"root,omitempty"`
}

// GitWorktreeGroupRemoveApplyParams applies every member plan and removes the
// empty group directory.
type GitWorktreeGroupRemoveApplyParams struct {
	Root   string   `json:"root,omitempty"`
	Tokens []string `json:"tokens"`
}

// GitWorktreeGroupRemoveApplyResult is the result of
// git.worktree.group.remove.apply.
type GitWorktreeGroupRemoveApplyResult struct {
	Applied     int  `json:"applied"`
	RootRemoved bool `json:"root_removed"`
}
