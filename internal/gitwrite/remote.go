package gitwrite

import (
	"context"
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// PushOptions is one push. An empty Remote and Branch pushes the current branch
// to its configured upstream, which is the case git answers with "no configured
// push destination". TargetBranch, when set alongside Branch (or HEAD), pushes
// using the explicit refspec "<source>:<target>".
type PushOptions = protocol.GitPushOptions

// PullOptions is one pull. Rebase picks --rebase over --no-rebase; Autostash
// stashes a dirty worktree around the operation instead of refusing it.
type PullOptions = protocol.GitPullOptions

// networkGate is the gate a network command holds. It is separate from the
// repository's own gate, so a push waiting on a remote does not park every stage
// and commit behind it.
func networkGate(repo repository) string { return repo.key + "\x00network" }

// inNetwork runs body with the network gate, plus the repository gate when the
// command also rewrites the worktree. Keys are taken in sorted order, so a pull
// and a push on one repository cannot deadlock.
func (w *Writer) inNetwork(
	ctx context.Context, directory string, worktree bool, body func(repository) error,
) error {
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return err
	}
	keys := []string{networkGate(repo)}
	if worktree {
		keys = append(keys, repo.key)
	}
	release, err := w.gates.hold(ctx, keys...)
	if err != nil {
		return err
	}
	defer release()
	return body(repo)
}

// Push publishes a branch, optionally with tags. It never passes a bare --force:
// ForceWithLease is the one rewrite offered, because it refuses when the remote
// moved since this repository last looked.
func (w *Writer) Push(ctx context.Context, directory string, opt PushOptions) (Result, error) {
	result := Result{Action: ActionPush}
	args, err := pushArgs(opt)
	if err != nil {
		return result, err
	}
	err = w.inNetwork(ctx, directory, false, func(repo repository) error {
		if opt.Branch != "" {
			if err := w.checkBranchName(ctx, repo.root, opt.Branch); err != nil {
				return err
			}
		}
		if opt.TargetBranch != "" {
			if err := w.checkBranchName(ctx, repo.root, opt.TargetBranch); err != nil {
				return err
			}
		}
		output, err := w.run(ctx, repo.root, networkTimeout, args...)
		if err != nil {
			return classifyNetwork(err)
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

// Pull brings a remote branch in, rebasing or merging the local commits.
func (w *Writer) Pull(ctx context.Context, directory string, opt PullOptions) (Result, error) {
	result := Result{Action: ActionPull}
	args, err := pullArgs(opt)
	if err != nil {
		return result, err
	}
	err = w.inNetwork(ctx, directory, true, func(repo repository) error {
		if !opt.Autostash {
			status, err := w.Reader().ReadStatus(ctx, repo.root)
			if err != nil {
				return err
			}
			// Untracked files do not stop a pull; a tracked edit has to be stashed
			// or the pull would carry it or refuse it halfway through.
			if worktreeHasEdits(status) {
				return ErrDirtyWorktree
			}
		}
		if opt.Branch != "" {
			if err := w.checkBranchName(ctx, repo.root, opt.Branch); err != nil {
				return err
			}
		}
		output, err := w.run(ctx, repo.root, networkTimeout, args...)
		if err != nil {
			return classifyPull(err, opt.Rebase)
		}
		result.Detail = summaryLine(output)
		return nil
	})
	return result, err
}

// SetUpstream configures branch tracking for localBranch (HEAD when empty)
// against remote/branch. It writes the branch configuration directly, so it
// works before the remote-tracking ref exists locally, the same state a push
// with --set-upstream leaves behind.
func (w *Writer) SetUpstream(
	ctx context.Context, directory, remote, branch, localBranch string,
) (Result, error) {
	result := Result{}
	remote = strings.TrimSpace(remote)
	branch = strings.TrimSpace(branch)
	localBranch = strings.TrimSpace(localBranch)
	if remote == "" || branch == "" {
		return result, fmt.Errorf("%w: remote and branch are required", ErrInvalidOption)
	}
	if err := checkRemote(remote); err != nil {
		return result, err
	}
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if err := w.checkBranchName(ctx, repo.root, branch); err != nil {
			return err
		}
		if localBranch == "" {
			output, err := w.query(ctx, repo.root, "symbolic-ref", "--short", "-q", "HEAD")
			if err != nil {
				return err
			}
			localBranch = strings.TrimSpace(output.Stdout)
			if output.Status != 0 || localBranch == "" {
				return ErrNoHead
			}
		}
		if err := w.checkBranchName(ctx, repo.root, localBranch); err != nil {
			return err
		}
		if !w.branchExists(ctx, repo.root, localBranch) {
			return fmt.Errorf("%w: branch %q", ErrUnknownRevision, localBranch)
		}
		output, err := w.query(ctx, repo.root, "remote", "get-url", remote)
		if err != nil {
			return err
		}
		if output.Status != 0 {
			return fmt.Errorf("%w: remote %q", ErrUnknownRevision, remote)
		}
		if _, err := w.write(ctx, repo.root, "config",
			"branch."+localBranch+".remote", remote); err != nil {
			return err
		}
		if _, err := w.write(ctx, repo.root, "config",
			"branch."+localBranch+".merge", "refs/heads/"+branch); err != nil {
			return err
		}
		result.Detail = localBranch + " -> " + remote + "/" + branch
		return nil
	})
	return result, err
}

func pushArgs(opt PushOptions) ([]string, error) {
	if (opt.Branch != "" || opt.TargetBranch != "") && opt.Remote == "" {
		return nil, fmt.Errorf("%w: a branch needs a remote", ErrInvalidOption)
	}
	if opt.Remote != "" {
		if err := checkRemote(opt.Remote); err != nil {
			return nil, err
		}
	}
	args := []string{"push"}
	if opt.SetUpstream {
		args = append(args, "--set-upstream")
	}
	if opt.ForceWithLease {
		args = append(args, "--force-with-lease")
	}
	if opt.Tags {
		args = append(args, "--tags")
	}
	if opt.Remote != "" {
		args = append(args, opt.Remote)
	}
	switch {
	case opt.Branch != "" && opt.TargetBranch != "" && opt.Branch != opt.TargetBranch:
		args = append(args, opt.Branch+":"+opt.TargetBranch)
	case opt.Branch != "":
		args = append(args, opt.Branch)
	case opt.TargetBranch != "":
		args = append(args, "HEAD:"+opt.TargetBranch)
	}
	return args, nil
}

func pullArgs(opt PullOptions) ([]string, error) {
	if opt.Branch != "" && opt.Remote == "" {
		return nil, fmt.Errorf("%w: a branch needs a remote", ErrInvalidOption)
	}
	if opt.Remote != "" {
		if err := checkRemote(opt.Remote); err != nil {
			return nil, err
		}
	}
	args := []string{"pull", "--no-rebase"}
	if opt.Rebase {
		args[1] = "--rebase"
	}
	if opt.Autostash {
		args = append(args, "--autostash")
	}
	if opt.Remote != "" {
		args = append(args, opt.Remote)
	}
	if opt.Branch != "" {
		args = append(args, opt.Branch)
	}
	return args, nil
}

// worktreeHasEdits reports tracked changes a pull would have to reconcile; an
// untracked file is the user's to keep and does not stop a pull.
func worktreeHasEdits(status gitread.Status) bool {
	for _, change := range status.Changes {
		if change.Area != gitread.UntrackedArea {
			return true
		}
	}
	return false
}
