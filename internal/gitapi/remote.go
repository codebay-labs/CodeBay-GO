package gitapi

import (
	"context"
	"encoding/json"
	"path"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// NewRemote shares the typed Git parsers and handlers with the local service,
// but dispatches reads to a host-bound executor and filesystem view.
func NewRemote(run func(context.Context, gitx.Options) (gitx.Output, error), fs gitread.RemoteFS) *Service {
	if run == nil {
		return NewWith(&gitread.Reader{Runner: gitx.Runner{Remote: func(context.Context, gitx.Options) (gitx.Output, error) {
			return gitx.Output{}, protocol.Errorf(protocol.CodeHostUnavailable, "remote Git executor is unavailable")
		}}, RemoteFS: fs})
	}
	return NewWith(&gitread.Reader{Runner: gitx.Runner{Remote: func(ctx context.Context, opt gitx.Options) (gitx.Output, error) {
		output, err := run(ctx, opt)
		if err == nil && output.Truncated && opt.Limit <= 0 {
			return output, protocol.Errorf(protocol.CodePayloadTooLarge, "remote Git response exceeded the output ceiling")
		}
		return output, err
	}}, RemoteFS: fs})
}

// RemoteReadMethod is the explicit typed data-plane allowlist. Stateful reads
// of metadata during operations, stash reads, raw git.run and all writes stay
// on the remote daemon rather than accidentally using a local filesystem.
func RemoteReadMethod(method string) bool { return protocol.IsSSHDataGitRead(method) }

func (s *Service) ReadRemote(ctx context.Context, method string, raw json.RawMessage) (any, bool, error) {
	if !RemoteReadMethod(method) {
		return nil, false, nil
	}
	if s.reader.Runner.Remote == nil {
		return nil, true, protocol.Errorf(protocol.CodeInternal, "remote Git executor is unavailable")
	}
	var handler func(context.Context, json.RawMessage) (any, error)
	switch method {
	case protocol.MethodGitStatus:
		handler = s.Status
	case protocol.MethodGitDiff:
		handler = s.Diff
	case protocol.MethodGitLog:
		handler = s.Log
	case protocol.MethodGitGraph:
		handler = s.Graph
	case protocol.MethodGitBlame:
		handler = s.Blame
	case protocol.MethodGitShow:
		handler = s.Show
	case protocol.MethodGitFileHistory:
		handler = s.FileHistory
	case protocol.MethodGitFileAtHead:
		handler = s.FileAtHead
	case protocol.MethodGitUnpushed:
		handler = s.Unpushed
	case protocol.MethodGitRemotes:
		handler = s.Remotes
	case protocol.MethodGitTags:
		handler = s.Tags
	case protocol.MethodGitCurrentBranch:
		handler = s.CurrentBranch
	case protocol.MethodBranchesList:
		handler = s.Branches
	case protocol.MethodGitBranchesContaining:
		handler = s.BranchesContaining
	case protocol.MethodGitConflictVersions:
		handler = s.ConflictVersions
	case protocol.MethodWorkspacesList:
		handler = s.Worktrees
	case protocol.MethodGitRepos:
		handler = s.Repos
	}
	// Reject caller-controlled option positions before they reach the shared
	// parsers (which historically accepted local Git revision expressions).
	var params struct {
		Revision string   `json:"revision"`
		Commit   string   `json:"commit"`
		Hash     string   `json:"hash"`
		Target   string   `json:"target"`
		Upstream string   `json:"upstream"`
		Paths    []string `json:"paths"`
	}
	if err := decodeParams(raw, &params); err != nil {
		return nil, true, err
	}
	for _, rev := range []string{params.Revision, params.Commit, params.Hash, params.Target, params.Upstream} {
		if rev == "" || (rev == params.Revision && rev == "--all" && (method == protocol.MethodGitLog || method == protocol.MethodGitGraph)) {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(rev), "-") || strings.ContainsAny(rev, "\x00\r\n\t ") {
			return nil, true, protocol.Errorf(protocol.CodeInvalidParams, "invalid Git revision")
		}
	}
	if len(params.Paths) > 128 {
		return nil, true, protocol.Errorf(protocol.CodeInvalidParams, "too many Git paths")
	}
	for _, p := range params.Paths {
		if !safeRemoteRelative(p) {
			return nil, true, protocol.Errorf(protocol.CodeInvalidParams, "invalid Git path")
		}
	}
	result, err := handler(ctx, raw)
	return result, true, err
}

func safeRemoteRelative(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) || path.IsAbs(p) {
		return false
	}
	clean := path.Clean(p)
	return clean != ".." && !strings.HasPrefix(clean, "../")
}

func (s *Service) relativePath(root, p string) (string, error) {
	if s.reader.Runner.Remote == nil {
		return relativePath(root, p)
	}
	p = strings.TrimSpace(p)
	if path.IsAbs(p) {
		prefix := strings.TrimSuffix(root, "/") + "/"
		p = path.Clean(p)
		if !strings.HasPrefix(p, prefix) {
			return "", protocol.Errorf(protocol.CodeInvalidParams, "path is outside the repository")
		}
		p = strings.TrimPrefix(p, prefix)
	}
	if !safeRemoteRelative(p) || path.Clean(p) == "." {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "path is outside the repository")
	}
	return path.Clean(p), nil
}

func (s *Service) currentRemoteBranch(ctx context.Context, dir string) (any, error) {
	out, err := s.reader.Runner.Query(ctx, dir, gitx.TierQuick, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return nil, readError(err)
	}
	branch := strings.TrimSpace(out.Stdout)
	if out.Status == 0 && branch != "" {
		return protocol.GitCurrentBranchResult{Branch: branch, OK: true}, nil
	}
	out, err = s.reader.Runner.Query(ctx, dir, gitx.TierQuick, "rev-parse", "--short=7", "HEAD")
	if err != nil {
		return nil, readError(err)
	}
	branch = strings.TrimSpace(out.Stdout)
	if out.Status == 0 && branch != "" {
		return protocol.GitCurrentBranchResult{Branch: branch, OK: true}, nil
	}
	return protocol.GitCurrentBranchResult{}, nil
}
