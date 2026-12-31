package app

import (
	"context"
	"errors"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// gitGateway is the app's single entry point for daemon Git RPCs. Every call
// carries the execution-side directory plus the remote host (empty for local
// projects), so the same UI code serves local and remote checkouts.
type gitGateway struct {
	a *App
	// host is the SSH destination owning every directory this gateway is used
	// for. Empty means "resolve per call from the directory" (local unless a
	// remote project contains it).
	host string
}

// Default budgets used only when the caller's context carries no deadline.
// Callers that already bound a slow operation keep their own budget.
const (
	// gitDefaultLogLimit matches the daemon's default commit page size.
	gitDefaultLogLimit = 200

	gitQuickTimeout   = 10 * time.Second
	gitReadTimeout    = 30 * time.Second
	gitPatchTimeout   = 90 * time.Second
	gitWriteTimeout   = 2 * time.Minute
	gitNetworkTimeout = 5 * time.Minute
	gitRebaseTimeout  = 3 * time.Minute
)

func (a *App) git() *gitGateway { return &gitGateway{a: a} }

func (a *App) gitForHost(host string) *gitGateway {
	if host == "" {
		return nil
	}
	return &gitGateway{a: a, host: host}
}

func (g *gitGateway) hostForDir(dir string) string {
	if g.host != "" {
		return g.host
	}
	if g.a == nil || dir == "" {
		return ""
	}
	return g.a.remoteRoots.hostFor(dir)
}

// ensureHost brings up the host link before the local daemon routes an RPC to
// it. It is a cheap deduplicated call when the link is already up.
func (g *gitGateway) ensureHost(ctx context.Context, host string) error {
	if host == "" {
		return nil
	}
	if _, err := g.a.ensureRemoteBackendContext(ctx, host); err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) {
			return err
		}
		if ctx.Err() == context.Canceled {
			return ctx.Err()
		}
		return protocol.Errorf(protocol.CodeHostUnavailable, "SSH %s: %v", host, err)
	}
	return nil
}

// call routes one typed RPC. params always carries "directory" and
// "repository_root" (the daemon accepts either), plus "host" for remote
// checkouts.
func (g *gitGateway) call(
	ctx context.Context, budget time.Duration, method, dir string,
	extra map[string]any, out any,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	host := g.hostForDir(dir)
	if isBackgroundGit(ctx) {
		release, err := g.a.gitScanLimits.acquire(ctx, host)
		if err != nil {
			return err
		}
		defer release()
		// A single read should not monopolize the daemon's serialized remote RPC link.
		bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		ctx = bounded
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	if !protocol.IsSSHDataGitRead(method) {
		if err := g.ensureHost(ctx, host); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	params := make(map[string]any, len(extra)+3)
	for k, v := range extra {
		params[k] = v
	}
	if dir != "" {
		params["directory"] = dir
		params["repository_root"] = dir
	}
	if host != "" {
		params["host"] = host
	}

	return g.a.daemonCall(ctx, method, params, out)
}

// gitReasonIs reports whether err is a protocol Git refusal carrying reason.
func gitReasonIs(err error, reason string) bool {
	return err != nil && protocol.GitErrorReason(err) == reason
}

// gitReason returns the machine-readable refusal reason of a Git RPC error.
func gitReason(err error) string { return protocol.GitErrorReason(err) }

// ---------------------------------------------------------------------------
// Reads
// ---------------------------------------------------------------------------

func (g *gitGateway) ReadStatus(ctx context.Context, dir string) (protocol.GitStatus, error) {
	var out protocol.GitStatus
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitStatus, dir, nil, &out)
	return out, err
}

func (g *gitGateway) ReadStatusFast(ctx context.Context, root string) (protocol.GitStatus, error) {
	return g.ReadStatus(ctx, root)
}

func (g *gitGateway) RepositoryRoot(ctx context.Context, dir string) (string, error) {
	status, err := g.ReadStatus(ctx, dir)
	if err != nil {
		return "", err
	}
	root := status.RepositoryRoot
	if root == "" {
		root = dir
	}
	return root, nil
}

func gitAreaName(area protocol.GitArea) string {
	switch area {
	case protocol.GitAreaConflicted:
		return "conflicted"
	case protocol.GitAreaStaged:
		return "staged"
	case protocol.GitAreaUntracked:
		return "untracked"
	default:
		return "unstaged"
	}
}

func (g *gitGateway) FilePatch(
	ctx context.Context, dir string, change protocol.GitFileChange,
) (protocol.GitDiffPatch, error) {
	return g.FilePatchWith(ctx, dir, change, protocol.GitFilePatchOptions{})
}

func (g *gitGateway) FilePatchWith(
	ctx context.Context, dir string, change protocol.GitFileChange, opt protocol.GitFilePatchOptions,
) (protocol.GitDiffPatch, error) {
	extra := map[string]any{"path": change.Path, "area": gitAreaName(change.Area)}
	if change.OriginalPath != "" {
		extra["original_path"] = change.OriginalPath
	}
	if opt.IgnoreWhitespace {
		extra["ignore_whitespace"] = true
	}
	if opt.ContextLines != 0 {
		extra["context_lines"] = opt.ContextLines
	}
	var out protocol.GitDiffPatch
	err := g.call(ctx, gitPatchTimeout, protocol.MethodGitDiff, dir, extra, &out)
	return out, err
}

func (g *gitGateway) CommitPatch(
	ctx context.Context, root, hash, path string,
) (protocol.GitDiffPatch, error) {
	return g.CommitPatchWithOptions(ctx, root, hash, path, protocol.GitFilePatchOptions{})
}

func (g *gitGateway) CommitPatchWithOptions(
	ctx context.Context, root, hash, path string, opt protocol.GitFilePatchOptions,
) (protocol.GitDiffPatch, error) {
	extra := map[string]any{"path": path, "commit": hash}
	if opt.IgnoreWhitespace {
		extra["ignore_whitespace"] = true
	}
	if opt.ContextLines != 0 {
		extra["context_lines"] = opt.ContextLines
	}
	var out protocol.GitDiffPatch
	err := g.call(ctx, gitPatchTimeout, protocol.MethodGitDiff, root, extra, &out)
	return out, err
}

func (g *gitGateway) Worktrees(ctx context.Context, root string) ([]protocol.GitWorktree, error) {
	var out struct {
		Worktrees []protocol.GitWorktree `json:"worktrees"`
	}
	err := g.call(ctx, gitReadTimeout, protocol.MethodWorkspacesList, root, nil, &out)
	return out.Worktrees, err
}

func (g *gitGateway) Branches(ctx context.Context, root, target string) ([]protocol.GitBranch, error) {
	extra := map[string]any{}
	if target != "" {
		extra["target"] = target
	}
	var out struct {
		Branches []protocol.GitBranch `json:"branches"`
	}
	err := g.call(ctx, gitReadTimeout, protocol.MethodBranchesList, root, extra, &out)
	return out.Branches, err
}

func (g *gitGateway) BranchesContaining(
	ctx context.Context, root, hash string,
) ([]string, error) {
	extra := map[string]any{"hash": hash}
	var out protocol.GitBranchesContainingResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitBranchesContaining, root, extra, &out)
	return out.Branches, err
}

func (g *gitGateway) Remotes(ctx context.Context, root string) ([]protocol.GitRemote, error) {
	var out protocol.GitRemotesResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitRemotes, root, nil, &out)
	return out.Remotes, err
}

func (g *gitGateway) Tags(ctx context.Context, root string) ([]protocol.GitTag, error) {
	var out protocol.GitTagsResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitTags, root, nil, &out)
	return out.Tags, err
}

func (g *gitGateway) Blame(ctx context.Context, root, path string) ([]protocol.GitBlameLine, error) {
	extra := map[string]any{"path": path}
	var out protocol.GitBlameResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitBlame, root, extra, &out)
	return out.Lines, err
}

func (g *gitGateway) CommitFiles(
	ctx context.Context, root, hash string,
) ([]protocol.GitCommitFile, error) {
	extra := map[string]any{"hash": hash}
	var out protocol.GitShowResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitShow, root, extra, &out)
	return out.Files, err
}

func (g *gitGateway) Show(ctx context.Context, root, hash string) (protocol.GitCommit, error) {
	extra := map[string]any{"hash": hash}
	var out protocol.GitShowResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitShow, root, extra, &out)
	return out.Commit, err
}

func (g *gitGateway) ConflictVersions(
	ctx context.Context, root, path string,
) (protocol.GitConflictVersions, error) {
	extra := map[string]any{"path": path}
	var out protocol.GitConflictVersions
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitConflictVersions, root, extra, &out)
	return out, err
}

func (g *gitGateway) FileAtHEAD(ctx context.Context, dir, path string) (string, error) {
	extra := map[string]any{"path": path}
	var out protocol.GitFileAtHeadResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitFileAtHead, dir, extra, &out)
	return out.Text, err
}

func (g *gitGateway) Operation(ctx context.Context, root string) (protocol.GitOperation, error) {
	var out protocol.GitOperation
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitOperation, root, nil, &out)
	return out, err
}

func gitLogParams(opt protocol.GitLogOptions) map[string]any {
	extra := map[string]any{}
	if opt.Revision != "" {
		extra["revision"] = opt.Revision
	}
	if opt.Limit > 0 {
		extra["limit"] = opt.Limit
	}
	if opt.Skip > 0 {
		extra["skip"] = opt.Skip
	}
	if len(opt.Paths) > 0 {
		extra["paths"] = opt.Paths
	}
	if opt.Author != "" {
		extra["author"] = opt.Author
	}
	if opt.Grep != "" {
		extra["grep"] = opt.Grep
	}
	if !opt.Since.IsZero() {
		extra["since"] = opt.Since
	}
	if !opt.Until.IsZero() {
		extra["until"] = opt.Until
	}
	if opt.NoMerges {
		extra["no_merges"] = true
	}
	if opt.Regex {
		extra["regex"] = true
	}
	if opt.IgnoreCase {
		extra["ignore_case"] = true
	}
	if opt.Topo {
		extra["topo"] = true
	}
	return extra
}

func (g *gitGateway) Log(
	ctx context.Context, root string, opt protocol.GitLogOptions,
) (protocol.GitLogPage, error) {
	var out protocol.GitLogPage
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitLog, root, gitLogParams(opt), &out)
	return out, err
}

func (g *gitGateway) Graph(
	ctx context.Context, root string, opt protocol.GitLogOptions,
) (protocol.GitGraphResult, error) {
	var out protocol.GitGraphResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitGraph, root, gitLogParams(opt), &out)
	return out, err
}

func (g *gitGateway) FileHistory(
	ctx context.Context, root, path string, limit int,
) ([]protocol.GitCommit, error) {
	extra := map[string]any{"path": path}
	if limit > 0 {
		extra["limit"] = limit
	}
	var out protocol.GitHistoryResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitFileHistory, root, extra, &out)
	return out.Commits, err
}

func (g *gitGateway) Unpushed(
	ctx context.Context, root, upstream string, limit int,
) ([]protocol.GitCommit, error) {
	extra := map[string]any{}
	if upstream != "" {
		extra["upstream"] = upstream
	}
	if limit > 0 {
		extra["limit"] = limit
	}
	var out protocol.GitHistoryResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitUnpushed, root, extra, &out)
	return out.Commits, err
}

func (g *gitGateway) StashList(ctx context.Context, dir string) ([]protocol.GitStash, error) {
	var out protocol.GitStashListResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitStashList, dir, nil, &out)
	return out.Stashes, err
}

func (g *gitGateway) StashFiles(ctx context.Context, dir, ref string) ([]string, error) {
	extra := map[string]any{"ref": ref}
	var out protocol.GitFilesResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitStashFiles, dir, extra, &out)
	return out.Files, err
}

// CurrentBranch asks the daemon for the CHECKED-OUT branch (detached HEAD
// answers a short OID). Non-repositories answer "", false without an error.
func (g *gitGateway) CurrentBranch(ctx context.Context, dir string) (string, bool, error) {
	var out protocol.GitCurrentBranchResult
	err := g.call(ctx, gitQuickTimeout, protocol.MethodGitCurrentBranch, dir, nil, &out)
	if err != nil {
		return "", false, err
	}
	return out.Branch, out.OK, nil
}

// Repos discovers checkouts under directory through the daemon so local and
// remote projects share one scan implementation.
func (g *gitGateway) Repos(
	ctx context.Context, dir string, maxDepth int, custom, ignore []string,
) ([]protocol.GitDiscoveredRepo, error) {
	extra := gitReposRPCParams(dir, maxDepth, custom, ignore)
	var out struct {
		Repos []protocol.GitDiscoveredRepo `json:"repos"`
	}
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitRepos, dir, extra, &out)
	return out.Repos, err
}

// ---------------------------------------------------------------------------
// Writes
// ---------------------------------------------------------------------------

func (g *gitGateway) Stage(ctx context.Context, dir string, paths []string) error {
	return g.call(ctx, gitWriteTimeout, protocol.MethodGitStage, dir,
		map[string]any{"paths": paths}, nil)
}

func (g *gitGateway) Unstage(ctx context.Context, dir string, paths []string) error {
	return g.call(ctx, gitWriteTimeout, protocol.MethodGitUnstage, dir,
		map[string]any{"paths": paths}, nil)
}

func (g *gitGateway) PlanCleanUntracked(
	ctx context.Context, dir string, paths []string,
) (protocol.GitPlan, error) {
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitCleanPlan, dir,
		map[string]any{"paths": paths}, &out)
	return out, err
}

func (g *gitGateway) PlanDiscard(
	ctx context.Context, dir string, paths []string,
) (protocol.GitPlan, error) {
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitDiscardPlan, dir,
		map[string]any{"paths": paths}, &out)
	return out, err
}

func (g *gitGateway) Commit(
	ctx context.Context, dir, message string,
) (protocol.GitCommitResult, error) {
	return g.CommitWith(ctx, dir, protocol.GitCommitOptions{Message: message})
}

func (g *gitGateway) CommitWith(
	ctx context.Context, dir string, opt protocol.GitCommitOptions,
) (protocol.GitCommitResult, error) {
	extra := map[string]any{"message": opt.Message}
	if opt.Amend {
		extra["amend"] = true
	}
	if opt.SignOff {
		extra["sign_off"] = true
	}
	if opt.AllowEmpty {
		extra["allow_empty"] = true
	}
	if opt.Author != "" {
		extra["author"] = opt.Author
	}
	var out protocol.GitCommitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitCommit, dir, extra, &out)
	return out, err
}

func (g *gitGateway) Apply(ctx context.Context, token string) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitPlanApply, "",
		map[string]any{"token": token}, &out)
	return out, err
}

func gitResetModeName(mode protocol.GitResetMode) string {
	switch mode {
	case protocol.GitResetSoft:
		return "soft"
	case protocol.GitResetHard:
		return "hard"
	default:
		return "mixed"
	}
}

func (g *gitGateway) PlanReset(
	ctx context.Context, dir, rev string, mode protocol.GitResetMode,
) (protocol.GitPlan, error) {
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitResetPlan, dir,
		map[string]any{"revision": rev, "mode": gitResetModeName(mode)}, &out)
	return out, err
}

func (g *gitGateway) PlanUncommit(ctx context.Context, dir string) (protocol.GitPlan, error) {
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitUncommitPlan, dir, nil, &out)
	return out, err
}

func (g *gitGateway) PlanRevert(
	ctx context.Context, dir, hash string,
) (protocol.GitPlan, error) {
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitRevertPlan, dir,
		map[string]any{"hash": hash}, &out)
	return out, err
}

func (g *gitGateway) CherryPick(
	ctx context.Context, dir, hash string,
) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitRebaseTimeout, protocol.MethodGitCherryPick, dir,
		map[string]any{"hash": hash}, &out)
	return out, err
}

func gitRebaseEntries(entries []protocol.GitRebaseEntry) []map[string]any {
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		m := map[string]any{"action": e.Action, "hash": e.Hash}
		if e.Subject != "" {
			m["subject"] = e.Subject
		}
		if e.Message != "" {
			m["message"] = e.Message
		}
		out = append(out, m)
	}
	return out
}

func (g *gitGateway) InteractiveRebase(
	ctx context.Context, dir, base string, entries []protocol.GitRebaseEntry,
) error {
	extra := map[string]any{"base": base, "entries": gitRebaseEntries(entries)}
	return g.call(ctx, gitRebaseTimeout, protocol.MethodGitRebaseInteractive, dir, extra, nil)
}

func (g *gitGateway) OperationContinue(
	ctx context.Context, dir, kind string,
) (protocol.GitResult, error) {
	return g.operation(ctx, protocol.MethodGitOperationContinue, dir, kind)
}

func (g *gitGateway) OperationSkip(
	ctx context.Context, dir, kind string,
) (protocol.GitResult, error) {
	return g.operation(ctx, protocol.MethodGitOperationSkip, dir, kind)
}

func (g *gitGateway) OperationAbort(
	ctx context.Context, dir, kind string,
) (protocol.GitResult, error) {
	return g.operation(ctx, protocol.MethodGitOperationAbort, dir, kind)
}

func (g *gitGateway) operation(
	ctx context.Context, method, dir, kind string,
) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, method, dir,
		map[string]any{"kind": kind}, &out)
	return out, err
}

func (g *gitGateway) StashPush(
	ctx context.Context, dir, message string,
) (protocol.GitResult, error) {
	return g.StashPushWith(ctx, dir, protocol.GitStashPushOptions{Message: message})
}

func (g *gitGateway) StashPushWith(
	ctx context.Context, dir string, opt protocol.GitStashPushOptions,
) (protocol.GitResult, error) {
	extra := map[string]any{}
	if opt.Message != "" {
		extra["message"] = opt.Message
	}
	if opt.IncludeUntracked {
		extra["include_untracked"] = true
	}
	if len(opt.Paths) > 0 {
		extra["paths"] = opt.Paths
	}
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitStashPush, dir, extra, &out)
	return out, err
}

func (g *gitGateway) StashPop(ctx context.Context, dir string) (protocol.GitResult, error) {
	return g.stashRef(ctx, protocol.MethodGitStashPop, dir, "")
}

func (g *gitGateway) StashPopRef(
	ctx context.Context, dir, ref string,
) (protocol.GitResult, error) {
	return g.stashRef(ctx, protocol.MethodGitStashPop, dir, ref)
}

func (g *gitGateway) StashApply(
	ctx context.Context, dir, ref string,
) (protocol.GitResult, error) {
	return g.stashRef(ctx, protocol.MethodGitStashApply, dir, ref)
}

func (g *gitGateway) StashDrop(
	ctx context.Context, dir, ref string,
) (protocol.GitResult, error) {
	return g.stashRef(ctx, protocol.MethodGitStashDrop, dir, ref)
}

func (g *gitGateway) stashRef(
	ctx context.Context, method, dir, ref string,
) (protocol.GitResult, error) {
	extra := map[string]any{}
	if ref != "" {
		extra["ref"] = ref
	}
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, method, dir, extra, &out)
	return out, err
}

func (g *gitGateway) Push(
	ctx context.Context, dir string, opt protocol.GitPushOptions,
) (protocol.GitResult, error) {
	extra := map[string]any{}
	if opt.Remote != "" {
		extra["remote"] = opt.Remote
	}
	if opt.Branch != "" {
		extra["branch"] = opt.Branch
	}
	if opt.TargetBranch != "" {
		extra["target_branch"] = opt.TargetBranch
	}
	if opt.SetUpstream {
		extra["set_upstream"] = true
	}
	if opt.ForceWithLease {
		extra["force_with_lease"] = true
	}
	if opt.Tags {
		extra["tags"] = true
	}
	var out protocol.GitResult
	err := g.call(ctx, gitNetworkTimeout, protocol.MethodGitPush, dir, extra, &out)
	return out, err
}

func (g *gitGateway) Pull(
	ctx context.Context, dir string, opt protocol.GitPullOptions,
) (protocol.GitResult, error) {
	extra := map[string]any{}
	if opt.Remote != "" {
		extra["remote"] = opt.Remote
	}
	if opt.Branch != "" {
		extra["branch"] = opt.Branch
	}
	if opt.Rebase {
		extra["rebase"] = true
	}
	if opt.Autostash {
		extra["autostash"] = true
	}
	var out protocol.GitResult
	err := g.call(ctx, gitNetworkTimeout, protocol.MethodGitPull, dir, extra, &out)
	return out, err
}

func (g *gitGateway) CreateTag(
	ctx context.Context, dir, name, revision, message string,
) (protocol.GitResult, error) {
	extra := map[string]any{"name": name}
	if revision != "" {
		extra["revision"] = revision
	}
	if message != "" {
		extra["message"] = message
	}
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitTagCreate, dir, extra, &out)
	return out, err
}

func (g *gitGateway) DeleteTag(ctx context.Context, dir, name string) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitTagDelete, dir,
		map[string]any{"name": name}, &out)
	return out, err
}

func (g *gitGateway) SetUpstream(
	ctx context.Context, dir, remote, branch, localBranch string,
) (protocol.GitResult, error) {
	extra := map[string]any{"remote": remote, "branch": branch}
	if localBranch != "" {
		extra["local_branch"] = localBranch
	}
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitUpstreamSet, dir, extra, &out)
	return out, err
}

func (g *gitGateway) ResolveConflict(
	ctx context.Context, dir, path string, side protocol.GitConflictSide,
) error {
	value := "ours"
	if side == protocol.GitConflictTheirs {
		value = "theirs"
	}
	return g.call(ctx, gitWriteTimeout, protocol.MethodGitConflictResolve, dir,
		map[string]any{"path": path, "side": value}, nil)
}

func (g *gitGateway) StagePatch(
	ctx context.Context, dir string, patch []byte, reverse bool,
) error {
	extra := map[string]any{"patch": string(patch)}
	if reverse {
		extra["reverse"] = true
	}
	return g.call(ctx, gitPatchTimeout, protocol.MethodGitStagePatch, dir, extra, nil)
}

func (g *gitGateway) RevertWorktreePatch(
	ctx context.Context, dir string, patch []byte,
) error {
	return g.call(ctx, gitPatchTimeout, protocol.MethodGitRevertPatch, dir,
		map[string]any{"patch": string(patch)}, nil)
}

func (g *gitGateway) CreateBranch(
	ctx context.Context, root, name, startPoint string,
) error {
	extra := map[string]any{"name": name}
	if startPoint != "" {
		extra["start_point"] = startPoint
	}
	return g.call(ctx, gitWriteTimeout, protocol.MethodBranchesCreate, root, extra, nil)
}

func (g *gitGateway) Checkout(
	ctx context.Context, dir, name string, startPoint *string,
) error {
	extra := map[string]any{"name": name}
	if startPoint != nil && *startPoint != "" {
		extra["start_point"] = *startPoint
	}
	return g.call(ctx, gitWriteTimeout, protocol.MethodBranchesCheckout, dir, extra, nil)
}

func (g *gitGateway) RenameBranch(
	ctx context.Context, root, name, newName string,
) error {
	return g.call(ctx, gitWriteTimeout, protocol.MethodBranchesRename, root,
		map[string]any{"name": name, "new_name": newName}, nil)
}

func (g *gitGateway) PlanDeleteBranch(
	ctx context.Context, root, name string, force bool,
) (protocol.GitPlan, error) {
	extra := map[string]any{"name": name}
	if force {
		extra["force"] = true
	}
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodBranchesDeletePlan, root, extra, &out)
	return out, err
}

func (g *gitGateway) Fetch(ctx context.Context, root, remote, refspec string) error {
	extra := map[string]any{}
	if remote != "" {
		extra["remote"] = remote
	}
	if refspec != "" {
		extra["refspec"] = refspec
	}
	return g.call(ctx, gitNetworkTimeout, protocol.MethodBranchesFetch, root, extra, nil)
}

func (g *gitGateway) FetchAll(ctx context.Context, root string) error {
	return g.Fetch(ctx, root, "", "")
}

func (g *gitGateway) MergeFastForward(
	ctx context.Context, dir, revision string,
) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitNetworkTimeout, protocol.MethodBranchesFastForward, dir,
		map[string]any{"start_point": revision}, &out)
	return out, err
}

func (g *gitGateway) Merge(
	ctx context.Context, dir, revision string,
) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitNetworkTimeout, protocol.MethodBranchesMerge, dir,
		map[string]any{"revision": revision}, &out)
	return out, err
}

func (g *gitGateway) Rebase(
	ctx context.Context, dir, revision string,
) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitRebaseTimeout, protocol.MethodBranchesRebase, dir,
		map[string]any{"revision": revision}, &out)
	return out, err
}

func (g *gitGateway) AddWorktree(
	ctx context.Context, opt protocol.GitAddWorktreeOptions,
) (protocol.GitAddedWorktree, error) {
	extra := map[string]any{}
	if opt.Path != "" {
		extra["path"] = opt.Path
	}
	if opt.Branch != "" {
		extra["branch"] = opt.Branch
	}
	if opt.StartPoint != "" {
		extra["start_point"] = opt.StartPoint
	}
	var out protocol.GitAddedWorktree
	err := g.call(ctx, gitWriteTimeout, protocol.MethodWorkspacesCreate,
		opt.RepositoryRoot, extra, &out)
	return out, err
}

func (g *gitGateway) PlanRemoveWorktree(
	ctx context.Context, root, path string, force bool,
) (protocol.GitPlan, error) {
	extra := map[string]any{"path": path}
	if force {
		extra["force"] = true
	}
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodWorkspacesRemovePlan, root, extra, &out)
	return out, err
}

func (g *gitGateway) PruneWorktrees(ctx context.Context, root string) (protocol.GitResult, error) {
	var out protocol.GitResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodWorkspacesPrune, root, nil, &out)
	return out, err
}

func (g *gitGateway) PlanWorktreeGroup(
	ctx context.Context, opt protocol.GitGroupOptions,
) (protocol.GitPlan, error) {
	members := make([]map[string]any, 0, len(opt.Members))
	for _, m := range opt.Members {
		entry := map[string]any{"repository_root": m.RepositoryRoot}
		if m.Path != "" {
			entry["path"] = m.Path
		}
		if m.Directory != "" {
			entry["directory"] = m.Directory
		}
		members = append(members, entry)
	}
	extra := map[string]any{
		"root":    opt.Root,
		"branch":  opt.Branch,
		"members": members,
	}
	if opt.StartPoint != "" {
		extra["start_point"] = opt.StartPoint
	}
	var out protocol.GitPlan
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitWorktreeGroupPlan, "", extra, &out)
	return out, err
}

func (g *gitGateway) PlanWorktreeGroupRemove(
	ctx context.Context, root string, paths []string, force bool,
) (protocol.GitWorktreeGroupRemovePlanResult, error) {
	extra := map[string]any{"root": root, "paths": paths}
	if force {
		extra["force"] = true
	}
	var out protocol.GitWorktreeGroupRemovePlanResult
	err := g.call(ctx, gitReadTimeout, protocol.MethodGitWorktreeGroupRemovePlan, "", extra, &out)
	return out, err
}

func (g *gitGateway) ApplyWorktreeGroupRemove(
	ctx context.Context, root string, tokens []string,
) (protocol.GitWorktreeGroupRemoveApplyResult, error) {
	extra := map[string]any{"root": root, "tokens": tokens}
	var out protocol.GitWorktreeGroupRemoveApplyResult
	err := g.call(ctx, gitWriteTimeout, protocol.MethodGitWorktreeGroupRemoveApply, "", extra, &out)
	return out, err
}
