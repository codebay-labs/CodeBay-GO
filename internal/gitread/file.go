package gitread

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// ErrTooLarge is a baseline past the read limit: the file is real, it is just
// too big to compare line by line.
var ErrTooLarge = errors.New("gitread: the file is too large to read")

// FileAtHEAD is the file's text as the last commit has it. An empty answer with
// no error means HEAD does not know the path — a new file, whose every line
// reads as added. DiffLimit bounds the read: a baseline past it is not something
// an editor draws marks for, so the caller gets no baseline rather than a cut one.
func (r Reader) FileAtHEAD(ctx context.Context, directory, filePath string) (string, error) {
	root, err := r.RepositoryRoot(ctx, directory)
	if err != nil {
		return "", err
	}
	if r.Runner.Remote != nil {
		cleaned := path.Clean(filePath)
		prefix := strings.TrimSuffix(root, "/") + "/"
		if !strings.HasPrefix(cleaned, prefix) {
			return "", ErrNotARepository
		}
		return r.fileAtHeadRelative(ctx, root, strings.TrimPrefix(cleaned, prefix))
	}
	absolute, err := filepath.Abs(filePath)
	if err != nil {
		return "", err
	}
	// git prints the resolved root, and a project under /var resolves to
	// /private/var: compare the paths as the file system sees them.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = resolved
	}
	rel, err := filepath.Rel(root, absolute)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrNotARepository
	}
	return r.fileAtHeadRelative(ctx, root, filepath.ToSlash(rel))
}

func (r Reader) fileAtHeadRelative(ctx context.Context, root, rel string) (string, error) {
	output, err := r.Runner.QueryLimited(ctx, root, gitx.TierRead, DiffLimit,
		"show", "HEAD:"+rel)
	if err != nil {
		return "", err
	}
	if output.Truncated {
		// A baseline too large to read draws no bars, rather than painting the
		// whole file as new.
		return "", ErrTooLarge
	}
	if output.Status != 0 {
		return "", nil
	}
	return output.Stdout, nil
}
