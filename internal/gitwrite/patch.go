package gitwrite

import (
	"bytes"
	"context"
	"fmt"
	"os"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// StagePatch applies a patch to the index only, which is how one hunk is staged
// without staging the rest of the file.
func (w *Writer) StagePatch(
	ctx context.Context, directory string, patch []byte, reverse bool,
) error {
	if err := checkStagePatch(patch); err != nil {
		return err
	}
	file, err := os.CreateTemp("", "codebay-stage-*.patch")
	if err != nil {
		return fmt.Errorf("gitwrite: stage patch: %w", err)
	}
	name := file.Name()
	// The patch is one-shot input: removing it on every path keeps /tmp from
	// filling with the user's diffs.
	defer os.Remove(name)
	if _, err := file.Write(patch); err != nil {
		file.Close()
		return fmt.Errorf("gitwrite: stage patch: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("gitwrite: stage patch: %w", err)
	}
	return w.inRepository(ctx, directory, func(repo repository) error {
		args := []string{"apply", "--cached", "--whitespace=nowarn"}
		if reverse {
			args = append(args, "--reverse")
		}
		_, err := w.write(ctx, repo.root, append(args, "--", name)...)
		return err
	})
}

// RevertWorktreePatch reverses a single-file hunk patch directly against the
// working tree (without touching the index), matching IDEA's "Revert Hunk".
func (w *Writer) RevertWorktreePatch(
	ctx context.Context, directory string, patch []byte,
) error {
	if err := checkStagePatch(patch); err != nil {
		return err
	}
	file, err := os.CreateTemp("", "codebay-revert-*.patch")
	if err != nil {
		return fmt.Errorf("gitwrite: revert patch: %w", err)
	}
	name := file.Name()
	defer os.Remove(name)
	if _, err := file.Write(patch); err != nil {
		file.Close()
		return fmt.Errorf("gitwrite: revert patch: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("gitwrite: revert patch: %w", err)
	}
	return w.inRepository(ctx, directory, func(repo repository) error {
		_, err := w.write(ctx, repo.root, "apply", "--reverse", "--whitespace=nowarn", "--", name)
		return err
	})
}

// checkStagePatch keeps the input to what hunk staging can honestly promise: one
// text file, no binary blob, no rename or copy. A multi-file or binary patch has
// no single hunk the user picked, and a rename would stage something other than
// content.
func checkStagePatch(patch []byte) error {
	if len(bytes.TrimSpace(patch)) == 0 {
		return fmt.Errorf("%w: an empty patch", ErrInvalidOption)
	}
	if bytes.Contains(patch, []byte{0}) || bytes.Contains(patch, []byte("GIT binary patch")) {
		return fmt.Errorf("%w: a binary patch", ErrInvalidOption)
	}
	if countDiffHeaders(patch) > 1 {
		return fmt.Errorf("%w: a patch touches more than one file", ErrInvalidOption)
	}
	for _, marker := range []string{"rename from ", "rename to ", "copy from ", "copy to "} {
		if bytes.Contains(patch, []byte("\n"+marker)) {
			return fmt.Errorf("%w: a rename or copy patch", ErrInvalidOption)
		}
	}
	return nil
}

// countDiffHeaders counts file headers at the start of a line: a hunk that adds or
// removes the text "diff --git " is content, not a second file.
func countDiffHeaders(patch []byte) int {
	count := 0
	for _, line := range bytes.Split(patch, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("diff --git ")) {
			count++
		}
	}
	return count
}

// ConflictSide is the version a conflicted path is resolved to.
type ConflictSide = protocol.GitConflictSide

const (
	// Ours is this branch's version. During a rebase that is the branch being
	// rebased onto, which is git's naming rather than the user's.
	Ours = protocol.GitConflictOurs
	// Theirs is the incoming version.
	Theirs = protocol.GitConflictTheirs
)

// ResolveConflict takes one side of a conflicted path and stages it, which is the
// state git accepts before a continue.
func (w *Writer) ResolveConflict(
	ctx context.Context, directory, path string, side ConflictSide,
) error {
	cleaned, err := cleanPaths([]string{path})
	if err != nil {
		return err
	}
	if len(cleaned) != 1 {
		return fmt.Errorf("%w: %q", ErrInvalidPath, path)
	}
	flag := "--ours"
	switch side {
	case Ours:
	case Theirs:
		flag = "--theirs"
	default:
		return fmt.Errorf("%w: conflict side %d", ErrInvalidOption, side)
	}
	return w.inRepository(ctx, directory, func(repo repository) error {
		// checkout writes the version into the worktree; add is what marks the path
		// resolved, and both are needed before git will continue.
		if _, err := w.write(ctx, repo.root,
			"--literal-pathspecs", "checkout", flag, "--", cleaned[0]); err != nil {
			return err
		}
		_, err := w.write(ctx, repo.root, stageArgs(cleaned)...)
		return err
	})
}

// conflictedPaths is the status's unmerged rows, for an error that names what
// still has to be resolved.
func (w *Writer) conflictedPaths(ctx context.Context, dir string) []string {
	status, err := w.Reader().ReadStatus(ctx, dir)
	if err != nil {
		return nil
	}
	var paths []string
	for _, change := range status.Changes {
		if change.Area == gitread.Conflicted {
			paths = append(paths, change.Path)
		}
	}
	return paths
}
