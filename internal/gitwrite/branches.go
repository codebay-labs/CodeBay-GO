package gitwrite

import (
	"context"
	"fmt"
	"strings"
)

// CreateBranch creates a local branch at startPoint, or at HEAD when empty.
// Nothing is checked out.
func (w *Writer) CreateBranch(ctx context.Context, repositoryRoot, name, startPoint string) error {
	return w.inRepository(ctx, repositoryRoot, func(repo repository) error {
		if err := w.checkBranchName(ctx, repo.root, name); err != nil {
			return err
		}
		args := []string{"branch", "--", name}
		if startPoint != "" {
			if !w.revisionExists(ctx, repo.root, startPoint) {
				return fmt.Errorf("%w: %q", ErrUnknownRevision, startPoint)
			}
			args = append(args, startPoint)
		}
		_, err := w.write(ctx, repo.root, args...)
		return err
	})
}

// Checkout switches a worktree to branch, creating it at startPoint when it does
// not exist. There is no --force: git refuses when the two branches disagree
// about a modified file, and names it.
func (w *Writer) Checkout(
	ctx context.Context, directory, branch string, startPoint *string,
) error {
	return w.inRepository(ctx, directory, func(repo repository) error {
		if err := w.checkBranchName(ctx, repo.root, branch); err != nil {
			return err
		}
		args := []string{"checkout"}
		if startPoint != nil {
			// The branch exists, so the start point would be ignored; refusing
			// beats quietly checking out something else.
			if w.branchExists(ctx, repo.root, branch) {
				return fmt.Errorf("%w: branch %q already exists", ErrInvalidOption, branch)
			}
			if !w.revisionExists(ctx, repo.root, *startPoint) {
				return fmt.Errorf("%w: %q", ErrUnknownRevision, *startPoint)
			}
			args = append(args, "-b", branch, *startPoint)
		} else {
			args = append(args, branch)
		}
		// checkout reads everything after -- as pathspecs, so the separator goes
		// last: the branch name before it is a ref, not a file.
		_, err := w.write(ctx, repo.root, append(args, "--")...)
		return err
	})
}

// RenameBranch renames a local branch. git updates the HEAD of whichever worktree
// has it checked out.
func (w *Writer) RenameBranch(ctx context.Context, repositoryRoot, name, newName string) error {
	return w.inRepository(ctx, repositoryRoot, func(repo repository) error {
		if err := w.checkBranchName(ctx, repo.root, newName); err != nil {
			return err
		}
		if !w.branchExists(ctx, repo.root, name) {
			return fmt.Errorf("%w: branch %q does not exist", ErrUnknownRevision, name)
		}
		_, err := w.write(ctx, repo.root, "branch", "-m", "--", name, newName)
		return err
	})
}

// PlanDeleteBranch plans deleting a branch. Without force the branch must be
// fully merged, which is what -d checks before refusing and naming the commits
// that would be lost.
func (w *Writer) PlanDeleteBranch(
	ctx context.Context, repositoryRoot, name string, force bool,
) (Plan, error) {
	repo, err := w.repository(ctx, repositoryRoot)
	if err != nil {
		return Plan{}, err
	}
	return w.deleteBranchPlan(ctx, repo, name, force)
}

func (w *Writer) deleteBranchPlan(
	ctx context.Context, repo repository, name string, force bool,
) (Plan, error) {
	if err := w.checkBranchName(ctx, repo.root, name); err != nil {
		return Plan{}, err
	}
	if !w.branchExists(ctx, repo.root, name) {
		return Plan{}, fmt.Errorf("%w: branch %q does not exist", ErrUnknownRevision, name)
	}
	// git refuses to delete a checked-out branch too; saying where it is beats
	// letting the refusal arrive after the dialog.
	if _, held := w.branchCheckedOutAt(ctx, repo.root, name); held {
		return Plan{}, fmt.Errorf("%w: branch %q is checked out", ErrInvalidOption, name)
	}
	if !force {
		merged, err := w.Reader().MergedBranches(ctx, repo.root, "HEAD")
		if err != nil {
			return Plan{}, err
		}
		if !contains(merged, name) {
			return Plan{}, fmt.Errorf("%w: %s", ErrBranchNotMerged, name)
		}
	}
	args := []string{"branch", "-d", "--", name}
	if force {
		args = []string{"branch", "-D", "--", name}
	}
	return w.newPlan([]string{repo.key}, Plan{
		Action: ActionBranchDelete, RepositoryRoot: repo.root,
		Impact: Impact{Paths: []string{name}}, Commands: []Command{{Dir: repo.root, Args: args}},
	}, func(ctx context.Context) (Result, error) {
		output, err := w.write(ctx, repo.root, args...)
		if err != nil {
			return Result{}, err
		}
		return Result{Action: ActionBranchDelete, Detail: firstLine(output.Stdout)}, nil
	})
}

// branchCheckedOutAt reports the worktree holding the branch.
func (w *Writer) branchCheckedOutAt(ctx context.Context, root, name string) (string, bool) {
	table, err := w.Reader().Worktrees(ctx, root)
	if err != nil {
		return "", false
	}
	for _, entry := range table {
		if entry.Branch == name {
			return entry.Path, true
		}
	}
	return "", false
}

func contains(list []string, value string) bool {
	for _, entry := range list {
		if entry == value {
			return true
		}
	}
	return false
}

// Fetch updates refs from a remote. With a refspec only that ref is written,
// which keeps a fetch from moving refs the caller did not ask about.
func (w *Writer) Fetch(ctx context.Context, repositoryRoot, remote, refspec string) error {
	return w.inRepository(ctx, repositoryRoot, func(repo repository) error {
		if err := checkRemote(remote); err != nil {
			return err
		}
		args := []string{"fetch", remote}
		if refspec != "" {
			if err := checkRefspec(refspec); err != nil {
				return err
			}
			args = append(args, refspec)
		}
		_, err := w.run(ctx, repo.root, networkTimeout, args...)
		return err
	})
}

// FetchAll fetches every remote and prunes deleted refs, which is the one fetch
// the client's "fetch branches" affordance means.
func (w *Writer) FetchAll(ctx context.Context, repositoryRoot string) error {
	return w.inRepository(ctx, repositoryRoot, func(repo repository) error {
		_, err := w.run(ctx, repo.root, networkTimeout, "fetch", "--all", "--prune")
		return err
	})
}

// MergeFastForward merges revision into the checkout at directory, refusing
// anything that would need a merge commit: a branch that drifted both ways is a
// decision for a terminal.
func (w *Writer) MergeFastForward(
	ctx context.Context, directory, revision string,
) (Result, error) {
	result := Result{Action: ActionMergeFastForward}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		// Fetch first: a merge against a stale tracking ref answers "already up to
		// date" for a branch the remote has moved on, which reads as success.
		if remote := w.remoteForRevision(ctx, repo.root, revision); remote != "" {
			if _, err := w.run(ctx, repo.root, networkTimeout, "fetch", "--", remote); err != nil {
				return fmt.Errorf("%w: %s", ErrFetchFailed, refusalText(err))
			}
		}
		if !w.revisionExists(ctx, repo.root, revision) {
			return fmt.Errorf("%w: %q", ErrUnknownRevision, revision)
		}
		output, err := w.write(ctx, repo.root, "merge", "--ff-only", "--", revision)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrNotFastForward, refusalText(err))
		}
		result.Detail = firstLine(output.Stdout)
		return nil
	})
	return result, err
}

// Merge brings revision into the checkout at directory. Unlike MergeFastForward
// it keeps a real merge commit when the histories diverged; a conflict stops the
// merge and is classified so the panel can say what happened.
func (w *Writer) Merge(
	ctx context.Context, directory, revision string,
) (Result, error) {
	result := Result{Action: ActionMerge}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if remote := w.remoteForRevision(ctx, repo.root, revision); remote != "" {
			if _, err := w.run(ctx, repo.root, networkTimeout, "fetch", "--", remote); err != nil {
				return fmt.Errorf("%w: %s", ErrFetchFailed, refusalText(err))
			}
		}
		if !w.revisionExists(ctx, repo.root, revision) {
			return fmt.Errorf("%w: %q", ErrUnknownRevision, revision)
		}
		output, err := w.write(ctx, repo.root, "merge", "--no-edit", "--", revision)
		if err != nil {
			return classifyHistory(err, "merge")
		}
		result.Detail = firstLine(output.Stdout)
		return nil
	})
	return result, err
}

// Rebase replays the current branch onto revision. Conflicts pause the rebase
// and surface ErrRebaseConflict so the operation banner can guide resolution.
func (w *Writer) Rebase(
	ctx context.Context, directory, revision string,
) (Result, error) {
	result := Result{Action: ActionRebase}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if !w.revisionExists(ctx, repo.root, revision) {
			return fmt.Errorf("%w: %q", ErrUnknownRevision, revision)
		}
		output, err := w.run(ctx, repo.root, rebaseTimeout, "rebase", "--", revision)
		if err != nil {
			return classifyHistory(err, "rebase")
		}
		result.Detail = firstLine(output.Stdout)
		return nil
	})
	return result, err
}

// checkRemote rejects a remote that would be read as an option or as a URL path.
func checkRemote(remote string) error {
	if remote == "" || strings.HasPrefix(remote, "-") ||
		strings.ContainsAny(remote, " \t\r\n:") {
		return fmt.Errorf("%w: remote %q", ErrInvalidOption, remote)
	}
	return nil
}

// checkRefspec refuses a refspec git would read as an option. A leading + is
// allowed: that is how a refspec spells a forced update.
func checkRefspec(refspec string) error {
	body := strings.TrimPrefix(refspec, "+")
	if body == "" || strings.HasPrefix(body, "-") || strings.ContainsAny(refspec, " \t\r\n") {
		return fmt.Errorf("%w: refspec %q", ErrInvalidOption, refspec)
	}
	return nil
}

// remoteForRevision is remoteOfRevision restricted to a configured remote: a
// local branch called feat/x must not read as remote "feat" and start a fetch
// for it.
func (w *Writer) remoteForRevision(ctx context.Context, root, revision string) string {
	remote := remoteOfRevision(revision)
	if remote == "" {
		return ""
	}
	output, err := w.query(ctx, root, "remote")
	if err != nil || output.Status != 0 {
		return ""
	}
	for _, name := range strings.Fields(output.Stdout) {
		if name == remote {
			return remote
		}
	}
	return ""
}

// remoteOfRevision names the remote a tracking revision belongs to: origin/main
// and origin/feature/x are origin's, while main and a bare sha are nobody's.
func remoteOfRevision(revision string) string {
	slash := strings.Index(revision, "/")
	if slash <= 0 {
		return ""
	}
	remote := revision[:slash]
	if remote == "." || strings.HasPrefix(remote, "-") {
		return ""
	}
	return remote
}
