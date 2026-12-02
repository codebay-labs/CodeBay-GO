// Package gitapi exposes repository reads over the control plane. It holds no
// cache of its own: a read is cheap enough to answer directly, and a stale cache
// would be worse than a slow one.
package gitapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service answers git.* and branches.* methods.
type Service struct {
	reader *gitread.Reader
}

// New returns a service, or an error when git is not installed. A daemon
// without git still serves sessions; only these methods report the failure.
func New() (*Service, error) {
	reader, err := gitread.New()
	if err != nil {
		return nil, err
	}
	return &Service{reader: reader}, nil
}

type directoryParams struct {
	Directory string `json:"directory"`
}

type diffParams struct {
	Directory string `json:"directory"`
	Path      string `json:"path"`
	Staged    bool   `json:"staged,omitempty"`
}

// Status answers git.status: branch and every change row.
func (s *Service) Status(ctx context.Context, raw json.RawMessage) (any, error) {
	var p directoryParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	status, err := s.reader.ReadStatus(ctx, p.Directory)
	if err != nil {
		return nil, gitError(err)
	}
	return status, nil
}

// Diff answers git.diff for one row. Staged selects index-against-HEAD.
func (s *Service) Diff(ctx context.Context, raw json.RawMessage) (any, error) {
	var p diffParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	area := gitread.Unstaged
	if p.Staged {
		area = gitread.Staged
	}
	diff, err := s.reader.FilePatch(ctx, p.Directory, gitread.FileChange{
		Path: p.Path, Area: area, Kind: gitread.Modified,
	})
	if err != nil {
		return nil, gitError(err)
	}
	return diff, nil
}

// Branches answers branches.list.
func (s *Service) Branches(ctx context.Context, raw json.RawMessage) (any, error) {
	var p directoryParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.reader.RepositoryRoot(ctx, p.Directory)
	if err != nil {
		return nil, gitError(err)
	}
	branches, err := s.reader.Branches(ctx, p.Directory, "")
	if err != nil {
		return nil, gitError(err)
	}
	// root and target travel with the table: a client that had to derive them
	// locally would be running the same git logic this method exists to centralise.
	return map[string]any{
		"branches": branches, "count": len(branches),
		"root": root, "target": s.defaultTarget(ctx, root),
	}, nil
}

// defaultTarget is what a new branch starts from; empty when the repository
// names no default, which the client shows as "HEAD".
func (s *Service) defaultTarget(ctx context.Context, root string) string {
	if output, err := s.reader.Runner.Query(ctx, root, gitx.TierQuick,
		"symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil && output.Status == 0 {
		return strings.TrimSpace(output.Stdout)
	}
	for _, candidate := range []string{"origin/main", "origin/master", "main", "master"} {
		if output, err := s.reader.Runner.Query(ctx, root, gitx.TierQuick,
			"rev-parse", "--verify", "--quiet", candidate+"^{commit}"); err == nil && output.Status == 0 {
			return candidate
		}
	}
	return ""
}

// Run answers git.run: one git invocation for a remote client whose parsers
// run on the window but whose repository lives on this machine.
func (s *Service) Run(ctx context.Context, raw json.RawMessage) (any, error) {
	var opts gitx.Options
	if err := decode(raw, &opts); err != nil {
		return nil, err
	}
	if opts.Dir == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	return s.reader.Runner.Run(ctx, opts)
}

// Repos answers git.repos: the directory itself when it is a checkout, plus
// its immediate children that are checkouts — one folder, many projects.
func (s *Service) Repos(ctx context.Context, raw json.RawMessage) (any, error) {
	var p directoryParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	if p.Directory == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	isRepo := func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git"))
		return err == nil
	}
	type repo struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	repos := []repo{}
	if isRepo(p.Directory) {
		repos = append(repos, repo{Path: p.Directory, Name: filepath.Base(p.Directory)})
	}
	// ponytail: one level deep, like openidea's workspace folder; a recursive
	// scan is the upgrade if nested groups ever matter.
	if kids, err := os.ReadDir(p.Directory); err == nil {
		for _, k := range kids {
			if !k.IsDir() || strings.HasPrefix(k.Name(), ".") {
				continue
			}
			child := filepath.Join(p.Directory, k.Name())
			if isRepo(child) {
				repos = append(repos, repo{Path: child, Name: k.Name()})
			}
		}
	}
	return map[string]any{"repos": repos}, nil
}

// Worktrees answers workspaces.list.
func (s *Service) Worktrees(ctx context.Context, raw json.RawMessage) (any, error) {
	var p directoryParams
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	worktrees, err := s.reader.Worktrees(ctx, p.Directory)
	if err != nil {
		return nil, gitError(err)
	}
	return map[string]any{"worktrees": worktrees, "count": len(worktrees)}, nil
}

func decode(raw json.RawMessage, into any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	if v, ok := into.(*directoryParams); ok && v.Directory == "" {
		return protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	if v, ok := into.(*diffParams); ok && (v.Directory == "" || v.Path == "") {
		return protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	return nil
}

// gitError keeps the distinction the client needs: no repository, no git, and
// git refusing are three different messages.
func gitError(err error) error {
	return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
}
