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

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// DefaultPlanTTL is how long a plan stays applicable: enough to read a
// confirmation, short enough that it is not applied to a repository that moved on.
const DefaultPlanTTL = 5 * time.Minute

// Action names one operation a plan describes.
type Action = protocol.GitAction

const (
	// ActionDiscard restores paths to HEAD, throwing uncommitted work away.
	ActionDiscard = protocol.GitActionDiscard
	// ActionClean deletes untracked files and directories from disk.
	ActionClean = protocol.GitActionClean
	// ActionWorktreeRemove deletes a worktree's directory and admin entry.
	ActionWorktreeRemove = protocol.GitActionWorktreeRemove
	// ActionWorktreeGroupAdd creates one worktree per repository, all or nothing.
	ActionWorktreeGroupAdd = protocol.GitActionWorktreeGroupAdd
	// ActionBranchDelete deletes a branch ref.
	ActionBranchDelete = protocol.GitActionBranchDelete
	// ActionMergeFastForward moves a checkout forward, without a merge commit.
	ActionMergeFastForward = protocol.GitActionMergeFastForward
	// ActionMerge brings a branch into the current checkout, with a merge commit
	// when the histories diverged.
	ActionMerge = protocol.GitActionMerge
	// ActionRebase replays the current branch onto another revision.
	ActionRebase = protocol.GitActionRebase
	// ActionPush publishes a branch to a remote.
	ActionPush = protocol.GitActionPush
	// ActionPull brings a remote branch in.
	ActionPull = protocol.GitActionPull
	// ActionOperationContinue resumes a stopped merge, rebase, cherry-pick or revert.
	ActionOperationContinue = protocol.GitActionOperationContinue
	// ActionOperationAbort abandons one and returns the worktree to where it started.
	ActionOperationAbort = protocol.GitActionOperationAbort
	// ActionOperationSkip drops the commit the operation stopped on and resumes.
	ActionOperationSkip = protocol.GitActionOperationSkip
	// ActionCherryPick applies one commit onto the current branch.
	ActionCherryPick = protocol.GitActionCherryPick
	// ActionRevert reverses one commit with a new commit.
	ActionRevert = protocol.GitActionRevert
	// ActionReset moves the branch to another commit, keeping what the mode keeps.
	ActionReset = protocol.GitActionReset
	// ActionUncommit undoes the newest commit and keeps its changes staged.
	ActionUncommit = protocol.GitActionUncommit
	// ActionStashPush stashes the tracked changes.
	ActionStashPush = protocol.GitActionStashPush
	// ActionStashPop restores the newest stash.
	ActionStashPop = protocol.GitActionStashPop
	// ActionStashApply applies a stash entry without dropping it.
	ActionStashApply = protocol.GitActionStashApply
	// ActionStashDrop deletes a stash entry.
	ActionStashDrop = protocol.GitActionStashDrop
	// ActionTagCreate creates a tag, lightweight or annotated.
	ActionTagCreate = protocol.GitActionTagCreate
	// ActionTagDelete deletes a tag locally.
	ActionTagDelete = protocol.GitActionTagDelete
)

// Impact is what a plan says the action would touch.
type Impact = protocol.GitImpact

// Command is one git invocation a plan would run. It is data, never a shell
// string: the same words reach exec as separate arguments.
type Command = protocol.GitCommand

// Plan is a destructive operation described but not performed. Applying it needs
// the token, which is good for exactly one call.
type Plan = protocol.GitPlan

// Result is what applying a plan did.
type Result = protocol.GitResult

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
