package gitwrite

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// DefaultPlanTTL is how long a plan stays applicable: enough to read a
// confirmation, short enough that it is not applied to a repository that moved on.
const DefaultPlanTTL = 5 * time.Minute

// Action names one operation a plan describes.
type Action string

const (
	// ActionDiscard restores paths to HEAD, throwing uncommitted work away.
	ActionDiscard Action = "discard"
	// ActionClean deletes untracked files and directories from disk.
	ActionClean Action = "clean"
	// ActionWorktreeRemove deletes a worktree's directory and admin entry.
	ActionWorktreeRemove Action = "worktree.remove"
	// ActionWorktreeGroupAdd creates one worktree per repository, all or nothing.
	ActionWorktreeGroupAdd Action = "worktree.groupAdd"
	// ActionBranchDelete deletes a branch ref.
	ActionBranchDelete Action = "branch.delete"
	// ActionMergeFastForward moves a checkout forward, without a merge commit.
	ActionMergeFastForward Action = "branch.mergeFastForward"
	// ActionMerge brings a branch into the current checkout, with a merge commit
	// when the histories diverged.
	ActionMerge Action = "branch.merge"
	// ActionRebase replays the current branch onto another revision.
	ActionRebase Action = "branch.rebase"
	// ActionPush publishes a branch to a remote.
	ActionPush Action = "network.push"
	// ActionPull brings a remote branch in.
	ActionPull Action = "network.pull"
	// ActionOperationContinue resumes a stopped merge, rebase, cherry-pick or revert.
	ActionOperationContinue Action = "operation.continue"
	// ActionOperationAbort abandons one and returns the worktree to where it started.
	ActionOperationAbort Action = "operation.abort"
	// ActionOperationSkip drops the commit the operation stopped on and resumes.
	ActionOperationSkip Action = "operation.skip"
	// ActionCherryPick applies one commit onto the current branch.
	ActionCherryPick Action = "history.cherryPick"
	// ActionRevert reverses one commit with a new commit.
	ActionRevert Action = "history.revert"
	// ActionReset moves the branch to another commit, keeping what the mode keeps.
	ActionReset Action = "history.reset"
	// ActionUncommit undoes the newest commit and keeps its changes staged.
	ActionUncommit Action = "history.uncommit"
	// ActionStashPush stashes the tracked changes.
	ActionStashPush Action = "stash.push"
	// ActionStashPop restores the newest stash.
	ActionStashPop Action = "stash.pop"
	// ActionStashApply applies a stash entry without dropping it.
	ActionStashApply Action = "stash.apply"
	// ActionStashDrop deletes a stash entry.
	ActionStashDrop Action = "stash.drop"
	// ActionTagCreate creates a tag, lightweight or annotated.
	ActionTagCreate Action = "tag.create"
	// ActionTagDelete deletes a tag locally.
	ActionTagDelete Action = "tag.delete"
)

// Impact is what a plan says the action would touch.
type Impact struct {
	// Branch is HEAD's branch, empty on a detached HEAD.
	Branch     string
	Dirty      bool
	Tracked    int
	Untracked  int
	Conflicted int
	// Paths are the paths the action rewrites or deletes.
	Paths []string
	// Creates are the worktrees and branches the action would add.
	Creates []string
	// WorktreePath and WorktreeBranch name the worktree a removal is about.
	WorktreePath   string
	WorktreeBranch string
	// RunningSessions belongs to the caller: a session holding files open in the
	// worktree is a reason to hesitate, and only the caller can count them.
	RunningSessions int
	// Moves are the refs the action would move, spelled "ref -> target".
	Moves []string
	// LostCommits counts the commits the action would leave unreachable.
	LostCommits int
}

// Total is every changed path the impact counted.
func (i Impact) Total() int { return i.Tracked + i.Untracked + i.Conflicted }

// Command is one git invocation a plan would run. It is data, never a shell
// string: the same words reach exec as separate arguments.
type Command struct {
	Dir  string
	Args []string
}

// String renders the command for display only; nothing here is handed to a shell.
func (c Command) String() string {
	parts := []string{"git"}
	if c.Dir != "" {
		parts = append(parts, "-C", quoteForDisplay(c.Dir))
	}
	for _, arg := range c.Args {
		parts = append(parts, quoteForDisplay(arg))
	}
	return strings.Join(parts, " ")
}

func quoteForDisplay(arg string) string {
	if arg == "" {
		return "''"
	}
	if strings.ContainsAny(arg, " \t\n\"'$&|;<>()*?[]{}") {
		return "'" + strings.ReplaceAll(arg, "'", "'\\\\''") + "'"
	}
	return arg
}

// Plan is a destructive operation described but not performed. Applying it needs
// the token, which is good for exactly one call.
type Plan struct {
	Token          string
	Action         Action
	RepositoryRoot string
	// Destructive is always true: only operations that can lose work are planned.
	Destructive bool
	Impact      Impact
	Commands    []Command
	ExpiresAt   time.Time
}

// Result is what applying a plan did.
type Result struct {
	Action Action
	// Detail is git's own summary text, trimmed; empty for a silent command.
	Detail string
	// Paths are the worktrees or paths the action touched.
	Paths []string
}

type planEntry struct {
	keys    []string
	apply   func(context.Context) (Result, error)
	expires time.Time
}

// planTable holds the outstanding plans. In memory only: a token that does not
// outlive the process is one nobody can replay after a restart.
type planTable struct {
	mu      sync.Mutex
	entries map[string]planEntry
}

func (t *planTable) put(entry planEntry, ttl time.Duration) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = make(map[string]planEntry)
	}
	for existing, stale := range t.entries {
		if now.After(stale.expires) {
			delete(t.entries, existing)
		}
	}
	entry.expires = now.Add(ttl)
	t.entries[token] = entry
	return token, nil
}

// take removes an entry and answers it: a plan is consumed whether or not
// applying it succeeds, so a failed apply cannot be retried behind the caller.
func (t *planTable) take(token string) (planEntry, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.entries[token]
	if !ok {
		return planEntry{}, ErrTokenUnknown
	}
	delete(t.entries, token)
	if time.Now().After(entry.expires) {
		return planEntry{}, ErrTokenExpired
	}
	return entry, nil
}

// newToken is 128 random bits as hex: a token that could be guessed would turn
// "apply once" into "apply anything".
func newToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("gitwrite: plan token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// Apply performs the plan the token names. The token is spent even when the
// operation fails: what was confirmed is one attempt, not a standing order.
func (w *Writer) Apply(ctx context.Context, token string) (Result, error) {
	entry, err := w.plans.take(token)
	if err != nil {
		return Result{}, err
	}
	release, err := w.gates.hold(ctx, entry.keys...)
	if err != nil {
		return Result{}, err
	}
	defer release()
	return entry.apply(ctx)
}

// newPlan registers the apply a plan describes and answers the plan with a token.
func (w *Writer) newPlan(
	keys []string, plan Plan, apply func(context.Context) (Result, error),
) (Plan, error) {
	ttl := w.planTTL()
	token, err := w.plans.put(planEntry{keys: keys, apply: apply}, ttl)
	if err != nil {
		return Plan{}, err
	}
	plan.Token = token
	plan.Destructive = true
	plan.ExpiresAt = time.Now().Add(ttl)
	return plan, nil
}

func (w *Writer) planTTL() time.Duration {
	if w.PlanTTL > 0 {
		return w.PlanTTL
	}
	return DefaultPlanTTL
}

// discardPlan describes throwing paths away and registers the apply that does it.
func (w *Writer) discardPlan(ctx context.Context, repo repository, paths []string) (Plan, error) {
	cleaned, err := cleanPaths(paths)
	if err != nil {
		return Plan{}, err
	}
	if len(cleaned) == 0 {
		return Plan{}, ErrNoPaths
	}
	if _, ok := w.head(ctx, repo.root); !ok {
		return Plan{}, fmt.Errorf("%w: %s", ErrNoHead, repo.root)
	}
	status, err := w.Reader().ReadStatusFast(ctx, repo.root)
	if err != nil {
		return Plan{}, err
	}
	targets, err := discardTargets(status.Changes, cleaned)
	if err != nil {
		return Plan{}, err
	}
	impact := impactOf(status)
	impact.Paths = targets
	commands := []Command{}
	if len(targets) > 0 {
		commands = append(commands, Command{Dir: repo.root, Args: discardArgs(targets)})
	}
	root := repo.root
	return w.newPlan([]string{repo.key}, Plan{
		Action: ActionDiscard, RepositoryRoot: root, Impact: impact, Commands: commands,
	}, func(ctx context.Context) (Result, error) {
		if len(targets) == 0 {
			return Result{Action: ActionDiscard}, nil
		}
		if _, err := w.write(ctx, root, discardArgs(targets)...); err != nil {
			return Result{}, err
		}
		return Result{Action: ActionDiscard, Paths: targets}, nil
	})
}

// cleanUntrackedPlan describes permanently deleting untracked paths and
// registers the apply callback that runs git clean -fd.
func (w *Writer) cleanUntrackedPlan(ctx context.Context, repo repository, paths []string) (Plan, error) {
	cleaned, err := cleanPaths(paths)
	if err != nil {
		return Plan{}, err
	}
	if len(cleaned) == 0 {
		return Plan{}, ErrNoPaths
	}
	status, err := w.Reader().ReadStatusFast(ctx, repo.root)
	if err != nil {
		return Plan{}, err
	}
	targets, err := cleanUntrackedTargets(status.Changes, cleaned)
	if err != nil {
		return Plan{}, err
	}
	impact := impactOf(status)
	impact.Paths = targets
	commands := []Command{}
	if len(targets) > 0 {
		commands = append(commands, Command{Dir: repo.root, Args: cleanArgs(targets)})
	}
	root := repo.root
	return w.newPlan([]string{repo.key}, Plan{
		Action: ActionClean, RepositoryRoot: root, Impact: impact, Commands: commands,
	}, func(ctx context.Context) (Result, error) {
		if len(targets) == 0 {
			return Result{Action: ActionClean}, nil
		}
		out, err := w.write(ctx, root, cleanArgs(targets)...)
		if err != nil {
			return Result{}, err
		}
		if strings.Contains(out.Stdout+"\n"+out.Stderr, "Skipping repository") {
			return Result{}, fmt.Errorf("%w: target contains a nested git repository and was not removed", ErrInvalidPath)
		}
		return Result{Action: ActionClean, Paths: targets}, nil
	})
}

// refusalText keeps git's own sentence for an error that has one.
func refusalText(err error) string {
	var refusal *Error
	if errors.As(err, &refusal) {
		return refusal.Text()
	}
	return err.Error()
}
