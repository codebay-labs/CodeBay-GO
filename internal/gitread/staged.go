package gitread

import (
	"context"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// StagedPatch is the whole index's patch in one read. A commit message describes
// a set, and one process per staged file would be hundreds of processes for a
// formatter run.
func (r Reader) StagedPatch(ctx context.Context, directory string) (string, error) {
	root, err := r.RepositoryRoot(ctx, directory)
	if err != nil {
		return "", err
	}
	output, err := r.Runner.QueryLimited(ctx, root, gitx.TierPatch, DiffLimit,
		"diff", "--cached", "--no-color", "--no-ext-diff", "-U3")
	if err != nil {
		return "", err
	}
	if output.Status != 0 && !output.Truncated {
		return "", gitError("diff --cached", output)
	}
	return output.Stdout, nil
}
