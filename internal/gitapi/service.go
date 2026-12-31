// Package gitapi serves the read-only Git RPC surface. Every handler resolves
// the repository on the machine that runs the daemon, so local and routed calls
// return the same DTOs and error codes.
package gitapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitlog"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Service holds the readers the git.* read handlers share. The writer is used
// only for the read-only stash listing, which lives beside stash mutations.
type Service struct {
	reader *gitread.Reader
	writer *gitwrite.Writer
	log    *gitlog.Reader
}

// New locates git and builds the read service.
func New() (*Service, error) {
	reader, err := gitread.New()
	if err != nil {
		return nil, err
	}
	runner := reader.Runner
	return &Service{
		reader: reader,
		writer: &gitwrite.Writer{Runner: runner},
		log:    &gitlog.Reader{Runner: runner},
	}, nil
}

// NewWith builds the service around an existing reader, so a caller that
// already holds a configured runner (tests, a shared daemon) does not need a
// second git lookup.
func NewWith(reader *gitread.Reader) *Service {
	runner := reader.Runner
	return &Service{
		reader: reader,
		writer: &gitwrite.Writer{Runner: runner},
		log:    &gitlog.Reader{Runner: runner},
	}
}

// decodeParams reads one JSON-RPC params object into dst, with the same
// messages the pre-Phase-3 handlers returned for empty or malformed params.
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

// gitDirectory picks the working directory from the legacy Directory field and
// its RepositoryRoot alias.
func gitDirectory(directory, repositoryRoot string) string {
	if strings.TrimSpace(directory) != "" {
		return strings.TrimSpace(directory)
	}
	return strings.TrimSpace(repositoryRoot)
}

func requiredDirectory(directory, repositoryRoot string) (string, error) {
	dir := gitDirectory(directory, repositoryRoot)
	if dir == "" {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	return dir, nil
}

// repositoryRoot resolves the working tree top level for a directory that may
// be a monorepo subdirectory.
func (s *Service) repositoryRoot(
	ctx context.Context, directory, repositoryRoot string,
) (string, error) {
	dir, err := requiredDirectory(directory, repositoryRoot)
	if err != nil {
		return "", err
	}
	root, err := s.reader.RepositoryRoot(ctx, dir)
	if err != nil {
		return "", readError(err)
	}
	return root, nil
}

// relativePath turns a repository-relative or absolute path into a slash path
// relative to root and refuses paths that escape it.
func relativePath(root, path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "path is required")
	}
	if filepath.IsAbs(path) {
		rel, err := relativeToRoot(root, path)
		if err != nil {
			return "", protocol.Errorf(protocol.CodeInvalidParams, "path is outside the repository")
		}
		path = rel
	}
	path = filepath.ToSlash(path)
	if path == "" || path == "." || path == ".." || strings.HasPrefix(path, "../") {
		return "", protocol.Errorf(protocol.CodeInvalidParams, "path is outside the repository")
	}
	return path, nil
}

// relativeToRoot computes a path relative to root across symlinked temp
// directories: on some systems (for example macOS /var) the directory a client
// passes and the canonical root git reports differ only by a symlink.
func relativeToRoot(root, path string) (string, error) {
	if rel, err := filepath.Rel(root, path); err == nil && !escapesRelative(rel) {
		return rel, nil
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		parent, parentErr := filepath.EvalSymlinks(filepath.Dir(path))
		if parentErr != nil {
			return "", err
		}
		resolvedPath = filepath.Join(parent, filepath.Base(path))
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil {
		return "", err
	}
	return rel, nil
}

func escapesRelative(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isHexHash(value string) bool {
	if len(value) < 4 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

// Status is git.status: the branch, repository root and every change row,
// counted, exactly as the workbench scan expects.
func (s *Service) Status(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	status, err := s.reader.ReadStatus(ctx, dir)
	if err != nil {
		return nil, readError(err)
	}
	return status, nil
}

// Diff is git.diff. The legacy {directory, path, staged} form keeps working;
// callers may add area, ignore_whitespace, context_lines, original_path or a
// commit hash to read one file's patch inside a commit.
func (s *Service) Diff(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDiffParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Path) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory and path are required")
	}
	opt := protocol.GitFilePatchOptions{
		IgnoreWhitespace: p.IgnoreWhitespace,
		ContextLines:     p.ContextLines,
	}
	if strings.TrimSpace(p.Commit) != "" {
		root, err := s.reader.RepositoryRoot(ctx, dir)
		if err != nil {
			return nil, readError(err)
		}
		rel, err := s.relativePath(root, p.Path)
		if err != nil {
			return nil, err
		}
		patch, err := s.reader.CommitPatchWithOptions(ctx, root, strings.TrimSpace(p.Commit), rel, opt)
		if err != nil {
			return nil, readError(err)
		}
		return patch, nil
	}
	area, err := diffArea(p.Staged, p.Area)
	if err != nil {
		return nil, err
	}
	if s.reader.Runner.Remote != nil {
		root, err := s.reader.RepositoryRoot(ctx, dir)
		if err != nil {
			return nil, readError(err)
		}
		p.Path, err = s.relativePath(root, p.Path)
		if err != nil {
			return nil, err
		}
		if p.OriginalPath != "" {
			p.OriginalPath, err = s.relativePath(root, p.OriginalPath)
			if err != nil {
				return nil, err
			}
		}
		dir = root
	}
	change := gitread.FileChange{
		Path:         p.Path,
		OriginalPath: p.OriginalPath,
		Kind:         gitread.Modified,
		Area:         area,
	}
	patch, err := s.reader.FilePatchWith(ctx, dir, change, opt)
	if err != nil {
		return nil, readError(err)
	}
	return patch, nil
}

func diffArea(staged bool, area string) (gitread.Area, error) {
	value := strings.ToLower(strings.TrimSpace(area))
	if value == "" {
		if staged {
			return gitread.Staged, nil
		}
		return gitread.Unstaged, nil
	}
	switch value {
	case "staged", "index":
		return gitread.Staged, nil
	case "unstaged", "worktree":
		return gitread.Unstaged, nil
	case "untracked":
		return gitread.UntrackedArea, nil
	case "conflicted", "conflict":
		return gitread.Conflicted, nil
	default:
		return 0, protocol.Errorf(protocol.CodeInvalidParams,
			"invalid area %q: expected unstaged, staged, untracked or conflicted", area)
	}
}

// Log is git.log: one page of history, newest first.
func (s *Service) Log(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitLogParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	page, err := s.log.Log(ctx, root, logOptions(p))
	if err != nil {
		return nil, readError(err)
	}
	return page, nil
}

func logOptions(p protocol.GitLogParams) protocol.GitLogOptions {
	return protocol.GitLogOptions{
		Revision:   p.Revision,
		Limit:      p.Limit,
		Skip:       p.Skip,
		Paths:      p.Paths,
		Author:     p.Author,
		Grep:       p.Grep,
		Since:      p.Since,
		Until:      p.Until,
		NoMerges:   p.NoMerges,
		Regex:      p.Regex,
		IgnoreCase: p.IgnoreCase,
		Topo:       p.Topo,
	}
}

// Graph is git.graph: the same page as git.log plus the lane layout rows.
func (s *Service) Graph(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitLogParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	page, err := s.log.Log(ctx, root, logOptions(p))
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitGraphResult{
		Commits:   page.Commits,
		Rows:      protocol.GitLanes(page.Commits),
		HasMore:   page.HasMore,
		Truncated: page.Truncated,
	}, nil
}

// Blame is git.blame: per-line attribution for one file.
func (s *Service) Blame(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitBlameParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	rel, err := s.relativePath(root, p.Path)
	if err != nil {
		return nil, err
	}
	lines, err := s.reader.Blame(ctx, root, rel)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitBlameResult{Lines: lines, Count: len(lines)}, nil
}

// Show is git.show: one commit's metadata, changed files and, when asked, its
// patch. Symbolic revisions such as HEAD are resolved; object names that do
// not name a commit answer not_found.
func (s *Service) Show(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitShowParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	hash := strings.TrimSpace(p.Hash)
	if hash == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "hash is required")
	}
	if strings.HasPrefix(hash, "-") || strings.ContainsAny(hash, " \t\r\n") {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "invalid commit hash %q", hash)
	}
	resolved := hash
	if !isHexHash(hash) {
		output, queryErr := s.reader.Runner.Query(ctx, root, gitx.TierQuick,
			"rev-parse", "--verify", "--quiet", hash+"^{commit}")
		if queryErr != nil {
			return nil, readError(queryErr)
		}
		resolved = strings.TrimSpace(output.Stdout)
		if output.Status != 0 || resolved == "" {
			return nil, protocol.NewGitError(protocol.CodeNotFound,
				protocol.GitReasonUnknownRevision, "unknown revision %q", hash)
		}
	}
	commit, err := s.log.Show(ctx, root, resolved)
	if err != nil {
		return nil, readError(err)
	}
	files, err := s.reader.CommitFiles(ctx, root, resolved)
	if err != nil {
		return nil, readError(err)
	}
	result := protocol.GitShowResult{Commit: commit, Files: files}
	if strings.TrimSpace(p.Path) != "" {
		rel, err := s.relativePath(root, p.Path)
		if err != nil {
			return nil, err
		}
		patch, err := s.reader.CommitPatch(ctx, root, resolved, rel)
		if err != nil {
			return nil, readError(err)
		}
		result.Patch = &patch
		return result, nil
	}
	if p.IncludePatch {
		patches := make([]protocol.GitDiffPatch, 0, len(files))
		for _, file := range files {
			patch, err := s.reader.CommitPatch(ctx, root, resolved, file.Path)
			if err != nil {
				return nil, readError(err)
			}
			patches = append(patches, patch)
		}
		result.Patches = patches
	}
	return result, nil
}

// FileHistory is git.fileHistory: commits that touched one file, following
// renames.
func (s *Service) FileHistory(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitFileHistoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	rel, err := s.relativePath(root, p.Path)
	if err != nil {
		return nil, err
	}
	commits, err := s.log.FileHistory(ctx, root, rel, p.Limit)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitHistoryResult{Commits: commits, Count: len(commits)}, nil
}

// FileAtHead is git.fileAtHead: a file's text at HEAD, or empty for a path new
// in the working tree.
func (s *Service) FileAtHead(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitFileAtHeadParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	rel, err := s.relativePath(root, p.Path)
	if err != nil {
		return nil, err
	}
	filePath := filepath.Join(root, filepath.FromSlash(rel))
	if s.reader.Runner.Remote != nil {
		filePath = path.Join(root, rel)
	}
	text, err := s.reader.FileAtHEAD(ctx, root, filePath)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitFileAtHeadResult{Text: text}, nil
}

// Unpushed is git.unpushed: commits local history has not pushed. An empty
// upstream compares against every remote-tracking ref.
func (s *Service) Unpushed(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitUnpushedParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	commits, err := s.log.Unpushed(ctx, root, strings.TrimSpace(p.Upstream), p.Limit)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitHistoryResult{Commits: commits, Count: len(commits)}, nil
}

// Operation is git.operation: the merge, rebase, cherry-pick or revert that is
// in progress, if any.
func (s *Service) Operation(ctx context.Context, raw json.RawMessage) (any, error) {
	if s.reader.Runner.Remote != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "method requires the owning daemon")
	}
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	op, err := s.reader.Operation(ctx, root)
	if err != nil {
		return nil, readError(err)
	}
	return op, nil
}

// Remotes is git.remotes.
func (s *Service) Remotes(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	remotes, err := s.reader.Remotes(ctx, root)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitRemotesResult{Remotes: remotes, Count: len(remotes)}, nil
}

// StashList is git.stash.list.
func (s *Service) StashList(ctx context.Context, raw json.RawMessage) (any, error) {
	if s.reader.Runner.Remote != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "method requires the owning daemon")
	}
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	stashes, err := s.writer.StashList(ctx, root)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitStashListResult{Stashes: stashes, Count: len(stashes)}, nil
}

// StashFiles is git.stash.files: the files one stash entry touches.
func (s *Service) StashFiles(ctx context.Context, raw json.RawMessage) (any, error) {
	if s.reader.Runner.Remote != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "method requires the owning daemon")
	}
	var p protocol.GitStashFilesParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Ref) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "ref is required")
	}
	files, err := s.writer.StashFiles(ctx, root, p.Ref)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitFilesResult{Files: files, Count: len(files)}, nil
}

// Tags is git.tags.
func (s *Service) Tags(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	tags, err := s.reader.Tags(ctx, root)
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitTagsResult{Tags: tags, Count: len(tags)}, nil
}

// CurrentBranch is git.currentBranch: the checked-out branch (or short
// detached OID) read without a status scan. A directory that is not a
// repository answers {ok:false} rather than an error, matching the local file
// read it replaces.
func (s *Service) CurrentBranch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if s.reader.Runner.Remote != nil {
		return s.currentRemoteBranch(ctx, dir)
	}
	if branch, ok := gitread.CurrentBranch(dir); ok {
		return protocol.GitCurrentBranchResult{Branch: branch, OK: true}, nil
	}
	// A project can point inside a monorepo; resolve the root so the same
	// metadata file is read. Failure is the non-repository state, not an error.
	root, err := s.reader.RepositoryRoot(ctx, dir)
	if err != nil {
		return protocol.GitCurrentBranchResult{}, nil
	}
	if branch, ok := gitread.CurrentBranch(root); ok {
		return protocol.GitCurrentBranchResult{Branch: branch, OK: true}, nil
	}
	return protocol.GitCurrentBranchResult{}, nil
}

// BranchesContaining is git.branches.containing.
func (s *Service) BranchesContaining(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitBranchesContainingParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Hash) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "hash is required")
	}
	names, err := s.reader.BranchesContaining(ctx, root, strings.TrimSpace(p.Hash))
	if err != nil {
		return nil, readError(err)
	}
	return protocol.GitBranchesContainingResult{Branches: names, Count: len(names)}, nil
}

// ConflictVersions is git.conflict.versions: the base, ours and theirs sides of
// one conflicted path.
func (s *Service) ConflictVersions(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitConflictVersionsParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	rel, err := s.relativePath(root, p.Path)
	if err != nil {
		return nil, err
	}
	versions, err := s.reader.ConflictVersions(ctx, root, rel)
	if err != nil {
		return nil, readError(err)
	}
	return versions, nil
}

// Branches is branches.list: branch rows and the merge target. The optional
// target names the revision "merged into" is measured against.
func (s *Service) Branches(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitBranchesListParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	root, err := s.repositoryRoot(ctx, p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(p.Target)
	branches, err := s.reader.Branches(ctx, root, target)
	if err != nil {
		return nil, readError(err)
	}
	if target == "" {
		target = s.defaultTarget(ctx, root)
	}
	return map[string]any{
		"branches": branches,
		"count":    len(branches),
		"root":     root,
		"target":   target,
	}, nil
}

// defaultTarget picks the revision merged status is measured against: the
// remote HEAD, else the first conventional main branch that exists.
func (s *Service) defaultTarget(ctx context.Context, root string) string {
	output, err := s.reader.Runner.Query(ctx, root, gitx.TierQuick,
		"symbolic-ref", "--short", "refs/remotes/origin/HEAD")
	if err == nil && output.Status == 0 {
		if name := strings.TrimSpace(output.Stdout); name != "" {
			return name
		}
	}
	for _, candidate := range []string{"origin/main", "origin/master", "main", "master"} {
		output, err := s.reader.Runner.Query(ctx, root, gitx.TierQuick,
			"rev-parse", "--verify", "--quiet", candidate+"^{commit}")
		if err == nil && output.Status == 0 {
			return candidate
		}
	}
	return ""
}

// Worktrees is workspaces.list: the repository's worktree table.
func (s *Service) Worktrees(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitDirectoryParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	dir, err := requiredDirectory(p.Directory, p.RepositoryRoot)
	if err != nil {
		return nil, err
	}
	worktrees, err := s.reader.Worktrees(ctx, dir)
	if err != nil {
		return nil, readError(err)
	}
	return map[string]any{
		"worktrees": worktrees,
		"count":     len(worktrees),
	}, nil
}

// Run is the legacy git.run handler. It stays local-only in registration; the
// handler itself is unchanged for local callers that still use it.
func (s *Service) Run(ctx context.Context, raw json.RawMessage) (any, error) {
	if s.reader.Runner.Remote != nil {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "method requires the owning daemon")
	}
	var opts protocol.GitRunOptions
	if err := decodeParams(raw, &opts); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	output, err := s.reader.Runner.Run(ctx, opts)
	if err != nil {
		if errors.Is(err, gitx.ErrTimeout) {
			return nil, protocol.Errorf(protocol.CodeTimeout, "%v", err)
		}
		return nil, protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
	return output, nil
}

// Repos is git.repos: repository discovery under a project root.
func (s *Service) Repos(ctx context.Context, raw json.RawMessage) (any, error) {
	var p protocol.GitReposParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Directory) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "directory is required")
	}
	if s.reader.Runner.Remote != nil {
		repos, err := s.reader.DiscoverRemoteRepos(ctx, p.Directory, p.MaxDepth, p.Repos, p.Ignore)
		if err != nil {
			return nil, readError(err)
		}
		return map[string]any{"repos": repos}, nil
	}
	repos := gitread.DiscoverRepos(p.Directory, p.MaxDepth, p.Repos, p.Ignore)
	return map[string]any{"repos": repos}, nil
}

// readError maps gitread/gitx failures to stable protocol error codes and
// reasons. Git's own message is kept: it is the line that tells the user what
// to do next.
func readError(err error) error {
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
	case errors.Is(err, gitread.ErrNoCommit):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonUnknownRevision, "%v", err)
	case errors.Is(err, gitread.ErrTooLarge):
		return protocol.Errorf(protocol.CodePayloadTooLarge, "%v", err)
	case errors.Is(err, gitread.ErrUnsupported):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	case errors.Is(err, gitx.ErrUnsafeRemoteRead):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	case errors.Is(err, gitx.ErrTimeout):
		return protocol.Errorf(protocol.CodeTimeout, "%v", err)
	}
	text := err.Error()
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "not a commit hash"):
		return protocol.Errorf(protocol.CodeInvalidParams, "%v", err)
	case isMissingRevision(lower):
		return protocol.NewGitError(protocol.CodeNotFound,
			protocol.GitReasonUnknownRevision, "%v", err)
	default:
		return protocol.Errorf(protocol.CodeInternal, "%v", err)
	}
}

func isMissingRevision(lower string) bool {
	for _, needle := range []string{
		"unknown revision",
		"bad revision",
		"ambiguous argument",
		"not a valid object name",
		"invalid object name",
		"bad object",
		"no such path",
		"no such ref",
		"unknown commit",
		"git answered no commit",
		"does not exist in",
		"not a valid reference",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
