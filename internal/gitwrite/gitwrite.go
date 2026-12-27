// Package gitwrite changes a repository: the index, commits, branches and
// worktrees. Reads stay in gitread; destructive writes are planned first and
// applied with a one-shot token.
package gitwrite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitx"
)

const (
	// DefaultTimeout bounds one write; a slower one is killed and reported.
	DefaultTimeout = 60 * time.Second
	// networkTimeout bounds a command that waits on a remote. It is separate and
	// longer than the local write budget: a slow remote should not be killed as if
	// it were a slow disk.
	networkTimeout = 300 * time.Second
	// rebaseTimeout bounds a history rewrite: it replays commits one at a time, and
	// killing it halfway leaves the repository inside an operation.
	rebaseTimeout = 2 * time.Minute
)

// Errors a caller decides on rather than reports verbatim.
var (
	ErrNoDirectory          = errors.New("gitwrite: a directory is required")
	ErrInvalidPath          = errors.New("gitwrite: a path must stay inside the repository")
	ErrInvalidOption        = errors.New("gitwrite: invalid option")
	ErrInvalidBranch        = errors.New("gitwrite: git rejects this branch name")
	ErrUnknownRevision      = errors.New("gitwrite: the revision does not exist")
	ErrEmptyMessage         = errors.New("gitwrite: a commit needs a message")
	ErrNoIdentity           = errors.New("gitwrite: git has no commit identity")
	ErrNoHead               = errors.New("gitwrite: the repository has no commit to go back to")
	ErrConflicted           = errors.New("gitwrite: a conflicted path has no single earlier version")
	ErrUntracked            = errors.New("gitwrite: an untracked path has nothing to restore")
	ErrNoPaths              = errors.New("gitwrite: no paths given")
	ErrDirtyWorktree        = errors.New("gitwrite: the worktree has uncommitted changes")
	ErrMainWorktree         = errors.New("gitwrite: the main worktree cannot be removed")
	ErrNotAWorktree         = errors.New("gitwrite: not a registered worktree")
	ErrPathExists           = errors.New("gitwrite: the path already exists")
	ErrManagedWorktreeLimit = errors.New("gitwrite: managed worktree limit reached")
	ErrBranchNotMerged      = errors.New("gitwrite: the branch is not fully merged")
	ErrNotFastForward       = errors.New("gitwrite: the branch cannot be fast-forwarded")
	ErrFetchFailed          = errors.New("gitwrite: the fetch failed")
	ErrTokenUnknown         = errors.New("gitwrite: unknown or already used plan token")
	ErrTokenExpired         = errors.New("gitwrite: the plan token has expired")

	// ErrNoUpstream reports that git has no destination to push to.
	ErrNoUpstream = errors.New("gitwrite: the branch has no upstream")
	// ErrNonFastForward reports a push the remote refused because its branch moved.
	ErrNonFastForward = errors.New("gitwrite: the remote branch has moved on")
	// ErrAuthFailed reports a remote that refused the credentials git has.
	ErrAuthFailed = errors.New("gitwrite: authentication failed")
	// ErrNetwork reports a remote that could not be reached.
	ErrNetwork = errors.New("gitwrite: the network operation failed")
	// ErrRebaseConflict reports a rebase that stopped on a conflict.
	ErrRebaseConflict = errors.New("gitwrite: the rebase stopped on a conflict")
	// ErrMergeConflict reports a merge that stopped on a conflict.
	ErrMergeConflict = errors.New("gitwrite: the merge stopped on a conflict")
	// ErrNothingToCommit reports git's own "nothing to commit" refusal.
	ErrNothingToCommit = errors.New("gitwrite: there is nothing to commit")
)

// Error is git refusing, with its own words kept: "nothing to commit" and
// "not fully merged" are refusals only git phrases precisely.
type Error struct {
	Command string
	Status  int
	Stderr  string
	Stdout  string
}

func (e *Error) Error() string { return "gitwrite: " + e.Command + ": " + e.Text() }

// Text is git's explanation, first stream first.
func (e *Error) Text() string {
	for _, stream := range []string{e.Stderr, e.Stdout} {
		if text := strings.TrimSpace(stream); text != "" {
			return text
		}
	}
	return fmt.Sprintf("git exited with status %d", e.Status)
}

// Writer runs the write commands and serialises them per repository.
type Writer struct {
	Runner  gitx.Runner
	Timeout time.Duration
	// PlanTTL overrides DefaultPlanTTL; zero uses it.
	PlanTTL time.Duration
	// Sessions counts the sessions still running in a worktree. Only the caller
	// knows; a plan reports the number so a confirmation can say it.
	Sessions func(repositoryRoot, worktreePath string) int
	// ManagedWorktreeLimit caps the managed worktrees kept under
	// .codebay-worktrees per repository. Zero uses DefaultManagedWorktreeLimit.
	ManagedWorktreeLimit int

	gates gateTable
	plans planTable
}

// sessions reports the caller's own count, or zero when it has no opinion.
func (w *Writer) sessions(repositoryRoot, worktreePath string) int {
	if w.Sessions == nil {
		return 0
	}
	return w.Sessions(repositoryRoot, worktreePath)
}

// New locates git, reporting gitx.ErrNotFound when there is none.
func New() (*Writer, error) {
	runner, err := gitx.NewRunner()
	if err != nil {
		return nil, err
	}
	return &Writer{Runner: *runner}, nil
}

// Reader returns a reader bound to the same executable, so a caller can read
// what a write just did.
func (w *Writer) Reader() gitread.Reader { return gitread.Reader{Runner: w.Runner} }

// run executes one invocation; a timeout of zero uses the writer's budget. A
// non-zero status becomes an *Error, because git refusing is an answer.
func (w *Writer) run(
	ctx context.Context, dir string, timeout time.Duration, args ...string,
) (gitx.Output, error) {
	return w.runWithEnv(ctx, dir, timeout, nil, args...)
}

// runWithEnv is run with extra environment entries; they override the runner's
// own by key, which is how a one-shot GIT_EDITOR reaches git without changing the
// writer. The timeout rules are run's.
func (w *Writer) runWithEnv(
	ctx context.Context, dir string, timeout time.Duration, env []string, args ...string,
) (gitx.Output, error) {
	if timeout <= 0 {
		timeout = w.Timeout
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	output, err := w.Runner.Run(ctx, gitx.Options{
		Dir: dir, Args: args, Timeout: timeout, Env: env,
	})
	if err != nil {
		return output, err
	}
	if output.Status != 0 {
		return output, &Error{Command: commandName(args), Status: output.Status,
			Stderr: output.Stderr, Stdout: output.Stdout}
	}
	return output, nil
}

// write is run with the writer's own budget.
func (w *Writer) write(ctx context.Context, dir string, args ...string) (gitx.Output, error) {
	return w.run(ctx, dir, 0, args...)
}

// query is a read a write needs first: it answers, it changes nothing.
func (w *Writer) query(ctx context.Context, dir string, args ...string) (gitx.Output, error) {
	return w.Runner.Query(ctx, dir, gitx.TierQuick, args...)
}

// repository is a working tree and the key its writes are serialised on.
type repository struct {
	root string
	// key is the resolved common git directory: worktrees share refs, so they
	// share a gate.
	key string
}

func (w *Writer) repository(ctx context.Context, directory string) (repository, error) {
	if strings.TrimSpace(directory) == "" {
		return repository{}, ErrNoDirectory
	}
	base, err := filepath.Abs(directory)
	if err != nil {
		return repository{}, fmt.Errorf("gitwrite: %s: %w", directory, err)
	}
	output, err := w.query(ctx, base, "rev-parse", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return repository{}, err
	}
	lines := strings.Split(strings.TrimRight(output.Stdout, "\r\n"), "\n")
	if output.Status != 0 || len(lines) < 2 || strings.TrimSpace(lines[0]) == "" {
		return repository{}, fmt.Errorf("%w: %s", gitread.ErrNotARepository, base)
	}
	common := strings.TrimSpace(lines[1])
	if !filepath.IsAbs(common) {
		common = filepath.Join(base, common)
	}
	return repository{
		root: resolveIfLocal(strings.TrimSpace(lines[0])),
		key:  resolveIfLocal(common),
	}, nil
}

// inRepository runs body while holding the repository's write gate.
func (w *Writer) inRepository(
	ctx context.Context, directory string, body func(repository) error,
) error {
	repo, err := w.repository(ctx, directory)
	if err != nil {
		return err
	}
	release, err := w.gates.hold(ctx, repo.key)
	if err != nil {
		return err
	}
	defer release()
	return body(repo)
}

// head is the commit HEAD names, false when there is none yet.
func (w *Writer) head(ctx context.Context, dir string) (string, bool) {
	output, err := w.query(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil || output.Status != 0 {
		return "", false
	}
	sha := strings.TrimSpace(output.Stdout)
	return sha, sha != ""
}

// emptyTree is this repository's empty tree: its hash depends on the object
// format, and mktree is the one command that answers for either.
func (w *Writer) emptyTree(ctx context.Context, dir string) (string, error) {
	output, err := w.query(ctx, dir, "mktree")
	tree := strings.TrimSpace(output.Stdout)
	if err != nil || output.Status != 0 || tree == "" {
		return "", fmt.Errorf("gitwrite: mktree in %s: %s", dir, output.FailureText())
	}
	return tree, nil
}

// checkBranchName runs git's own ref check: a name it refuses would otherwise
// reach the next command as an option or fail halfway through a group.
func (w *Writer) checkBranchName(ctx context.Context, dir, name string) error {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, " \t\r\n") {
		return fmt.Errorf("%w: %q", ErrInvalidBranch, name)
	}
	output, err := w.query(ctx, dir, "check-ref-format", "--branch", name)
	if err != nil {
		return err
	}
	if output.Status != 0 {
		return fmt.Errorf("%w: %q: %s", ErrInvalidBranch, name, output.FailureText())
	}
	return nil
}

func (w *Writer) branchExists(ctx context.Context, dir, name string) bool {
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	output, err := w.query(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+name)
	return err == nil && output.Status == 0
}

func (w *Writer) revisionExists(ctx context.Context, dir, revision string) bool {
	if revision == "" || strings.HasPrefix(revision, "-") {
		return false
	}
	output, err := w.query(ctx, dir, "rev-parse", "--verify", "--quiet", revision+"^{commit}")
	return err == nil && output.Status == 0
}

// cleanPaths checks repository-relative paths and de-duplicates them: an
// absolute path or one that climbs out would edit files outside the tree.
func cleanPaths(paths []string) ([]string, error) {
	seen := make(map[string]bool, len(paths))
	cleaned := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			return nil, fmt.Errorf("%w: an empty path", ErrInvalidPath)
		}
		normal := filepath.Clean(path)
		if filepath.IsAbs(path) || strings.HasPrefix(path, "~") ||
			normal == ".." || strings.HasPrefix(normal, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidPath, path)
		}
		if !seen[normal] {
			seen[normal] = true
			cleaned = append(cleaned, normal)
		}
	}
	return cleaned, nil
}

// commandName is the subcommand an invocation names, skipping global options.
func commandName(args []string) string {
	for index := 0; index < len(args); index++ {
		if args[index] == "-c" {
			index++
			continue
		}
		if !strings.HasPrefix(args[index], "-") {
			return args[index]
		}
	}
	return "git"
}

// resolveIfLocal resolves symlinks only when path itself exists on this host.
// A remote Linux path such as /home/user/repo does not exist locally on macOS,
// where walking up to /home would rewrite it into /System/Volumes/Data/home/...
// and break both remote host routing and remote git execution.
func resolveIfLocal(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

// resolveExisting resolves the symlinks of the nearest ancestor that exists, then
// re-appends what was cut off: /var and /private/var name one directory, and a
// pruned worktree's own path no longer exists to be resolved.
func resolveExisting(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	rest := ""
	for current := absolute; ; {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return absolute
		}
		rest = filepath.Join(filepath.Base(current), rest)
		current = parent
	}
}

func samePath(left, right string) bool {
	return resolveExisting(left) == resolveExisting(right)
}

// gateTable serialises writes per repository: git's index lock refuses a
// concurrent writer outright.
type gateTable struct {
	mu    sync.Mutex
	gates map[string]chan struct{}
}

func (t *gateTable) open(key string) chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gates == nil {
		t.gates = make(map[string]chan struct{})
	}
	gate, ok := t.gates[key]
	if !ok {
		gate = make(chan struct{}, 1)
		t.gates[key] = gate
	}
	return gate
}

// hold takes one gate per key in sorted order, so two groups holding the same
// repositories cannot deadlock.
func (t *gateTable) hold(ctx context.Context, keys ...string) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sorted := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if key != "" && !seen[key] {
			seen[key] = true
			sorted = append(sorted, key)
		}
	}
	sort.Strings(sorted)

	held := make([]chan struct{}, 0, len(sorted))
	for _, key := range sorted {
		gate := t.open(key)
		select {
		case gate <- struct{}{}:
			held = append(held, gate)
		case <-ctx.Done():
			t.release(held)
			return nil, ctx.Err()
		}
	}
	return func() { t.release(held) }, nil
}

func (t *gateTable) release(held []chan struct{}) {
	for index := len(held) - 1; index >= 0; index-- {
		<-held[index]
	}
}

func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// summaryLine is git's own one-line answer; some commands report on stderr, so a
// silent stdout falls back to it.
func summaryLine(output gitx.Output) string {
	if line := firstLine(output.Stdout); line != "" {
		return line
	}
	return firstLine(output.Stderr)
}
