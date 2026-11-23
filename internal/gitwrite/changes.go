package gitwrite

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

// Stage puts paths into the index; an empty list is a no-op.
func (w *Writer) Stage(ctx context.Context, directory string, paths []string) error {
	return w.inRepository(ctx, directory, func(repo repository) error {
		cleaned, err := cleanPaths(paths)
		if err != nil || len(cleaned) == 0 {
			return err
		}
		_, err = w.write(ctx, repo.root, stageArgs(cleaned)...)
		return err
	})
}

// Unstage takes paths out of the index and leaves the worktree alone.
func (w *Writer) Unstage(ctx context.Context, directory string, paths []string) error {
	return w.inRepository(ctx, directory, func(repo repository) error {
		cleaned, err := cleanPaths(paths)
		if err != nil || len(cleaned) == 0 {
			return err
		}
		return w.unstage(ctx, repo, cleaned)
	})
}

func (w *Writer) unstage(ctx context.Context, repo repository, paths []string) error {
	revision := "HEAD"
	if _, ok := w.head(ctx, repo.root); !ok {
		tree, err := w.emptyTree(ctx, repo.root)
		if err != nil {
			return err
		}
		revision = tree
	}
	_, err := w.write(ctx, repo.root, unstageArgs(revision, paths)...)
	return err
}

// Every path-taking command carries --literal-pathspecs, so a file called
// "star*.txt" matches only itself, and --, so a path named like an option is a
// path.

func stageArgs(paths []string) []string {
	return append([]string{"--literal-pathspecs", "add", "--"}, paths...)
}

func unstageArgs(revision string, paths []string) []string {
	return append([]string{"--literal-pathspecs", "reset", "--quiet", revision, "--"}, paths...)
}

// discardArgs restores both sides, so a staged deletion, a staged edit and an
// edit on top of a staged one all land back on HEAD together.
func discardArgs(paths []string) []string {
	args := []string{"--literal-pathspecs", "restore", "--source=HEAD", "--staged", "--worktree", "--"}
	return append(args, paths...)
}

// PlanDiscard plans throwing paths away. Only tracked paths are accepted: an
// untracked file is deleted rather than restored, and a conflict has no single
// earlier version to go back to.
func (w *Writer) PlanDiscard(ctx context.Context, directory string, paths []string) (Plan, error) {
	if len(paths) == 0 {
		return Plan{}, ErrNoPaths
	}
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return Plan{}, err
	}
	return w.discardPlan(ctx, repo, paths)
}

// discardTargets resolves the paths to hand to restore: a rename needs both of
// its paths, or the source stays staged as a deletion.
func discardTargets(changes []gitread.FileChange, paths []string) ([]string, error) {
	byPath := make(map[string][]gitread.FileChange, len(changes))
	for _, change := range changes {
		byPath[change.Path] = append(byPath[change.Path], change)
	}
	var targets []string
	seen := make(map[string]bool, len(paths))
	add := func(path string) {
		if path != "" && !seen[path] {
			seen[path] = true
			targets = append(targets, path)
		}
	}
	for _, path := range paths {
		tracked := false
		for _, row := range byPath[path] {
			switch row.Area {
			case gitread.Conflicted:
				return nil, fmt.Errorf("%w: %q", ErrConflicted, path)
			case gitread.UntrackedArea:
			default:
				tracked = true
				if row.Kind == gitread.Renamed {
					add(row.OriginalPath)
				}
			}
		}
		// A path with no row is already clean; an untracked one has nothing to
		// go back to.
		if len(byPath[path]) > 0 && !tracked {
			return nil, fmt.Errorf("%w: %q", ErrUntracked, path)
		}
		if tracked {
			add(path)
		}
	}
	return targets, nil
}

// Commit is what a successful commit published.
type Commit struct {
	Hash string
	// Summary is git's own first line, e.g. "[main abc1234] add a file".
	Summary string
}

// CommitOptions is one commit's message and the flags git offers around it.
type CommitOptions struct {
	Message    string
	Amend      bool
	SignOff    bool
	AllowEmpty bool
}

// Commit commits the index and nothing else. git's refusal arrives as *Error, so
// "nothing to commit" and a failing hook reach the caller in git's own words.
func (w *Writer) Commit(ctx context.Context, directory, message string) (Commit, error) {
	return w.CommitWith(ctx, directory, CommitOptions{Message: message})
}

// CommitWith commits the index with the caller's flags. A nothing-to-commit
// refusal keeps both the sentinel and git's text: a caller can branch on
// ErrNothingToCommit, and IsNothingStaged still reads the *Error.
func (w *Writer) CommitWith(
	ctx context.Context, directory string, opt CommitOptions,
) (Commit, error) {
	if strings.TrimSpace(opt.Message) == "" {
		return Commit{}, ErrEmptyMessage
	}
	var commit Commit
	err := w.inRepository(ctx, directory, func(repo repository) error {
		if err := w.checkIdentity(ctx, repo.root); err != nil {
			return err
		}
		args := []string{"commit", "-m", opt.Message}
		if opt.Amend {
			args = append(args, "--amend")
		}
		if opt.SignOff {
			args = append(args, "--signoff")
		}
		if opt.AllowEmpty {
			args = append(args, "--allow-empty")
		}
		output, err := w.write(ctx, repo.root, append(args, "--")...)
		if err != nil {
			if IsNothingStaged(err) {
				// Two wrapped errors: the sentinel for branching, the *Error for
				// git's own words and for IsNothingStaged.
				return fmt.Errorf("%w: %w", ErrNothingToCommit, err)
			}
			return err
		}
		commit.Summary = firstLine(output.Stdout)
		commit.Hash, _ = w.head(ctx, repo.root)
		if commit.Summary == "" {
			commit.Summary = "Committed."
		}
		return nil
	})
	return commit, err
}

// checkIdentity reports a missing user.name/user.email before git writes its
// advice text. useConfigOnly disables git's hostname fallback, which would
// otherwise commit as "user@host" without anyone asking.
func (w *Writer) checkIdentity(ctx context.Context, dir string) error {
	output, err := w.query(ctx, dir, "-c", "user.useConfigOnly=true", "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return err
	}
	if output.Status != 0 {
		return fmt.Errorf("%w: %s", ErrNoIdentity, output.FailureText())
	}
	return nil
}

// IsNothingStaged reports git's "nothing to commit" refusal, which a panel shows
// as information rather than as a failure.
func IsNothingStaged(err error) bool {
	var refusal *Error
	if !errors.As(err, &refusal) {
		return false
	}
	text := strings.ToLower(refusal.Text())
	return strings.Contains(text, "nothing to commit") ||
		strings.Contains(text, "nothing added to commit") ||
		strings.Contains(text, "no changes added to commit")
}

// impactOf counts a status the way a plan shows it.
func impactOf(status gitread.Status) Impact {
	impact := Impact{Branch: status.Branch, Dirty: len(status.Changes) > 0}
	for _, change := range status.Changes {
		switch change.Area {
		case gitread.Conflicted:
			impact.Conflicted++
		case gitread.UntrackedArea:
			impact.Untracked++
		default:
			impact.Tracked++
		}
	}
	return impact
}
