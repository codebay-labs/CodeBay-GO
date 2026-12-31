package app

import (
	"fmt"
	"os"

	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitwriteapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
)

// registerTestGitRPCs wires the daemon's real git read/write services into the
// in-process test daemon, mirroring the metadata and method set of
// internal/daemoncmd/git_rpc.go so app tests exercise the RPC path.
func registerTestGitRPCs(reg *rpc.Registry) {
	readMeta := func(scope string) rpc.MethodMeta {
		return rpc.ScopedMeta(false, true, scope).HostRouted()
	}
	writeMeta := func() rpc.MethodMeta {
		return rpc.ScopedMeta(true, false, protocol.ScopeGitWrite).HostRouted()
	}

	if writes, err := gitwriteapi.New(); err == nil {
		reg.RegisterWithMeta(protocol.MethodGitStage, writeMeta(), writes.Stage)
		reg.RegisterWithMeta(protocol.MethodGitUnstage, writeMeta(), writes.Unstage)
		reg.RegisterWithMeta(protocol.MethodGitCommit, writeMeta(), writes.Commit)
		reg.RegisterWithMeta(protocol.MethodGitDiscardPlan, writeMeta(), writes.PlanDiscard)
		reg.RegisterWithMeta(protocol.MethodGitCleanPlan, writeMeta(), writes.PlanCleanUntracked)
		reg.RegisterWithMeta(protocol.MethodGitPlanApply, writeMeta(), writes.Apply)
		reg.RegisterWithMeta(protocol.MethodGitResetPlan, writeMeta(), writes.PlanReset)
		reg.RegisterWithMeta(protocol.MethodGitRevertPlan, writeMeta(), writes.PlanRevert)
		reg.RegisterWithMeta(protocol.MethodGitUncommitPlan, writeMeta(), writes.PlanUncommit)
		reg.RegisterWithMeta(protocol.MethodGitCherryPick, writeMeta(), writes.CherryPick)
		reg.RegisterWithMeta(protocol.MethodGitRebaseInteractive, writeMeta(), writes.InteractiveRebase)
		reg.RegisterWithMeta(protocol.MethodGitOperationContinue, writeMeta(), writes.OperationContinue)
		reg.RegisterWithMeta(protocol.MethodGitOperationSkip, writeMeta(), writes.OperationSkip)
		reg.RegisterWithMeta(protocol.MethodGitOperationAbort, writeMeta(), writes.OperationAbort)
		reg.RegisterWithMeta(protocol.MethodGitStashPush, writeMeta(), writes.StashPush)
		reg.RegisterWithMeta(protocol.MethodGitStashPop, writeMeta(), writes.StashPop)
		reg.RegisterWithMeta(protocol.MethodGitStashApply, writeMeta(), writes.StashApply)
		reg.RegisterWithMeta(protocol.MethodGitStashDrop, writeMeta(), writes.StashDrop)
		reg.RegisterWithMeta(protocol.MethodGitPush, writeMeta(), writes.Push)
		reg.RegisterWithMeta(protocol.MethodGitPull, writeMeta(), writes.Pull)
		reg.RegisterWithMeta(protocol.MethodGitTagCreate, writeMeta(), writes.CreateTag)
		reg.RegisterWithMeta(protocol.MethodGitTagDelete, writeMeta(), writes.DeleteTag)
		reg.RegisterWithMeta(protocol.MethodGitUpstreamSet, writeMeta(), writes.SetUpstream)
		reg.RegisterWithMeta(protocol.MethodGitConflictResolve, writeMeta(), writes.ResolveConflict)
		reg.RegisterWithMeta(protocol.MethodGitStagePatch, writeMeta(), writes.StagePatch)
		reg.RegisterWithMeta(protocol.MethodGitRevertPatch, writeMeta(), writes.RevertPatch)

		reg.RegisterWithMeta(protocol.MethodBranchesCreate, writeMeta(), writes.CreateBranch)
		reg.RegisterWithMeta(protocol.MethodBranchesCheckout, writeMeta(), writes.Checkout)
		reg.RegisterWithMeta(protocol.MethodBranchesRename, writeMeta(), writes.RenameBranch)
		reg.RegisterWithMeta(protocol.MethodBranchesFetch, writeMeta(), writes.Fetch)
		reg.RegisterWithMeta(protocol.MethodBranchesDeletePlan, writeMeta(), writes.PlanDeleteBranch)
		reg.RegisterWithMeta(protocol.MethodBranchesFastForward, writeMeta(), writes.MergeFastForward)
		reg.RegisterWithMeta(protocol.MethodBranchesMerge, writeMeta(), writes.Merge)
		reg.RegisterWithMeta(protocol.MethodBranchesRebase, writeMeta(), writes.Rebase)

		reg.RegisterWithMeta(protocol.MethodWorkspacesCreate, writeMeta(), writes.AddWorktree)
		reg.RegisterWithMeta(protocol.MethodWorkspacesRemovePlan, writeMeta(), writes.PlanRemoveWorktree)
		reg.RegisterWithMeta(protocol.MethodWorkspacesPrune, writeMeta(), writes.PruneWorktrees)
		reg.RegisterWithMeta(protocol.MethodGitWorktreeGroupPlan, writeMeta(), writes.PlanWorktreeGroup)
		reg.RegisterWithMeta(protocol.MethodGitWorktreeGroupRemovePlan, writeMeta(), writes.PlanWorktreeGroupRemove)
		reg.RegisterWithMeta(protocol.MethodGitWorktreeGroupRemoveApply, writeMeta(), writes.ApplyWorktreeGroupRemove)
	} else {
		fmt.Fprintln(os.Stderr, "app tests: git writes disabled:", err)
	}

	if git, err := gitapi.New(); err == nil {
		reg.RegisterWithMeta(protocol.MethodGitStatus, readMeta(protocol.ScopeGitRead), git.Status)
		reg.RegisterWithMeta(protocol.MethodGitDiff, readMeta(protocol.ScopeGitRead), git.Diff)
		reg.RegisterWithMeta(protocol.MethodGitLog, readMeta(protocol.ScopeGitRead), git.Log)
		reg.RegisterWithMeta(protocol.MethodGitGraph, readMeta(protocol.ScopeGitRead), git.Graph)
		reg.RegisterWithMeta(protocol.MethodGitBlame, readMeta(protocol.ScopeGitRead), git.Blame)
		reg.RegisterWithMeta(protocol.MethodGitShow, readMeta(protocol.ScopeGitRead), git.Show)
		reg.RegisterWithMeta(protocol.MethodGitFileHistory, readMeta(protocol.ScopeGitRead), git.FileHistory)
		reg.RegisterWithMeta(protocol.MethodGitFileAtHead, readMeta(protocol.ScopeGitRead), git.FileAtHead)
		reg.RegisterWithMeta(protocol.MethodGitUnpushed, readMeta(protocol.ScopeGitRead), git.Unpushed)
		reg.RegisterWithMeta(protocol.MethodGitOperation, readMeta(protocol.ScopeGitRead), git.Operation)
		reg.RegisterWithMeta(protocol.MethodGitRemotes, readMeta(protocol.ScopeGitRead), git.Remotes)
		reg.RegisterWithMeta(protocol.MethodGitStashList, readMeta(protocol.ScopeGitRead), git.StashList)
		reg.RegisterWithMeta(protocol.MethodGitStashFiles, readMeta(protocol.ScopeGitRead), git.StashFiles)
		reg.RegisterWithMeta(protocol.MethodGitTags, readMeta(protocol.ScopeGitRead), git.Tags)
		reg.RegisterWithMeta(protocol.MethodGitCurrentBranch, readMeta(protocol.ScopeGitRead), git.CurrentBranch)
		reg.RegisterWithMeta(protocol.MethodBranchesList, readMeta(protocol.ScopeGitRead), git.Branches)
		reg.RegisterWithMeta(protocol.MethodGitBranchesContaining, readMeta(protocol.ScopeGitRead), git.BranchesContaining)
		reg.RegisterWithMeta(protocol.MethodGitConflictVersions, readMeta(protocol.ScopeGitRead), git.ConflictVersions)

		reg.RegisterWithMeta(protocol.MethodGitRepos, readMeta(protocol.ScopeWorkspaceRead), git.Repos)
		reg.RegisterWithMeta(protocol.MethodWorkspacesList, readMeta(protocol.ScopeWorkspaceRead), git.Worktrees)

		reg.RegisterWithMeta(protocol.MethodGitRun, rpc.LocalOnlyMeta(false, false), git.Run)
	} else {
		fmt.Fprintln(os.Stderr, "app tests: git reads disabled:", err)
	}
}
