package gitwrite

import (
	"context"
	"fmt"
	"strings"
)

// Stash is one entry of the stash list.
type Stash struct {
	// Ref is git's name for the entry, e.g. "stash@{0}".
	Ref string
	// Message is the description git stored with it.
	Message string
}

// StashPush stashes the tracked changes, with an optional description. Untracked
// files are left where they are: stashing them is a different request.
func (w *Writer) StashPush(ctx context.Context, directory, message string) (Result, error) {
	result := Result{Action: ActionStashPush}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		args := []string{"stash", "push"}
		if strings.TrimSpace(message) != "" {
			args = append(args, "-m", message)
		}
		output, err := w.write(ctx, repo.root, args...)
		if err != nil {
			return err
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

// StashPop applies the newest stash and drops it from the list. A conflict leaves
// the entry in place; the unmerged paths come back with ErrConflicted.
func (w *Writer) StashPop(ctx context.Context, directory string) (Result, error) {
	result := Result{Action: ActionStashPop}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		output, err := w.write(ctx, repo.root, "stash", "pop")
		if err != nil {
			result.Paths = w.conflictedPaths(ctx, repo.root)
			if len(result.Paths) > 0 {
				return fmt.Errorf("%w: %s", ErrConflicted, refusalText(err))
			}
			return err
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

// StashList reads the stash stack, newest first, which is the order git prints.
func (w *Writer) StashList(ctx context.Context, directory string) ([]Stash, error) {
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return nil, err
	}
	output, err := w.query(ctx, repo.root, "stash", "list", "--format=%gd%x1f%s")
	if err != nil {
		return nil, err
	}
	if output.Status != 0 {
		return nil, &Error{Command: "stash", Status: output.Status,
			Stderr: output.Stderr, Stdout: output.Stdout}
	}
	var stashes []Stash
	for _, line := range strings.Split(strings.TrimRight(output.Stdout, "\r\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		ref, message, _ := strings.Cut(line, "\x1f")
		stashes = append(stashes, Stash{Ref: ref, Message: message})
	}
	return stashes, nil
}

// CreateTag creates a lightweight tag at revision, or an annotated one when a
// message is given. An empty revision tags HEAD.
func (w *Writer) CreateTag(
	ctx context.Context, directory, name, revision, message string,
) (Result, error) {
	result := Result{Action: ActionTagCreate, Paths: []string{name}}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if err := w.checkTagName(ctx, repo.root, name); err != nil {
			return err
		}
		args := []string{"tag"}
		if strings.TrimSpace(message) != "" {
			args = append(args, "-a", "-m", message)
		}
		args = append(args, "--", name)
		if revision != "" {
			if !w.revisionExists(ctx, repo.root, revision) {
				return fmt.Errorf("%w: %q", ErrUnknownRevision, revision)
			}
			args = append(args, revision)
		}
		_, err := w.write(ctx, repo.root, args...)
		return err
	})
	return result, err
}

// DeleteTag deletes a tag locally. Pushing the deletion is a separate push.
func (w *Writer) DeleteTag(ctx context.Context, directory, name string) (Result, error) {
	result := Result{Action: ActionTagDelete, Paths: []string{name}}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if err := w.checkTagName(ctx, repo.root, name); err != nil {
			return err
		}
		output, err := w.write(ctx, repo.root, "tag", "-d", "--", name)
		if err != nil {
			return err
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

// checkTagName runs git's own ref check on refs/tags/<name>: a name git refuses
// would otherwise reach the next command as an option or a path.
func (w *Writer) checkTagName(ctx context.Context, dir, name string) error {
	if strings.TrimSpace(name) == "" || strings.HasPrefix(name, "-") ||
		strings.ContainsAny(name, " \t\r\n") {
		return fmt.Errorf("%w: tag %q", ErrInvalidOption, name)
	}
	output, err := w.query(ctx, dir, "check-ref-format", "refs/tags/"+name)
	if err != nil {
		return err
	}
	if output.Status != 0 {
		return fmt.Errorf("%w: tag %q: %s", ErrInvalidOption, name, output.FailureText())
	}
	return nil
}
