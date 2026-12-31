// Package gitread reads a repository's state: its changes, branches and
// worktrees. Every parser is a pure function; the reads run git through gitx.
package gitread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

const (
	// DiffLimit bounds a patch read. A patch that hits the ceiling says so rather
	// than being drawn as if it were whole.
	DiffLimit = 2 * 1024 * 1024
	// UntrackedCountLimit bounds how large an untracked file may be before its line
	// count is refused; past it the row shows no number rather than a guess.
	UntrackedCountLimit = 512 * 1024
	// binaryProbeBytes is git's own test, near enough: a NUL in the first kilobytes
	// means this is not text.
	binaryProbeBytes = 8000
)

// ErrNotARepository reports that the directory is not inside a working tree.
var ErrNotARepository = errors.New("gitread: not a repository")

// Reader runs the git reads through one executable.
type Reader struct {
	Runner gitx.Runner
	// RemoteFS is used only for discovery; a remote reader never touches local files.
	RemoteFS RemoteFS
}

// New returns a Reader, reporting gitx.ErrNotFound when no git exists.
func New() (*Reader, error) {
	runner, err := gitx.NewRunner()
	if err != nil {
		return nil, err
	}
	return &Reader{Runner: *runner}, nil
}

// ReadStatus is everything a change list needs: the branch, the repository root
// and every row, counted.
func (r Reader) ReadStatus(ctx context.Context, directory string) (Status, error) {
	root, err := r.RepositoryRoot(ctx, directory)
	if err != nil {
		return Status{}, err
	}
	output, err := r.Runner.Query(ctx, directory, gitx.TierRead,
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return Status{}, err
	}
	if output.Status != 0 {
		return Status{}, gitError("status", output)
	}
	status := ParseStatus(output.Stdout)
	status.RepositoryRoot = root

	// Counted separately: staged against HEAD, the unstaged remainder against the
	// index, so a partially staged file has two different counts.
	staged, err := r.numstat(ctx, directory, true)
	if err != nil && r.Runner.Remote != nil {
		return Status{}, err
	}
	worktree, err := r.numstat(ctx, directory, false)
	if err != nil && r.Runner.Remote != nil {
		return Status{}, err
	}
	for index := range status.Changes {
		// git prints paths relative to the repository root, never to the directory
		// it was asked about, so the join uses the root.
		status.Changes[index] = counted(status.Changes[index], root, staged, worktree, r.Runner.Remote != nil)
	}
	// Area, then path — plain byte order: paths are machine text, and a list that
	// reorders itself between two languages is nobody's to learn.
	sort.Slice(status.Changes, func(i, j int) bool {
		left, right := status.Changes[i], status.Changes[j]
		if left.Area != right.Area {
			return left.Area < right.Area
		}
		return left.Path < right.Path
	})
	return status, nil
}

// ReadStatusFast reads branch and change entries from an already-resolved
// repository root in a single git status call, skipping duplicate rev-parse and
// numstat calls when line counts are not needed.
func (r Reader) ReadStatusFast(ctx context.Context, root string) (Status, error) {
	output, err := r.Runner.Query(ctx, root, gitx.TierRead,
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return Status{}, err
	}
	if output.Status != 0 {
		return Status{}, gitError("status", output)
	}
	status := ParseStatus(output.Stdout)
	status.RepositoryRoot = root
	return status, nil
}

// RepositoryRoot is the working tree's top level, which differs from directory
// when the project is a subdirectory of a monorepo.
func (r Reader) RepositoryRoot(ctx context.Context, directory string) (string, error) {
	output, err := r.Runner.Query(ctx, directory, gitx.TierQuick,
		"rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// A rev-parse failure is git saying "not a repository"; a status failure would
	// be about the repository itself.
	root := strings.TrimSpace(output.Stdout)
	if output.Status != 0 || root == "" {
		return "", fmt.Errorf("%w: %s", ErrNotARepository, directory)
	}
	return root, nil
}

// counted attaches line counts to a row from whichever numstat table owns its
// side, or by reading an untracked file.
func counted(
	change FileChange, root string, staged, worktree map[string]NumstatEntry, remote bool,
) FileChange {
	if change.Area == UntrackedArea {
		// No N+1 remote reads for decoration; unknown counts are not zero.
		if remote {
			return change
		}
		lines, binary := UntrackedLines(filepath.Join(root, change.Path))
		change.Added, change.Binary = lines, binary
		// Both counts stay nil together, so the row shows no numbers rather than a
		// "+0".
		if lines != nil {
			zero := 0
			change.Removed = &zero
		}
		return change
	}
	table := worktree
	if change.Area.IsIndexSide() {
		table = staged
	}
	entry, ok := table[change.Path]
	if !ok {
		return change
	}
	change.Added, change.Removed, change.Binary = entry.Added, entry.Removed, entry.Binary
	return change
}

// numstat is one of the two --numstat tables, keyed by path. Not fatal when it
// fails: counts are decoration beside the change list.
func (r Reader) numstat(ctx context.Context, directory string, cached bool) (map[string]NumstatEntry, error) {
	args := []string{"diff"}
	if cached {
		args = append(args, "--cached")
	}
	args = append(args, "--numstat", "-z")
	output, err := r.Runner.Query(ctx, directory, gitx.TierRead, args...)
	if err != nil || output.Status != 0 {
		return nil, err
	}
	return ParseNumstat(output.Stdout), nil
}

// UntrackedLines counts a file's lines the way git would. lines is nil for a file
// that is too large, unreadable or binary — drawn as "no count" rather than zero,
// which would be a claim about a file nobody finished reading.
func UntrackedLines(path string) (lines *int, binary bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > UntrackedCountLimit {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	probe := data[:min(binaryProbeBytes, len(data))]
	if bytes.IndexByte(probe, 0) >= 0 || !utf8.Valid(data) {
		return nil, true
	}
	if len(data) == 0 {
		zero := 0
		return &zero, false
	}
	count := bytes.Count(data, []byte{'\n'})
	// A file whose last line has no newline still has that line.
	if data[len(data)-1] != '\n' {
		count++
	}
	return &count, false
}

// FilePatchOptions tunes a patch read. The zero value is exactly what FilePatch
// asks for, so a caller with no opinion passes it as it is.
type FilePatchOptions = protocol.GitFilePatchOptions

// FilePatch is one row's patch, with git's default context and whitespace.
// Staged is index-against-HEAD and unstaged worktree-against-index, so a
// partially staged file has two different patches and each row shows its own.
//
// The working directory is the repository root, not the directory the row was
// read from: git resolves a pathspec against its working directory, and a change's
// path is always relative to the root, so a subdirectory would match nothing.
func (r Reader) FilePatch(
	ctx context.Context, directory string, change FileChange,
) (gitdiff.Patch, error) {
	return r.FilePatchWith(ctx, directory, change, FilePatchOptions{})
}

// FilePatchWith is FilePatch with the diff flags a reader can ask for. A context
// count below one is the default rather than a request for a patch with no
// context at all, which git would accept and the hunks would then read as
// unrelated.
func (r Reader) FilePatchWith(
	ctx context.Context, directory string, change FileChange, opt FilePatchOptions,
) (gitdiff.Patch, error) {
	root, err := r.RepositoryRoot(ctx, directory)
	if err != nil {
		return gitdiff.Patch{}, err
	}
	contextLines := opt.ContextLines
	if contextLines <= 0 {
		contextLines = 3
	}
	args := []string{
		"diff", "--no-color", "--no-ext-diff", "-U" + strconv.Itoa(contextLines),
	}
	if opt.IgnoreWhitespace {
		args = append(args, "--ignore-all-space")
	}
	switch change.Area {
	case Staged:
		args = append(args, "--cached")
	case Unstaged, Conflicted:
	case UntrackedArea:
		args = append(args, "--no-index")
	}
	args = append(args, "--")

	untracked := change.Area == UntrackedArea
	if untracked {
		// --no-index compares two paths on disk, so it needs a real one; os.DevNull
		// is how a new file is spelled, and exit status 1 means they differ — the
		// normal answer here.
		if r.Runner.Remote != nil {
			args = append(args, "/dev/null", path.Join(root, change.Path))
		} else {
			args = append(args, os.DevNull, filepath.Join(root, change.Path))
		}
	} else {
		// A rename is asked about by both paths: rename detection pairs a deletion
		// with an addition, so a pathspec naming only the destination hides the
		// deletion, git answers "new file", and the file draws as added.
		if change.OriginalPath != "" {
			args = append(args, change.OriginalPath)
		}
		args = append(args, change.Path)
	}

	output, err := r.Runner.QueryLimited(ctx, root, gitx.TierPatch, DiffLimit, args...)
	if err != nil {
		return gitdiff.Patch{}, err
	}
	// A no-index comparison answers 1 for "they differ", which is the normal
	// answer — but a file it could not open answers the same way and prints an
	// empty patch, so stderr is what tells the two apart. A read killed at its
	// ceiling has no status worth checking.
	differ := untracked && output.Status == 1 && output.Stderr == ""
	if output.Status != 0 && !output.Truncated && !differ {
		return gitdiff.Patch{}, gitError("diff", output)
	}

	patch := gitdiff.ParseUnified(change.Path, output.Stdout)
	// The status listing knows the rename source before any patch is read.
	if change.OriginalPath != "" {
		patch.OriginalPath = change.OriginalPath
	}
	// A read that hit the ceiling was cut mid-patch even when the last hunk landed
	// on a line boundary.
	patch.Truncated = patch.Truncated || output.Truncated || len(output.Stdout) >= DiffLimit
	return patch, nil
}

// Worktrees is git's worktree table, the main one first as git lists them.
func (r Reader) Worktrees(ctx context.Context, repositoryRoot string) ([]Worktree, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		"worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, gitError("worktree list", output)
	}
	return ParseWorktrees(output.Stdout), nil
}

// Branches is the branch table: one for-each-ref, the worktree table for the
// checkout column, and branch --merged for the safety column. target is what
// "merged" is measured against.
func (r Reader) Branches(
	ctx context.Context, repositoryRoot, target string,
) ([]Branch, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		"for-each-ref", "--format="+BranchFormat, "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, gitError("for-each-ref", output)
	}
	worktrees, err := r.Worktrees(ctx, repositoryRoot)
	if err != nil {
		return nil, err
	}
	var merged []string
	if target != "" {
		if merged, err = r.MergedBranches(ctx, repositoryRoot, target); err != nil {
			return nil, err
		}
	}
	return ParseBranches(output.Stdout, worktrees, merged), nil
}

// MergedBranches is what makes deleting a branch safe, and what git branch -d
// checks before refusing.
func (r Reader) MergedBranches(
	ctx context.Context, repositoryRoot, target string,
) ([]string, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		"branch", "--merged", target, "--format=%(refname:short)")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, gitError("branch --merged", output)
	}
	return ParseMerged(output.Stdout), nil
}

// BranchesContaining is one commit's branch relation: every local and
// remote-tracking branch whose history includes it.
func (r Reader) BranchesContaining(
	ctx context.Context, repositoryRoot, hash string,
) ([]string, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		"branch", "-a", "--contains", hash, "--format=%(refname:short)")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, gitError("branch --contains", output)
	}
	var names []string
	for _, name := range ParseMerged(output.Stdout) {
		// A detached HEAD prints as "(HEAD detached at …)", not a branch.
		if !strings.HasPrefix(name, "(") {
			names = append(names, name)
		}
	}
	return names, nil
}

// gitError keeps git's own words, which beat any paraphrase: "fatal: 'x' is
// already checked out at 'y'" is the one line that says what to do.
func gitError(command string, output gitx.Output) error {
	return fmt.Errorf("gitread: %s: %s", command, output.FailureText())
}
