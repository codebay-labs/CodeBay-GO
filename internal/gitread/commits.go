package gitread

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitdiff"
	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// ErrNoCommit reports that a revision names no commit: a row of a log that was
// read before the history was rewritten.
var ErrNoCommit = errors.New("gitread: no such commit")

// CommitFile is one file a commit touched, as its detail list draws it.
type CommitFile = protocol.GitCommitFile

// CommitFiles is the file list of one commit, counted.
//
// A merge is compared with its first parent: git prints no file list for a merge
// otherwise, and "what did this bring in" is the question the detail view asks.
func (r Reader) CommitFiles(
	ctx context.Context, repositoryRoot, hash string,
) ([]CommitFile, error) {
	parents, err := r.commitParents(ctx, repositoryRoot, hash)
	if err != nil {
		return nil, err
	}
	revs := []string{hash}
	if len(parents) > 1 {
		revs = []string{parents[0], hash}
	}

	// -M is asked for explicitly: diff-tree is plumbing, and without it a rename
	// prints as a deletion and an addition. The destination path is what the
	// row is keyed by, so the counts are read the same way the listing is.
	names, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		append([]string{
			"diff-tree", "--no-commit-id", "-r", "-M", "--name-status", "-z", "--root",
		}, revs...)...)
	if err != nil {
		return nil, err
	}
	if names.Status != 0 {
		return nil, gitError("diff-tree", names)
	}
	files := ParseCommitFiles(names.Stdout)

	counts, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierRead,
		append([]string{
			"diff-tree", "--no-commit-id", "-r", "-M", "--numstat", "-z", "--root",
		}, revs...)...)
	if err != nil {
		return nil, err
	}
	if counts.Status != 0 {
		return nil, gitError("diff-tree --numstat", counts)
	}
	table := ParseNumstat(counts.Stdout)
	for index := range files {
		entry, ok := table[files[index].Path]
		if !ok {
			continue
		}
		files[index].Added, files[index].Removed = entry.Added, entry.Removed
		files[index].Binary = entry.Binary
	}
	return files, nil
}

// ParseCommitFiles parses git diff-tree --name-status -z.
//
// NUL separated, and a rename is three chunks: the status with its similarity
// score, the source path, then the destination. So the destination is the last
// one and is what the row is keyed by — and a copy, where git reports one, has
// the same shape.
func ParseCommitFiles(text string) []CommitFile {
	chunks := strings.Split(text, "\x00")
	var files []CommitFile
	index := 0

	for index < len(chunks) {
		status := chunks[index]
		index++
		if status == "" {
			continue
		}
		kind, known := kindOf(status[0])
		if index >= len(chunks) {
			break
		}
		path := chunks[index]
		index++
		original := ""
		if kind == Renamed || kind == Copied {
			if index >= len(chunks) {
				break
			}
			original, path = path, chunks[index]
			index++
		}
		// A status letter from a newer git is skipped rather than read wrongly; its
		// path was consumed above, so the rest of the listing still lines up.
		if !known || path == "" {
			continue
		}
		files = append(files, CommitFile{
			Path: path, OriginalPath: original, Status: kind,
		})
	}
	return files
}

// CommitPatch is one file's patch inside a commit.
//
// A root commit has nothing to diff against, so it is the one case that asks
// git show; every other commit is a plain diff against its first parent, which
// is also how CommitFiles reads a merge. The path is the row's own, so a rename
// is asked about by its destination only and draws as an addition — the file
// list says it was a rename.
func (r Reader) CommitPatch(
	ctx context.Context, repositoryRoot, hash, path string,
) (gitdiff.Patch, error) {
	return r.CommitPatchWithOptions(ctx, repositoryRoot, hash, path, FilePatchOptions{})
}

// CommitPatchWithOptions is CommitPatch with the whitespace and context flags a
// reader can ask for. A context count below one is git's default rather than a
// request for a patch with no context at all.
func (r Reader) CommitPatchWithOptions(
	ctx context.Context, repositoryRoot, hash, path string, opt FilePatchOptions,
) (gitdiff.Patch, error) {
	parents, err := r.commitParents(ctx, repositoryRoot, hash)
	if err != nil {
		return gitdiff.Patch{}, err
	}
	contextLines := opt.ContextLines
	if contextLines <= 0 {
		contextLines = 3
	}
	contextFlag := "-U" + strconv.Itoa(contextLines)
	args := []string{"diff", "--no-color", "--no-ext-diff", contextFlag}
	if opt.IgnoreWhitespace {
		args = append(args, "--ignore-all-space")
	}
	if len(parents) > 0 {
		args = append(args, parents[0])
	} else {
		args = []string{"show", "--no-color", "--no-ext-diff", "--format="}
		if opt.IgnoreWhitespace {
			args = append(args, "--ignore-all-space")
		}
		args = append(args, contextFlag)
	}
	args = append(args, hash, "--", path)

	output, err := r.Runner.QueryLimited(ctx, repositoryRoot, gitx.TierPatch,
		DiffLimit, args...)
	if err != nil {
		return gitdiff.Patch{}, err
	}
	if output.Status != 0 && !output.Truncated {
		return gitdiff.Patch{}, gitError("diff", output)
	}
	patch := gitdiff.ParseUnified(path, output.Stdout)
	// A read that hit the ceiling was cut mid-patch even when the last hunk landed
	// on a line boundary.
	patch.Truncated = patch.Truncated || output.Truncated || len(output.Stdout) >= DiffLimit
	return patch, nil
}

// commitParents is the revision's parents, empty for a root commit.
//
// Asking here is also how a hash that no longer exists is told apart from a
// commit with no files: git's own message for it is translated, and the caller
// has to know which happened.
func (r Reader) commitParents(
	ctx context.Context, repositoryRoot, hash string,
) ([]string, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierQuick,
		"rev-list", "--parents", "-n", "1", hash)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(output.Stdout)
	if output.Status != 0 || len(fields) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNoCommit, hash)
	}
	return fields[1:], nil
}
