package acpservice

import (
	"context"

	"github.com/codebay-labs/codebay-go/internal/snapshot"
)

// captureCheckpoint snapshots the worktree (tracked + untracked, excluding
// gitignored files) into a git tree object using a temporary index file. The
// repository's real index, refs, and reflog are never touched.
func captureCheckpoint(ctx context.Context, dir string) string {
	return snapshot.CaptureBestEffort(ctx, dir)
}

// revertToCheckpoint restores the worktree to the exact state captured in
// treeHash, removing untracked files created after the checkpoint while leaving
// ignored files and .git untouched.
func revertToCheckpoint(ctx context.Context, dir, treeHash string) error {
	_, err := snapshot.Revert(ctx, dir, treeHash)
	return err
}

// turnDiffPatch computes the unified diff between treeHash and the current
// worktree (including untracked files).
func turnDiffPatch(ctx context.Context, dir, treeHash string) (string, error) {
	return snapshot.Diff(ctx, dir, treeHash, "")
}
