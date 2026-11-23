package gitread

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// ErrUnsupported reports a read this layer declines to make rather than answer
// wrongly — currently a conflict side past DiffLimit.
var ErrUnsupported = errors.New("gitread: unsupported read")

// ConflictVersions is the three sides of one conflicted file: stage 1 is the
// common ancestor, stage 2 ours, stage 3 theirs. A side that has no entry — a
// file added on one branch and edited on the other, or deleted on one — is nil,
// which is a normal shape of a conflict rather than a failure.
type ConflictVersions struct {
	Path string
	// Base, Ours and Theirs are the file's contents at that stage.
	Base, Ours, Theirs []byte
}

// ConflictVersions reads all three sides in one call, so the resolver is handed
// a whole conflict rather than a race against somebody else's add.
//
// Each side is bounded by DiffLimit, the same ceiling a patch gets: half a file
// drawn as a version invites saving a truncated resolution, so a side past the
// limit is refused instead.
func (r Reader) ConflictVersions(
	ctx context.Context, repositoryRoot, path string,
) (ConflictVersions, error) {
	versions := ConflictVersions{Path: path}
	sides := []struct {
		stage  int
		target *[]byte
	}{
		{stage: 1, target: &versions.Base},
		{stage: 2, target: &versions.Ours},
		{stage: 3, target: &versions.Theirs},
	}
	for _, side := range sides {
		contents, found, err := r.stageBlob(ctx, repositoryRoot, side.stage, path)
		if err != nil {
			return ConflictVersions{}, err
		}
		if found {
			*side.target = contents
		}
	}
	return versions, nil
}

// stageBlob is one index stage's contents.
//
// git answers a missing stage with an error, which is the answer here too —
// found is false and the side stays nil — so only a failure to run git at all is
// reported as a read error.
func (r Reader) stageBlob(
	ctx context.Context, repositoryRoot string, stage int, path string,
) (contents []byte, found bool, err error) {
	output, err := r.Runner.QueryLimited(ctx, repositoryRoot, gitx.TierRead, DiffLimit,
		"show", ":"+strconv.Itoa(stage)+":"+path)
	if err != nil {
		return nil, false, err
	}
	if output.Truncated {
		return nil, false, fmt.Errorf("%w: %s stage %d is larger than %d bytes",
			ErrUnsupported, path, stage, DiffLimit)
	}
	if output.Status != 0 {
		return nil, false, nil
	}
	// An empty file is a real version, so the bytes are kept even when they are
	// none: only a missing stage is nil.
	return []byte(output.Stdout), true, nil
}
