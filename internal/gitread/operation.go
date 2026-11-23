package gitread

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// The kinds of whole-repository operation git can leave half done. They are the
// names the UI shows, not git's own subcommands.
const (
	OperationMerge      = "merge"
	OperationRebase     = "rebase"
	OperationCherryPick = "cherry-pick"
	OperationRevert     = "revert"
)

// Operation is a multi-step command paused on a conflict.
type Operation struct {
	// Kind is one of the Operation constants, empty when nothing is in progress.
	Kind       string
	InProgress bool
	// Step and Total are the rebase's position, zero when the operation is not a
	// rebase or git did not say: a sequencer without an end is still a rebase.
	Step, Total int
}

// Operation reads the repository's own metadata for a paused merge, rebase,
// cherry-pick or revert. A file check rather than a git invocation: these are
// small marker files, and the answer is wanted while drawing a banner.
func (r Reader) Operation(
	ctx context.Context, repositoryRoot string,
) (Operation, error) {
	gitDir, err := r.gitMetadataDir(ctx, repositoryRoot)
	if err != nil {
		return Operation{}, err
	}
	return readOperation(gitDir), nil
}

// gitMetadataDir is the worktree's git directory, which for a linked worktree is
// its own entry under .git/worktrees rather than the repository's.
func (r Reader) gitMetadataDir(
	ctx context.Context, repositoryRoot string,
) (string, error) {
	output, err := r.Runner.Query(ctx, repositoryRoot, gitx.TierQuick,
		"rev-parse", "--git-dir")
	if err != nil {
		return "", err
	}
	gitDir := strings.TrimSpace(output.Stdout)
	if output.Status != 0 || gitDir == "" {
		return "", fmt.Errorf("%w: %s", ErrNotARepository, repositoryRoot)
	}
	// git answers with a path relative to the directory it ran in for the main
	// worktree, and with an absolute one for a linked worktree.
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(repositoryRoot, gitDir)
	}
	return gitDir, nil
}

// readOperation is the marker-file state machine.
//
// The order is not arbitrary: a rebase applies its patches with cherry-pick, so
// CHERRY_PICK_HEAD exists while a rebase runs too, and the rebase is the
// operation to name because it is the one that has to be continued.
func readOperation(gitDir string) Operation {
	if pathExists(filepath.Join(gitDir, "MERGE_HEAD")) {
		return Operation{Kind: OperationMerge, InProgress: true}
	}
	if pathExists(filepath.Join(gitDir, "rebase-merge")) {
		return Operation{
			Kind: OperationRebase, InProgress: true,
			Step:  readCount(filepath.Join(gitDir, "rebase-merge", "msgnum")),
			Total: readCount(filepath.Join(gitDir, "rebase-merge", "end")),
		}
	}
	// The apply backend writes here instead, with the same two numbers under the
	// names git am uses. git am shares the directory; its continue is close enough
	// that naming it a rebase is better than calling it no operation.
	if pathExists(filepath.Join(gitDir, "rebase-apply")) {
		return Operation{
			Kind: OperationRebase, InProgress: true,
			Step:  readCount(filepath.Join(gitDir, "rebase-apply", "next")),
			Total: readCount(filepath.Join(gitDir, "rebase-apply", "last")),
		}
	}
	if pathExists(filepath.Join(gitDir, "CHERRY_PICK_HEAD")) {
		return Operation{Kind: OperationCherryPick, InProgress: true}
	}
	if pathExists(filepath.Join(gitDir, "REVERT_HEAD")) {
		return Operation{Kind: OperationRevert, InProgress: true}
	}
	return Operation{}
}

// pathExists reports whether git left a marker behind. Any error reads as "no":
// a marker that cannot be stat'ed is not one this read can act on.
func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// readCount reads one of the sequencer's progress numbers. A missing or
// unreadable file is zero — "unknown" — rather than an error, because the
// banner can still say which operation is in progress.
func readCount(path string) int {
	contents, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil {
		return 0
	}
	return count
}
