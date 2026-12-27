package gitwrite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

// AddWorktreeOptions is one worktree to add. The caller names the path and the
// branch; nothing here invents either.
type AddWorktreeOptions struct {
	RepositoryRoot string
	// Path is where the worktree's directory goes; it must be absolute.
	Path string
	// Branch is checked out, created at StartPoint when it does not exist.
	Branch string
	// StartPoint is where a new branch starts; empty means HEAD.
	StartPoint string
}

// AddedWorktree is what one add produced.
type AddedWorktree struct {
	RepositoryRoot string
	Path           string
	Branch         string
	// CreatedBranch reports that this call made the branch, so a rollback knows it
	// may remove it.
	CreatedBranch bool
	// Reused reports that an existing registered worktree at Path was returned
	// instead of creating another one.
	Reused bool
}

const (
	// ManagedWorktreeDir is the per-repository directory whose CodeBay-managed
	// worktrees are counted against the limit. User-created worktrees elsewhere
	// (for example .worktrees) are not counted.
	ManagedWorktreeDir = ".codebay-worktrees"
	// DefaultManagedWorktreeLimit bounds how many managed worktrees one repository
	// may keep when Writer.ManagedWorktreeLimit is zero.
	DefaultManagedWorktreeLimit = 3
)

// managedWorktreeGates serialises counting and creating managed worktrees across
// Writer instances too, because the daemon and App may each hold a Writer.
var managedWorktreeGates gateTable

func (w *Writer) managedWorktreeLimit() int {
	if w.ManagedWorktreeLimit > 0 {
		return w.ManagedWorktreeLimit
	}
	return DefaultManagedWorktreeLimit
}

// isManagedWorktreePath reports whether path is one of the worktrees CodeBay
// manages under the repository's .codebay-worktrees directory.
func isManagedWorktreePath(repoRoot, path string) bool {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return false
	}
	root := resolveExisting(filepath.Join(repoRoot, ManagedWorktreeDir))
	target := resolveExisting(path)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func countManagedWorktrees(repoRoot string, table []gitread.Worktree) int {
	count := 0
	for _, entry := range table {
		if samePath(entry.Path, repoRoot) {
			continue
		}
		if isManagedWorktreePath(repoRoot, entry.Path) {
			count++
		}
	}
	return count
}

// AddWorktree registers a worktree and checks Branch out in it. A branch this
// call created is deleted again when the add fails, so a refusal leaves no ref
// behind that the caller never asked for.
func (w *Writer) AddWorktree(
	ctx context.Context, options AddWorktreeOptions,
) (AddedWorktree, error) {
	var added AddedWorktree
	err := w.inRepository(ctx, options.RepositoryRoot, func(repo repository) error {
		var err error
		added, err = w.addWorktree(ctx, repo, options)
		return err
	})
	return added, err
}

// mainWorktreeRoot returns the repository's main working tree root. repo.root
// is only the checkout that was addressed, which may be a linked worktree or a
// nested directory; managed worktrees always live under the main tree's
// .codebay-worktrees directory.
func (w *Writer) mainWorktreeRoot(ctx context.Context, repo repository) (string, error) {
	table, err := w.Reader().Worktrees(ctx, repo.root)
	if err != nil {
		return "", err
	}
	if len(table) > 0 && !table[0].Bare && strings.TrimSpace(table[0].Path) != "" {
		return resolveExisting(table[0].Path), nil
	}
	return repo.root, nil
}

func (w *Writer) addWorktree(
	ctx context.Context, repo repository, options AddWorktreeOptions,
) (AddedWorktree, error) {
	if strings.TrimSpace(options.Path) == "" || !filepath.IsAbs(options.Path) {
		return AddedWorktree{}, checkPathError(options.Path)
	}
	cleaned := filepath.Clean(options.Path)
	mainRoot, err := w.mainWorktreeRoot(ctx, repo)
	if err != nil {
		return AddedWorktree{}, err
	}
	managed := isManagedWorktreePath(mainRoot, cleaned)
	if managed {
		release, err := managedWorktreeGates.hold(ctx, repo.key)
		if err != nil {
			return AddedWorktree{}, err
		}
		defer release()
		table, err := w.Reader().Worktrees(ctx, mainRoot)
		if err != nil {
			return AddedWorktree{}, err
		}
		if entry, ok := findWorktree(table, cleaned); ok {
			if entry.Branch != options.Branch {
				return AddedWorktree{}, fmt.Errorf("%w: %s is checked out on %q",
					ErrPathExists, entry.Path, entry.Branch)
			}
			return AddedWorktree{RepositoryRoot: mainRoot, Path: entry.Path,
				Branch: entry.Branch, Reused: true}, nil
		}
		limit := w.managedWorktreeLimit()
		if count := countManagedWorktrees(mainRoot, table); count >= limit {
			return AddedWorktree{}, fmt.Errorf("%w: %s has %d managed worktrees under %s (limit %d); reuse or remove one explicitly",
				ErrManagedWorktreeLimit, mainRoot, count, ManagedWorktreeDir, limit)
		}
	}
	path, err := checkNewPath(options.Path)
	if err != nil {
		return AddedWorktree{}, err
	}
	if err := w.checkBranchName(ctx, repo.root, options.Branch); err != nil {
		return AddedWorktree{}, err
	}
	resultRoot := repo.root
	if managed {
		resultRoot = mainRoot
	}
	added := AddedWorktree{
		RepositoryRoot: resultRoot, Path: path, Branch: options.Branch,
		CreatedBranch: !w.branchExists(ctx, repo.root, options.Branch),
	}
	if added.CreatedBranch && options.StartPoint != "" &&
		!w.revisionExists(ctx, repo.root, options.StartPoint) {
		return AddedWorktree{}, fmt.Errorf("%w: %q in %s",
			ErrUnknownRevision, options.StartPoint, repo.root)
	}
	if _, err := w.write(ctx, repo.root,
		worktreeAddArgs(path, added.Branch, options.StartPoint, added.CreatedBranch)...,
	); err != nil {
		if added.CreatedBranch {
			// git may create the ref before refusing the checkout.
			_, _ = w.write(ctx, repo.root, "branch", "-D", "--", added.Branch)
		}
		return AddedWorktree{}, err
	}
	return added, nil
}

// worktreeAddArgs spells one add. With a full ref instead of a branch name git
// checks out a detached HEAD, so the short name is the one that keeps the branch.
func worktreeAddArgs(path, branch, startPoint string, create bool) []string {
	if !create {
		return []string{"worktree", "add", "--", path, branch}
	}
	args := []string{"worktree", "add", "-b", branch, "--", path}
	if startPoint != "" {
		args = append(args, startPoint)
	}
	return args
}

func checkPathError(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%w: a worktree needs a path", ErrInvalidPath)
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: %q is not absolute", ErrInvalidPath, path)
	}
	return nil
}

// checkNewPath validates a destination that must not exist yet.
func checkNewPath(path string) (string, error) {
	if err := checkPathError(path); err != nil {
		return "", err
	}
	cleaned := filepath.Clean(path)
	info, err := os.Stat(cleaned)
	switch {
	case err == nil && info.IsDir():
		return "", fmt.Errorf("%w: %s is a directory", ErrPathExists, cleaned)
	case err == nil:
		return "", fmt.Errorf("%w: %s is a file", ErrPathExists, cleaned)
	case !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("gitwrite: %s: %w", cleaned, err)
	}
	return cleaned, nil
}

// PlanRemoveWorktree plans deleting a worktree. A worktree with uncommitted or
// untracked files is refused unless force is set, because those files are gone
// once the directory is.
func (w *Writer) PlanRemoveWorktree(
	ctx context.Context, repositoryRoot, path string, force bool,
) (Plan, error) {
	if strings.TrimSpace(path) == "" {
		return Plan{}, fmt.Errorf("%w: a worktree needs a path", ErrInvalidPath)
	}
	repo, err := w.repository(ctx, repositoryRoot)
	if err != nil {
		return Plan{}, err
	}
	return w.removeWorktreePlan(ctx, repo, path, force)
}

// removeWorktreePlan describes one removal. The apply re-derives the command,
// since a plan is a claim about a directory that may have gone since.
func (w *Writer) removeWorktreePlan(
	ctx context.Context, repo repository, path string, force bool,
) (Plan, error) {
	target := filepath.Clean(path)
	table, err := w.Reader().Worktrees(ctx, repo.root)
	if err != nil {
		return Plan{}, err
	}
	entry, ok := findWorktree(table, target)
	if !ok {
		return Plan{}, fmt.Errorf("%w: %s", ErrNotAWorktree, target)
	}
	if samePath(entry.Path, repo.root) {
		return Plan{}, fmt.Errorf("%w: %s", ErrMainWorktree, target)
	}
	impact, err := w.worktreeChanges(ctx, entry.Path)
	if err != nil {
		return Plan{}, err
	}
	impact.WorktreePath, impact.WorktreeBranch = entry.Path, entry.Branch
	impact.RunningSessions = w.sessions(repo.root, entry.Path)
	if !force && impact.Dirty {
		return Plan{}, fmt.Errorf("%w: %s has %d changed paths",
			ErrDirtyWorktree, entry.Path, impact.Total())
	}
	return w.newPlan([]string{repo.key}, Plan{
		Action: ActionWorktreeRemove, RepositoryRoot: repo.root,
		Impact: impact, Commands: removeWorktreeCommands(repo.root, entry.Path, force),
	}, func(ctx context.Context) (Result, error) {
		command := removeWorktreeCommands(repo.root, entry.Path, force)[0]
		output, err := w.write(ctx, command.Dir, command.Args...)
		if err != nil {
			return Result{}, err
		}
		return Result{Action: ActionWorktreeRemove, Detail: firstLine(output.Stdout),
			Paths: []string{entry.Path}}, nil
	})
}

// worktreeChanges reads a worktree's change list; a directory that is already
// gone has nothing left in it to lose.
func (w *Writer) worktreeChanges(ctx context.Context, path string) (Impact, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return Impact{}, nil
	}
	status, err := w.Reader().ReadStatus(ctx, path)
	if errors.Is(err, gitread.ErrNotARepository) {
		return Impact{}, nil
	}
	if err != nil {
		return Impact{}, err
	}
	return impactOf(status), nil
}

// removeWorktreeCommands is what the plan says it would run. A directory that is
// already gone is pruned instead: worktree remove refuses a path it cannot see,
// while the administrative entry is what still needs clearing.
func removeWorktreeCommands(root, path string, force bool) []Command {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return []Command{{Dir: root, Args: []string{"worktree", "prune"}}}
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	return []Command{{Dir: root, Args: append(args, "--", path)}}
}

// PruneWorktrees clears the administrative entries whose directories are gone.
func (w *Writer) PruneWorktrees(ctx context.Context, repositoryRoot string) (Result, error) {
	result := Result{Action: ActionWorktreeRemove}
	err := w.inRepository(ctx, repositoryRoot, func(repo repository) error {
		output, err := w.write(ctx, repo.root, "worktree", "prune", "--verbose")
		result.Detail = firstLine(output.Stdout)
		return err
	})
	return result, err
}

// ListWorktrees is git's worktree table, read through gitread so the two layers
// cannot disagree about its shape.
func (w *Writer) ListWorktrees(
	ctx context.Context, repositoryRoot string,
) ([]gitread.Worktree, error) {
	return w.Reader().Worktrees(ctx, repositoryRoot)
}

// findWorktree matches an entry by path, tolerating the symlinks git resolves.
func findWorktree(table []gitread.Worktree, path string) (gitread.Worktree, bool) {
	for _, entry := range table {
		if samePath(entry.Path, path) {
			return entry, true
		}
	}
	return gitread.Worktree{}, false
}

// GroupMember is one repository of a worktree group.
type GroupMember struct {
	RepositoryRoot string
	// Path is where this member's worktree goes; empty means Root/Directory.
	Path string
	// Directory is the leaf name under the group root.
	Directory string
}

// GroupOptions is one worktree group: several repositories on one branch under
// one directory.
type GroupOptions struct {
	// Root is the directory the members go under; the caller names it.
	Root       string
	Branch     string
	StartPoint string
	Members    []GroupMember
}

// PlanWorktreeGroup plans adding one worktree per repository, all or nothing.
// Every repository is checked before anything is created: a group whose sixth
// member cannot be added must not leave five worktrees behind.
func (w *Writer) PlanWorktreeGroup(ctx context.Context, options GroupOptions) (Plan, error) {
	if len(options.Members) == 0 {
		return Plan{}, ErrNoPaths
	}
	if strings.TrimSpace(options.Branch) == "" {
		return Plan{}, fmt.Errorf("%w: a group needs a branch", ErrInvalidBranch)
	}
	root, err := checkGroupRoot(options.Root)
	if err != nil {
		return Plan{}, err
	}
	return w.planGroup(ctx, root, options)
}

// checkGroupRoot validates the container the members go under. It may already
// exist — it is a directory of worktrees, not a checkout — but it may not be a
// file.
func checkGroupRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" || !filepath.IsAbs(root) {
		return "", fmt.Errorf("%w: the group root must be absolute", ErrInvalidPath)
	}
	cleaned := filepath.Clean(root)
	info, err := os.Stat(cleaned)
	switch {
	case err == nil && !info.IsDir():
		return "", fmt.Errorf("%w: %s is a file", ErrPathExists, cleaned)
	case err == nil, errors.Is(err, os.ErrNotExist):
		return cleaned, nil
	default:
		return "", fmt.Errorf("gitwrite: %s: %w", cleaned, err)
	}
}

// groupTarget is one member resolved against its repository.
type groupTarget struct {
	repo   repository
	path   string
	create bool
}

func (w *Writer) planGroup(
	ctx context.Context, root string, options GroupOptions,
) (Plan, error) {
	targets := make([]groupTarget, 0, len(options.Members))
	repos := make(map[string]bool, len(options.Members))
	paths := make(map[string]bool, len(options.Members))
	impact := Impact{Creates: make([]string, 0, len(options.Members))}

	for _, member := range options.Members {
		repo, err := w.repository(ctx, member.RepositoryRoot)
		if err != nil {
			return Plan{}, err
		}
		if repos[repo.key] {
			return Plan{}, fmt.Errorf("%w: %s is listed twice", ErrInvalidOption, repo.root)
		}
		repos[repo.key] = true
		if err := w.checkBranchName(ctx, repo.root, options.Branch); err != nil {
			return Plan{}, err
		}
		path := member.Path
		if strings.TrimSpace(path) == "" {
			name := member.Directory
			if name == "" {
				name = filepath.Base(repo.root)
			}
			path = filepath.Join(root, name)
		}
		resolved, err := checkNewPath(path)
		if err != nil {
			return Plan{}, err
		}
		if paths[resolved] {
			return Plan{}, fmt.Errorf("%w: %s is listed twice", ErrInvalidOption, resolved)
		}
		paths[resolved] = true
		// A start point only some members have is no start point: the group would
		// branch from different commits.
		if options.StartPoint != "" && !w.revisionExists(ctx, repo.root, options.StartPoint) {
			return Plan{}, fmt.Errorf("%w: %q in %s",
				ErrUnknownRevision, options.StartPoint, repo.root)
		}
		status, err := w.Reader().ReadStatus(ctx, repo.root)
		if err != nil {
			return Plan{}, err
		}
		changes := impactOf(status)
		impact.Tracked += changes.Tracked
		impact.Untracked += changes.Untracked
		impact.Conflicted += changes.Conflicted
		targets = append(targets, groupTarget{
			repo: repo, path: resolved, create: !w.branchExists(ctx, repo.root, options.Branch),
		})
		impact.Creates = append(impact.Creates, resolved+" ("+options.Branch+")")
		impact.RunningSessions += w.sessions(repo.root, repo.root)
	}
	impact.Dirty = impact.Total() > 0

	keys := make([]string, 0, len(targets))
	commands := make([]Command, 0, len(targets))
	for _, target := range targets {
		keys = append(keys, target.repo.key)
		commands = append(commands, Command{Dir: target.repo.root,
			Args: worktreeAddArgs(target.path, options.Branch, options.StartPoint, target.create)})
	}
	sort.Strings(keys)

	return w.newPlan(keys, Plan{
		Action: ActionWorktreeGroupAdd, RepositoryRoot: root, Impact: impact, Commands: commands,
	}, func(ctx context.Context) (Result, error) {
		return w.applyGroup(ctx, targets, options.Branch, options.StartPoint)
	})
}

// applyGroup creates every member and rolls the whole group back on the first
// failure: a group is one workspace, and a half-made one is worse than none.
func (w *Writer) applyGroup(
	ctx context.Context, targets []groupTarget, branch, startPoint string,
) (Result, error) {
	created := make([]AddedWorktree, 0, len(targets))
	for _, target := range targets {
		added, err := w.addWorktree(ctx, target.repo, AddWorktreeOptions{
			RepositoryRoot: target.repo.root, Path: target.path,
			Branch: branch, StartPoint: startPoint,
		})
		if err != nil {
			w.rollbackGroup(ctx, created)
			return Result{}, err
		}
		created = append(created, added)
	}
	paths := make([]string, 0, len(created))
	for _, added := range created {
		paths = append(paths, added.Path)
	}
	return Result{Action: ActionWorktreeGroupAdd, Paths: paths}, nil
}

// rollbackGroup undoes this call's worktrees and the branches it created, in
// reverse. An existing branch is never deleted: the group did not make it.
func (w *Writer) rollbackGroup(ctx context.Context, created []AddedWorktree) {
	for index := len(created) - 1; index >= 0; index-- {
		added := created[index]
		if added.Reused {
			continue
		}
		repo, err := w.repository(ctx, added.RepositoryRoot)
		if err != nil {
			continue
		}
		_, _ = w.write(ctx, repo.root, "worktree", "remove", "--force", "--", added.Path)
		if added.CreatedBranch {
			_, _ = w.write(ctx, repo.root, "branch", "-D", "--", added.Branch)
		}
	}
}
