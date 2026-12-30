// Package gitwriteapi serves the mutating Git RPC surface. Plans are stored in
// the daemon process that created them and applied once by token; conflicts and
// refusals map to stable protocol error codes and reasons so callers do not have
// to import gitwrite sentinels.
package gitwriteapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service wraps the gitwrite.Writer that owns plan tokens and repository gates.
type Service struct {
	writer *gitwrite.Writer
}

// New locates git and builds the write service.
func New() (*Service, error) {
	writer, err := gitwrite.New()
	if err != nil {
		return nil, err
	}
	return &Service{writer: writer}, nil
}

// NewWith builds the service around an existing writer.
func NewWith(writer *gitwrite.Writer) *Service {
	return &Service{writer: writer}
}

func decodeParams(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

// directory picks the working directory from the legacy Directory field and
// its RepositoryRoot alias.
func directory(direct, repositoryRoot string) string {
	if strings.TrimSpace(direct) != "" {
		return strings.TrimSpace(direct)
	}
	return strings.TrimSpace(repositoryRoot)
}

func requiredDirectory(direct, repositoryRoot string) (string, error) {
	dir := directory(direct, repositoryRoot)
	if dir == "" {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	return dir, nil
}

func requirePaths(direct, repositoryRoot string, paths []string) (string, error) {
	dir, err := requiredDirectory(direct, repositoryRoot)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "directory and paths are required")
	}
	return dir, nil
}

// Stage stages the given paths, single files and whole change sets alike.
func (s *Service) Stage(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStageParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requirePaths(p.Directory, p.RepositoryRoot, p.Paths)
	if err != nil {
		return nil, err
	}
	if err := s.writer.Stage(ctx, dir, p.Paths); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"staged": len(p.Paths)}, nil
}

// Unstage removes the given paths from the index.
func (s *Service) Unstage(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStageParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requirePaths(p.Directory, p.RepositoryRoot, p.Paths)
	if err != nil {
		return nil, err
	}
	if err := s.writer.Unstage(ctx, dir, p.Paths); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"unstaged": len(p.Paths)}, nil
}

// Commit commits staged changes. The legacy {directory, message} form keeps
// working; amend, sign_off, allow_empty and author are additive options.
func (s *Service) Commit(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitCommitParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Message) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "a commit needs a message")
	}
	result, err := s.writer.CommitWith(ctx, dir, gitwrite.CommitOptions{
		Message:    p.Message,
		Amend:      p.Amend,
		SignOff:    p.SignOff,
		AllowEmpty: p.AllowEmpty,
		Author:     p.Author,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// PlanDiscard plans restoring tracked paths to HEAD.
func (s *Service) PlanDiscard(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDiscardPlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requirePaths(p.Directory, p.RepositoryRoot, p.Paths)
	if err != nil {
		return nil, err
	}
	plan, err := s.writer.PlanDiscard(ctx, dir, p.Paths)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// PlanCleanUntracked plans deleting untracked paths.
func (s *Service) PlanCleanUntracked(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDiscardPlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requirePaths(p.Directory, p.RepositoryRoot, p.Paths)
	if err != nil {
		return nil, err
	}
	plan, err := s.writer.PlanCleanUntracked(ctx, dir, p.Paths)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// PlanRemoveWorktree plans removing one registered worktree.
func (s *Service) PlanRemoveWorktree(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitRemoveWorktreeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Path) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and path are required")
	}
	plan, err := s.writer.PlanRemoveWorktree(ctx, repo, p.Path, p.Force)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// Apply applies a previously planned operation by its single-use token.
func (s *Service) Apply(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitPlanApplyParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Token) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "token is required")
	}
	result, err := s.writer.Apply(ctx, p.Token)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// PlanReset plans moving HEAD to revision with soft, mixed or hard mode.
func (s *Service) PlanReset(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitResetPlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Revision) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "revision is required")
	}
	mode, err := resetMode(p.Mode)
	if err != nil {
		return nil, err
	}
	plan, err := s.writer.PlanReset(ctx, dir, strings.TrimSpace(p.Revision), mode)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

func resetMode(value string) (gitwrite.ResetMode, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "mixed":
		return gitwrite.ResetMixed, nil
	case "soft":
		return gitwrite.ResetSoft, nil
	case "hard":
		return gitwrite.ResetHard, nil
	default:
		return 0, protocol.Errorf(protocol.CodeInvalidParams,
			"invalid reset mode %q: expected soft, mixed or hard", value)
	}
}

// PlanRevert plans reverting one commit with a new commit.
func (s *Service) PlanRevert(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitRevertPlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Hash) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "hash is required")
	}
	plan, err := s.writer.PlanRevert(ctx, dir, strings.TrimSpace(p.Hash))
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// PlanUncommit plans undoing the newest commit while keeping its changes.
func (s *Service) PlanUncommit(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitUncommitPlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	plan, err := s.writer.PlanUncommit(ctx, dir)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// CherryPick applies one commit onto the current branch. A conflict answers
// conflict; the caller refreshes operation state to draw the stopped pick.
func (s *Service) CherryPick(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitCherryPickParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Hash) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "hash is required")
	}
	result, err := s.writer.CherryPick(ctx, dir, strings.TrimSpace(p.Hash))
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// InteractiveRebase replays commits with an interactive plan.
func (s *Service) InteractiveRebase(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitRebaseInteractiveParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Base) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "base is required")
	}
	if len(p.Entries) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "entries are required")
	}
	if err := s.writer.InteractiveRebase(ctx, dir, strings.TrimSpace(p.Base), p.Entries); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"rebased": true}, nil
}

// OperationContinue resumes a stopped merge, rebase, cherry-pick or revert.
func (s *Service) OperationContinue(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.operation(ctx, raw, "continue")
}

// OperationSkip skips the commit a stopped operation is on.
func (s *Service) OperationSkip(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.operation(ctx, raw, "skip")
}

// OperationAbort abandons a stopped operation.
func (s *Service) OperationAbort(ctx context.Context, raw json.RawMessage) (any, error) {
	return s.operation(ctx, raw, "abort")
}

func (s *Service) operation(ctx context.Context, raw json.RawMessage, step string) (any, error) {
	var p protocol.GitOperationParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(p.Kind))
	if kind == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "kind is required")
	}
	var result gitwrite.Result
	switch step {
	case "continue":
		result, err = s.writer.OperationContinue(ctx, dir, kind)
	case "skip":
		result, err = s.writer.OperationSkip(ctx, dir, kind)
	default:
		result, err = s.writer.OperationAbort(ctx, dir, kind)
	}
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// StashPush stashes working-tree changes.
func (s *Service) StashPush(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStashPushParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	result, err := s.writer.StashPushWith(ctx, dir, gitwrite.StashPushOptions{
		Message:          p.Message,
		IncludeUntracked: p.IncludeUntracked,
		Paths:            p.Paths,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// StashPop restores a stash entry and drops it.
func (s *Service) StashPop(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStashRefParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	var result gitwrite.Result
	if strings.TrimSpace(p.Ref) == "" {
		result, err = s.writer.StashPop(ctx, dir)
	} else {
		result, err = s.writer.StashPopRef(ctx, dir, strings.TrimSpace(p.Ref))
	}
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// StashApply restores a stash entry without dropping it.
func (s *Service) StashApply(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStashRefParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Ref) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "ref is required")
	}
	result, err := s.writer.StashApply(ctx, dir, strings.TrimSpace(p.Ref))
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// StashDrop deletes a stash entry.
func (s *Service) StashDrop(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStashRefParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Ref) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "ref is required")
	}
	result, err := s.writer.StashDrop(ctx, dir, strings.TrimSpace(p.Ref))
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// Push publishes a branch to a remote.
func (s *Service) Push(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitPushParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	result, err := s.writer.Push(ctx, dir, gitwrite.PushOptions{
		Remote:         strings.TrimSpace(p.Remote),
		Branch:         strings.TrimSpace(p.Branch),
		TargetBranch:   strings.TrimSpace(p.TargetBranch),
		SetUpstream:    p.SetUpstream,
		ForceWithLease: p.ForceWithLease,
		Tags:           p.Tags,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// Pull brings a remote branch in.
func (s *Service) Pull(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitPullParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	result, err := s.writer.Pull(ctx, dir, gitwrite.PullOptions{
		Remote:    strings.TrimSpace(p.Remote),
		Branch:    strings.TrimSpace(p.Branch),
		Rebase:    p.Rebase,
		Autostash: p.Autostash,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// CreateTag creates a lightweight tag, or an annotated one when a message is
// given.
func (s *Service) CreateTag(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitTagCreateParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "name is required")
	}
	result, err := s.writer.CreateTag(ctx, dir, strings.TrimSpace(p.Name), strings.TrimSpace(p.Revision), p.Message)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// DeleteTag deletes a local tag.
func (s *Service) DeleteTag(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitTagDeleteParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "name is required")
	}
	result, err := s.writer.DeleteTag(ctx, dir, strings.TrimSpace(p.Name))
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// SetUpstream configures a local branch's upstream tracking ref.
func (s *Service) SetUpstream(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitUpstreamSetParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Remote) == "" || strings.TrimSpace(p.Branch) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "remote and branch are required")
	}
	result, err := s.writer.SetUpstream(ctx, dir, p.Remote, p.Branch, p.LocalBranch)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// ResolveConflict resolves one conflicted path to ours or theirs and stages it.
func (s *Service) ResolveConflict(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitConflictResolveParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Path) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "path is required")
	}
	var side gitwrite.ConflictSide
	switch strings.ToLower(strings.TrimSpace(p.Side)) {
	case "ours":
		side = gitwrite.Ours
	case "theirs":
		side = gitwrite.Theirs
	default:
		return nil, protocol.Errorf(protocol.CodeInvalidParams,
			"invalid side %q: expected ours or theirs", p.Side)
	}
	if err := s.writer.ResolveConflict(ctx, dir, p.Path, side); err != nil {
		return nil, writeError(err)
	}
	return protocol.GitConflictResolveResult{
		Path: p.Path,
		Side: strings.ToLower(strings.TrimSpace(p.Side)),
	}, nil
}

// StagePatch stages (or un-stages when reverse is set) one hunk patch.
func (s *Service) StagePatch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitStagePatchParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Patch) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "patch is required")
	}
	if err := s.writer.StagePatch(ctx, dir, []byte(p.Patch), p.Reverse); err != nil {
		return nil, writeError(err)
	}
	return protocol.GitPatchResult{Applied: true}, nil
}

// RevertPatch reverts one hunk patch in the worktree.
func (s *Service) RevertPatch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitRevertPatchParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Patch) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "patch is required")
	}
	if err := s.writer.RevertWorktreePatch(ctx, dir, []byte(p.Patch)); err != nil {
		return nil, writeError(err)
	}
	return protocol.GitPatchResult{Applied: true}, nil
}

// CreateBranch creates a branch without checking it out.
func (s *Service) CreateBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitCreateBranchParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and name are required")
	}
	if err := s.writer.CreateBranch(ctx, repo, p.Name, p.StartPoint); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"created": p.Name}, nil
}

// Checkout checks out an existing branch or creates one at StartPoint.
func (s *Service) Checkout(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitCheckoutParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and name are required")
	}
	var start *string
	if point := strings.TrimSpace(p.StartPoint); point != "" {
		start = &point
	}
	if err := s.writer.Checkout(ctx, repo, p.Name, start); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"checkedOut": p.Name}, nil
}

// MergeFastForward fast-forwards the checkout to start_point (or its revision
// alias).
func (s *Service) MergeFastForward(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitFastForwardParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	revision := strings.TrimSpace(p.StartPoint)
	if revision == "" {
		revision = strings.TrimSpace(p.Revision)
	}
	if revision == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and start_point are required")
	}
	result, err := s.writer.MergeFastForward(ctx, repo, revision)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// Merge merges revision into the current checkout.
func (s *Service) Merge(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitMergeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Revision) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "revision is required")
	}
	result, err := s.writer.Merge(ctx, dir, strings.TrimSpace(p.Revision))
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// Rebase rebases the current branch onto revision.
func (s *Service) Rebase(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitRebaseParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Revision) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "revision is required")
	}
	result, err := s.writer.Rebase(ctx, dir, strings.TrimSpace(p.Revision))
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// RenameBranch renames a branch.
func (s *Service) RenameBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitRenameBranchParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.NewName) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root, name and new_name are required")
	}
	if err := s.writer.RenameBranch(ctx, repo, p.Name, p.NewName); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"renamed": p.NewName}, nil
}

// PlanDeleteBranch plans deleting a branch; the plan's token applies it.
func (s *Service) PlanDeleteBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDeleteBranchParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Name) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and name are required")
	}
	plan, err := s.writer.PlanDeleteBranch(ctx, repo, p.Name, p.Force)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// PruneWorktrees prunes stale worktree entries.
func (s *Service) PruneWorktrees(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitPruneWorktreesParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	result, err := s.writer.PruneWorktrees(ctx, repo)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

// Fetch fetches one remote/refspec when given, else every remote. The legacy
// shape {repository_root} keeps its {fetched} result.
func (s *Service) Fetch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitFetchParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if remote := strings.TrimSpace(p.Remote); remote != "" {
		if err := s.writer.Fetch(ctx, repo, remote, strings.TrimSpace(p.Refspec)); err != nil {
			return nil, writeError(err)
		}
		return map[string]any{
			"fetched": repo,
			"remote":  remote,
			"refspec": strings.TrimSpace(p.Refspec),
			"remotes": 1,
		}, nil
	}
	if err := s.writer.FetchAll(ctx, repo); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"fetched": repo}, nil
}

// AddWorktree adds one managed worktree.
func (s *Service) AddWorktree(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitAddWorktreeParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	repo, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Path) == "" || strings.TrimSpace(p.Branch) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams,
			"repository_root, path and branch are required")
	}
	added, err := s.writer.AddWorktree(ctx, gitwrite.AddWorktreeOptions{
		RepositoryRoot: repo,
		Path:           p.Path,
		Branch:         p.Branch,
		StartPoint:     p.StartPoint,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return added, nil
}

// PlanWorktreeGroup plans one worktree per repository in an all-or-nothing
// group.
func (s *Service) PlanWorktreeGroup(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitWorktreeGroupPlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Root) == "" || strings.TrimSpace(p.Branch) == "" || len(p.Members) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams,
			"root, branch and members are required")
	}
	plan, err := s.writer.PlanWorktreeGroup(ctx, gitwrite.GroupOptions{
		Root:       p.Root,
		Branch:     p.Branch,
		StartPoint: p.StartPoint,
		Members:    p.Members,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

// PlanWorktreeGroupRemove plans removing every member worktree of a group.
// Each member is planned individually; a dirty member is re-planned with force
// and counted, matching the single-worktree removal flow.
func (s *Service) PlanWorktreeGroupRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitWorktreeGroupRemovePlanParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Paths) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "paths are required")
	}
	result := protocol.GitWorktreeGroupRemovePlanResult{
		Plans: make([]protocol.GitPlan, 0, len(p.Paths)),
		Root:  p.Root,
	}
	for _, path := range p.Paths {
		path = strings.TrimSpace(path)
		if path == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "paths must not be empty")
		}
		repoRoot, err := s.mainWorktreeRoot(ctx, path)
		if err != nil {
			return nil, writeError(err)
		}
		plan, err := s.writer.PlanRemoveWorktree(ctx, repoRoot, path, p.Force)
		if err != nil && !p.Force && errors.Is(err, gitwrite.ErrDirtyWorktree) {
			plan, err = s.writer.PlanRemoveWorktree(ctx, repoRoot, path, true)
			if err == nil {
				result.Dirty++
			}
		}
		if err != nil {
			return nil, writeError(err)
		}
		result.Plans = append(result.Plans, plan)
	}
	return result, nil
}

// mainWorktreeRoot finds the main repository root for a member directory, the
// same way the worktree panel does: git lists the main worktree first.
func (s *Service) mainWorktreeRoot(ctx context.Context, directory string) (string, error) {
	worktrees, err := s.writer.ListWorktrees(ctx, directory)
	if err != nil {
		return "", err
	}
	if len(worktrees) == 0 || strings.TrimSpace(worktrees[0].Path) == "" {
		return "", protocol.Errorf(protocol.CodeInvalidParams,
			"no worktree registered for %q", directory)
	}
	return worktrees[0].Path, nil
}

// ApplyWorktreeGroupRemove applies every member plan token and then removes the
// group directory when it is empty. A directory that still holds files is left
// in place and reported through root_removed=false.
func (s *Service) ApplyWorktreeGroupRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitWorktreeGroupRemoveApplyParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Tokens) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "tokens are required")
	}
	applied := 0
	for _, token := range p.Tokens {
		if strings.TrimSpace(token) == "" {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "tokens must not be empty")
		}
		if _, err := s.writer.Apply(ctx, token); err != nil {
			return nil, writeError(err)
		}
		applied++
	}
	removed := false
	if root := strings.TrimSpace(p.Root); root != "" {
		if err := os.Remove(root); err == nil || errors.Is(err, os.ErrNotExist) {
			removed = true
		}
	}
	return protocol.GitWorktreeGroupRemoveApplyResult{
		Applied:     applied,
		RootRemoved: removed,
	}, nil
}

// writeError maps gitwrite failures to stable protocol codes and reasons while
// keeping git's own message. Sentinel reasons let callers branch (dirty
// worktree, token expired, branch not merged) without importing gitwrite.
func writeError(err error) error {
	if err == nil {
		return nil
	}
	var protocolErr *protocol.Error
	if errors.As(err, &protocolErr) {
		return err
	}
	switch {
	case errors.Is(err, gitread.ErrNotARepository):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonNotRepository, "%v", err)
	case errors.Is(err, gitx.ErrTimeout):
		return protocol.Errorf(protocol.CodeTimeout, "%v", err)
	case errors.Is(err, gitwrite.ErrConflicted),
		errors.Is(err, gitwrite.ErrRebaseConflict),
		errors.Is(err, gitwrite.ErrMergeConflict):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonConflicted, "%v", err)
	case errors.Is(err, gitwrite.ErrDirtyWorktree):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonDirtyWorktree, "%v", err)
	case errors.Is(err, gitwrite.ErrBranchNotMerged):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonBranchNotMerged, "%v", err)
	case errors.Is(err, gitwrite.ErrMainWorktree):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonMainWorktree, "%v", err)
	case errors.Is(err, gitwrite.ErrPathExists):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonPathExists, "%v", err)
	case errors.Is(err, gitwrite.ErrNotFastForward):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonNotFastForward, "%v", err)
	case errors.Is(err, gitwrite.ErrNonFastForward):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonNonFastForward, "%v", err)
	case errors.Is(err, gitwrite.ErrNoUpstream):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonNoUpstream, "%v", err)
	case errors.Is(err, gitwrite.ErrUnknownRevision):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonUnknownRevision, "%v", err)
	case errors.Is(err, gitwrite.ErrAuthFailed):
		return protocol.NewGitError(protocol.CodeUnauthorized,
			protocol.GitReasonAuthFailed, "%v", err)
	case errors.Is(err, gitwrite.ErrNetwork):
		return protocol.NewGitError(protocol.CodeInternal,
			protocol.GitReasonNetwork, "%v", err)
	case errors.Is(err, gitwrite.ErrFetchFailed):
		return protocol.NewGitError(protocol.CodeInternal,
			protocol.GitReasonFetchFailed, "%v", err)
	case errors.Is(err, gitwrite.ErrTokenUnknown):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonTokenUnknown, "%v", err)
	case errors.Is(err, gitwrite.ErrTokenExpired):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonTokenExpired, "%v", err)
	case errors.Is(err, gitwrite.ErrManagedWorktreeLimit):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonManagedWorktreeLimit, "%v", err)
	case errors.Is(err, gitwrite.ErrNotAWorktree):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonNotAWorktree, "%v", err)
	case errors.Is(err, gitwrite.ErrNoDirectory):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonNoDirectory, "%v", err)
	case errors.Is(err, gitwrite.ErrInvalidPath):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonInvalidPath, "%v", err)
	case errors.Is(err, gitwrite.ErrInvalidOption):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonInvalidOption, "%v", err)
	case errors.Is(err, gitwrite.ErrInvalidBranch):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonInvalidBranch, "%v", err)
	case errors.Is(err, gitwrite.ErrEmptyMessage):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonEmptyMessage, "%v", err)
	case errors.Is(err, gitwrite.ErrNoIdentity):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonNoIdentity, "%v", err)
	case errors.Is(err, gitwrite.ErrNoHead):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonNoHead, "%v", err)
	case errors.Is(err, gitwrite.ErrNothingToCommit):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonNothingToCommit, "%v", err)
	case errors.Is(err, gitwrite.ErrUntracked):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonUntracked, "%v", err)
	case errors.Is(err, gitwrite.ErrNoPaths):
		return protocol.NewGitError(protocol.CodeInvalidParams,
			protocol.GitReasonNoPaths, "%v", err)
	}
	// Remaining failures are git command errors that the writer did not
	// classify; keep git's own text and pick a stable code where git's words make
	// the cause unambiguous.
	var commandErr *gitwrite.Error
	if errors.As(err, &commandErr) {
		return classifyCommandError(commandErr)
	}
	return protocol.Errorf(protocol.CodeInternal, "%v", err)
}

func classifyCommandError(err *gitwrite.Error) error {
	text := strings.ToLower(err.Text())
	switch {
	case strings.Contains(text, "not a git repository"):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonNotRepository, "%v", err)
	case strings.Contains(text, "unknown revision"),
		strings.Contains(text, "bad revision"),
		strings.Contains(text, "ambiguous argument"),
		strings.Contains(text, "did not match any file"),
		strings.Contains(text, "not a valid object name"):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonUnknownRevision, "%v", err)
	case strings.Contains(text, "already exists"),
		strings.Contains(text, "already checked out"),
		strings.Contains(text, "already used"):
		return protocol.NewGitError(protocol.CodeConflict,
			protocol.GitReasonPathExists, "%v", err)
	}
	return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
}
