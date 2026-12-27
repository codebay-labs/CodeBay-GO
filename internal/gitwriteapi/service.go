// Package gitwriteapi exposes Git writes over the control plane. Destructive
// operations are planned first and applied with a one-shot token: a client can
// show the impact before anything moves.
package gitwriteapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers the write-side git.* and branches.* methods.
type Service struct {
	writer *gitwrite.Writer
}

// New returns a service, or an error when git is missing.
func New() (*Service, error) {
	writer, err := gitwrite.New()
	if err != nil {
		return nil, err
	}
	return &Service{writer: writer}, nil
}

type pathsParams struct {
	Directory string   `json:"directory"`
	Paths     []string `json:"paths"`
}

// Stage answers git.stage.
func (s *Service) Stage(ctx context.Context, raw json.RawMessage) (any, error) {
	var p pathsParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || len(p.Paths) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and paths are required")
	}
	if err := s.writer.Stage(ctx, p.Directory, p.Paths); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"staged": len(p.Paths)}, nil
}

// Unstage answers git.unstage.
func (s *Service) Unstage(ctx context.Context, raw json.RawMessage) (any, error) {
	var p pathsParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || len(p.Paths) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and paths are required")
	}
	if err := s.writer.Unstage(ctx, p.Directory, p.Paths); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"unstaged": len(p.Paths)}, nil
}

type commitParams struct {
	Directory string `json:"directory"`
	Message   string `json:"message"`
}

// Commit answers git.commit. It commits the index only; the client decides what
// was staged.
func (s *Service) Commit(ctx context.Context, raw json.RawMessage) (any, error) {
	var p commitParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || strings.TrimSpace(p.Message) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and message are required")
	}
	result, err := s.writer.Commit(ctx, p.Directory, p.Message)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

type discardPlanParams struct {
	Directory string   `json:"directory"`
	Paths     []string `json:"paths"`
}

// PlanDiscard answers git.discard.plan.
func (s *Service) PlanDiscard(ctx context.Context, raw json.RawMessage) (any, error) {
	var p discardPlanParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" || len(p.Paths) == 0 {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and paths are required")
	}
	plan, err := s.writer.PlanDiscard(ctx, p.Directory, p.Paths)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

type removeWorktreeParams struct {
	RepositoryRoot string `json:"repository_root"`
	Path           string `json:"path"`
	Force          bool   `json:"force,omitempty"`
}

// PlanRemoveWorktree answers workspaces.remove.plan.
func (s *Service) PlanRemoveWorktree(ctx context.Context, raw json.RawMessage) (any, error) {
	var p removeWorktreeParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.Path == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and path are required")
	}
	plan, err := s.writer.PlanRemoveWorktree(ctx, p.RepositoryRoot, p.Path, p.Force)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

type tokenParams struct {
	Token string `json:"token"`
}

// Apply answers git.plan.apply: one token, one execution.
func (s *Service) Apply(ctx context.Context, raw json.RawMessage) (any, error) {
	var p tokenParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Token == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "token is required")
	}
	result, err := s.writer.Apply(ctx, p.Token)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

type createWorktreeParams struct {
	RepositoryRoot string `json:"repository_root"`
	Path           string `json:"path"`
	Branch         string `json:"branch"`
	StartPoint     string `json:"start_point,omitempty"`
}

// AddWorktree answers workspaces.create.
func (s *Service) AddWorktree(ctx context.Context, raw json.RawMessage) (any, error) {
	var p createWorktreeParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.Path == "" || p.Branch == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root, path and branch are required")
	}
	added, err := s.writer.AddWorktree(ctx, gitwrite.AddWorktreeOptions{
		RepositoryRoot: p.RepositoryRoot,
		Path:           p.Path,
		Branch:         p.Branch,
		StartPoint:     p.StartPoint,
	})
	if err != nil {
		return nil, writeError(err)
	}
	return added, nil
}

type branchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Name           string `json:"name"`
	NewName        string `json:"new_name,omitempty"`
	StartPoint     string `json:"start_point,omitempty"`
}

// CreateBranch answers branches.create.
func (s *Service) CreateBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p branchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.Name == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and name are required")
	}
	if err := s.writer.CreateBranch(ctx, p.RepositoryRoot, p.Name, p.StartPoint); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"created": p.Name}, nil
}

// Checkout answers branches.checkout.
func (s *Service) Checkout(ctx context.Context, raw json.RawMessage) (any, error) {
	var p branchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.Name == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and name are required")
	}
	var startPoint *string
	if p.StartPoint != "" {
		startPoint = &p.StartPoint
	}
	if err := s.writer.Checkout(ctx, p.RepositoryRoot, p.Name, startPoint); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"checkedOut": p.Name}, nil
}

// MergeFastForward answers branches.fastForward.
func (s *Service) MergeFastForward(ctx context.Context, raw json.RawMessage) (any, error) {
	var p branchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.StartPoint == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and start_point are required")
	}
	result, err := s.writer.MergeFastForward(ctx, p.RepositoryRoot, p.StartPoint)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

type renameBranchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Name           string `json:"name"`
	NewName        string `json:"new_name"`
}

// RenameBranch answers branches.rename.
func (s *Service) RenameBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p renameBranchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.Name == "" || p.NewName == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root, name and new_name are required")
	}
	if err := s.writer.RenameBranch(ctx, p.RepositoryRoot, p.Name, p.NewName); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"renamed": p.NewName}, nil
}

type deleteBranchParams struct {
	RepositoryRoot string `json:"repository_root"`
	Name           string `json:"name"`
	Force          bool   `json:"force,omitempty"`
}

// PlanDeleteBranch answers branches.delete.plan: the plan names what is lost if
// the branch is not merged, and Apply needs its token.
func (s *Service) PlanDeleteBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p deleteBranchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" || p.Name == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root and name are required")
	}
	plan, err := s.writer.PlanDeleteBranch(ctx, p.RepositoryRoot, p.Name, p.Force)
	if err != nil {
		return nil, writeError(err)
	}
	return plan, nil
}

type pruneParams struct {
	RepositoryRoot string `json:"repository_root"`
}

// PruneWorktrees answers workspaces.prune: it forgets entries whose directory is
// gone, which is what a hand-deleted checkout leaves behind.
func (s *Service) PruneWorktrees(ctx context.Context, raw json.RawMessage) (any, error) {
	var p pruneParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root is required")
	}
	result, err := s.writer.PruneWorktrees(ctx, p.RepositoryRoot)
	if err != nil {
		return nil, writeError(err)
	}
	return result, nil
}

type fetchParams struct {
	RepositoryRoot string `json:"repository_root"`
}

// Fetch answers branches.fetch: every remote, pruned, which is what the Swift
// path runs and what the "Update" affordance expects to have happened.
func (s *Service) Fetch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p fetchParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.RepositoryRoot == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "repository_root is required")
	}
	if err := s.writer.FetchAll(ctx, p.RepositoryRoot); err != nil {
		return nil, writeError(err)
	}
	return map[string]any{"fetched": p.RepositoryRoot}, nil
}

func decode(raw json.RawMessage, into any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

// writeError maps gitwrite's typed failures onto codes a client acts on: a
// refusal is the user's to resolve, not an internal fault.
func writeError(err error) error {
	var gitErr *gitwrite.Error
	switch {
	case errors.As(err, &gitErr):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", gitErr)
	case errors.Is(err, gitwrite.ErrDirtyWorktree),
		errors.Is(err, gitwrite.ErrConflicted),
		errors.Is(err, gitwrite.ErrUntracked),
		errors.Is(err, gitwrite.ErrNoIdentity),
		errors.Is(err, gitwrite.ErrEmptyMessage),
		errors.Is(err, gitwrite.ErrTokenUnknown),
		errors.Is(err, gitwrite.ErrManagedWorktreeLimit):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	default:
		return err
	}
}

var _ = gitread.FileChange{}
