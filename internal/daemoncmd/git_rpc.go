package daemoncmd

import (
	"fmt"
	"os"

	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitwriteapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// registerGitRPCs wire the Git read and write method families.
//
// Every method declares its authorization metadata up front: reads are
// non-mutating and idempotent under git:read (repository discovery and the
// worktree table keep workspace:read), writes are mutating, non-idempotent
// under git:write. All of them are HostRouted: the host router strips the host
// parameter and forwards the call to the owning daemon over SSH, so handlers
// never parse host themselves and a paired device without the required scope is
// refused by AuthMiddleware before routing.
//
// The legacy raw git.run stays local-only: arbitrary commands must not become
// reachable through host routing or a paired device. Clients are expected to
// use the typed methods; local IPC callers that still issue git.run keep
// working.
func (h *handler) registerGitRPCs() (gitReads *gitapi.Service, gitWrites *gitwriteapi.Service) {
	readMeta := func(scope string) rpc.MethodMeta {
		return rpc.ScopedMeta(false, true, scope).HostRouted()
	}
	writeMeta := func() rpc.MethodMeta {
		return rpc.ScopedMeta(true, false, protocol.ScopeGitWrite).HostRouted()
	}

	if writes, err := gitwriteapi.New(); err == nil {
		gitWrites = writes
		h.rpc.RegisterWithMeta(protocol.MethodGitStage, writeMeta(), writes.Stage)
		h.rpc.RegisterWithMeta(protocol.MethodGitUnstage, writeMeta(), writes.Unstage)
		h.rpc.RegisterWithMeta(protocol.MethodGitCommit, writeMeta(), writes.Commit)
		h.rpc.RegisterWithMeta(protocol.MethodGitDiscardPlan, writeMeta(), writes.PlanDiscard)
		h.rpc.RegisterWithMeta(protocol.MethodGitCleanPlan, writeMeta(), writes.PlanCleanUntracked)
		h.rpc.RegisterWithMeta(protocol.MethodGitPlanApply, writeMeta(), writes.Apply)
		h.rpc.RegisterWithMeta(protocol.MethodGitResetPlan, writeMeta(), writes.PlanReset)
		h.rpc.RegisterWithMeta(protocol.MethodGitRevertPlan, writeMeta(), writes.PlanRevert)
		h.rpc.RegisterWithMeta(protocol.MethodGitUncommitPlan, writeMeta(), writes.PlanUncommit)
		h.rpc.RegisterWithMeta(protocol.MethodGitCherryPick, writeMeta(), writes.CherryPick)
		h.rpc.RegisterWithMeta(protocol.MethodGitRebaseInteractive, writeMeta(), writes.InteractiveRebase)
		h.rpc.RegisterWithMeta(protocol.MethodGitOperationContinue, writeMeta(), writes.OperationContinue)
		h.rpc.RegisterWithMeta(protocol.MethodGitOperationSkip, writeMeta(), writes.OperationSkip)
		h.rpc.RegisterWithMeta(protocol.MethodGitOperationAbort, writeMeta(), writes.OperationAbort)
		h.rpc.RegisterWithMeta(protocol.MethodGitStashPush, writeMeta(), writes.StashPush)
		h.rpc.RegisterWithMeta(protocol.MethodGitStashPop, writeMeta(), writes.StashPop)
		h.rpc.RegisterWithMeta(protocol.MethodGitStashApply, writeMeta(), writes.StashApply)
		h.rpc.RegisterWithMeta(protocol.MethodGitStashDrop, writeMeta(), writes.StashDrop)
		h.rpc.RegisterWithMeta(protocol.MethodGitPush, writeMeta(), writes.Push)
		h.rpc.RegisterWithMeta(protocol.MethodGitPull, writeMeta(), writes.Pull)
		h.rpc.RegisterWithMeta(protocol.MethodGitTagCreate, writeMeta(), writes.CreateTag)
		h.rpc.RegisterWithMeta(protocol.MethodGitTagDelete, writeMeta(), writes.DeleteTag)
		h.rpc.RegisterWithMeta(protocol.MethodGitUpstreamSet, writeMeta(), writes.SetUpstream)
		h.rpc.RegisterWithMeta(protocol.MethodGitConflictResolve, writeMeta(), writes.ResolveConflict)
		h.rpc.RegisterWithMeta(protocol.MethodGitStagePatch, writeMeta(), writes.StagePatch)
		h.rpc.RegisterWithMeta(protocol.MethodGitRevertPatch, writeMeta(), writes.RevertPatch)

		h.rpc.RegisterWithMeta(protocol.MethodBranchesCreate, writeMeta(), writes.CreateBranch)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesCheckout, writeMeta(), writes.Checkout)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesRename, writeMeta(), writes.RenameBranch)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesFetch, writeMeta(), writes.Fetch)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesDeletePlan, writeMeta(), writes.PlanDeleteBranch)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesFastForward, writeMeta(), writes.MergeFastForward)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesMerge, writeMeta(), writes.Merge)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesRebase, writeMeta(), writes.Rebase)

		h.rpc.RegisterWithMeta(protocol.MethodWorkspacesCreate, writeMeta(), writes.AddWorktree)
		h.rpc.RegisterWithMeta(protocol.MethodWorkspacesRemovePlan, writeMeta(), writes.PlanRemoveWorktree)
		h.rpc.RegisterWithMeta(protocol.MethodWorkspacesPrune, writeMeta(), writes.PruneWorktrees)
		h.rpc.RegisterWithMeta(protocol.MethodGitWorktreeGroupPlan, writeMeta(), writes.PlanWorktreeGroup)
		h.rpc.RegisterWithMeta(protocol.MethodGitWorktreeGroupRemovePlan, writeMeta(), writes.PlanWorktreeGroupRemove)
		h.rpc.RegisterWithMeta(protocol.MethodGitWorktreeGroupRemoveApply, writeMeta(), writes.ApplyWorktreeGroupRemove)
	} else {
		fmt.Fprintln(os.Stderr, "daemon: git writes disabled:", err)
	}

	if git, err := gitapi.New(); err == nil {
		gitReads = git
		h.rpc.RegisterWithMeta(protocol.MethodGitStatus, readMeta(protocol.ScopeGitRead), git.Status)
		h.rpc.RegisterWithMeta(protocol.MethodGitDiff, readMeta(protocol.ScopeGitRead), git.Diff)
		h.rpc.RegisterWithMeta(protocol.MethodGitLog, readMeta(protocol.ScopeGitRead), git.Log)
		h.rpc.RegisterWithMeta(protocol.MethodGitGraph, readMeta(protocol.ScopeGitRead), git.Graph)
		h.rpc.RegisterWithMeta(protocol.MethodGitBlame, readMeta(protocol.ScopeGitRead), git.Blame)
		h.rpc.RegisterWithMeta(protocol.MethodGitShow, readMeta(protocol.ScopeGitRead), git.Show)
		h.rpc.RegisterWithMeta(protocol.MethodGitFileHistory, readMeta(protocol.ScopeGitRead), git.FileHistory)
		h.rpc.RegisterWithMeta(protocol.MethodGitFileAtHead, readMeta(protocol.ScopeGitRead), git.FileAtHead)
		h.rpc.RegisterWithMeta(protocol.MethodGitUnpushed, readMeta(protocol.ScopeGitRead), git.Unpushed)
		h.rpc.RegisterWithMeta(protocol.MethodGitOperation, readMeta(protocol.ScopeGitRead), git.Operation)
		h.rpc.RegisterWithMeta(protocol.MethodGitRemotes, readMeta(protocol.ScopeGitRead), git.Remotes)
		h.rpc.RegisterWithMeta(protocol.MethodGitStashList, readMeta(protocol.ScopeGitRead), git.StashList)
		h.rpc.RegisterWithMeta(protocol.MethodGitStashFiles, readMeta(protocol.ScopeGitRead), git.StashFiles)
		h.rpc.RegisterWithMeta(protocol.MethodGitTags, readMeta(protocol.ScopeGitRead), git.Tags)
		h.rpc.RegisterWithMeta(protocol.MethodGitCurrentBranch, readMeta(protocol.ScopeGitRead), git.CurrentBranch)
		h.rpc.RegisterWithMeta(protocol.MethodBranchesList, readMeta(protocol.ScopeGitRead), git.Branches)
		h.rpc.RegisterWithMeta(protocol.MethodGitBranchesContaining, readMeta(protocol.ScopeGitRead), git.BranchesContaining)
		h.rpc.RegisterWithMeta(protocol.MethodGitConflictVersions, readMeta(protocol.ScopeGitRead), git.ConflictVersions)

		// Repository discovery and the worktree table describe the workspace
		// layout, so they keep workspace:read like workspaces.list always had.
		h.rpc.RegisterWithMeta(protocol.MethodGitRepos, readMeta(protocol.ScopeWorkspaceRead), git.Repos)
		h.rpc.RegisterWithMeta(protocol.MethodWorkspacesList, readMeta(protocol.ScopeWorkspaceRead), git.Worktrees)

		// The legacy raw git command is local-only and never host-routed.
		h.rpc.RegisterWithMeta(protocol.MethodGitRun, rpc.LocalOnlyMeta(false, false), git.Run)
	} else {
		fmt.Fprintln(os.Stderr, "daemon: git reads disabled:", err)
	}
	return gitReads, gitWrites
}
