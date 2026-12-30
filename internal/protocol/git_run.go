package protocol

import (
	"fmt"
	"strings"
	"time"
)

// GitRunTier is a git command's timeout budget.
type GitRunTier int

const (
	// GitRunTierQuick is for commands answered from one file: rev-parse,
	// symbolic-ref.
	GitRunTierQuick GitRunTier = iota
	// GitRunTierRead is for working-tree reads: status, numstat, refs, worktrees.
	GitRunTierRead
	// GitRunTierPatch is for commands that print a patch.
	GitRunTierPatch
)

// The budgets are generous on purpose: killing a read that would have finished
// on a slow filesystem is worse than waiting for it.
const (
	gitRunQuickTimeout = 5 * time.Second
	gitRunReadTimeout  = 20 * time.Second
	gitRunPatchTimeout = 60 * time.Second
)

// Timeout is the budget this tier gets.
func (t GitRunTier) Timeout() time.Duration {
	switch t {
	case GitRunTierQuick:
		return gitRunQuickTimeout
	case GitRunTierPatch:
		return gitRunPatchTimeout
	default:
		return gitRunReadTimeout
	}
}

// GitRunOutput is what one git invocation answered with.
type GitRunOutput struct {
	Status int
	Stdout string
	Stderr string
	// Truncated reports that stdout reached the caller's limit and git was killed.
	Truncated bool
}

// FailureText is git's own explanation, which beats any paraphrase: the first
// non-empty stream, else the status.
func (o GitRunOutput) FailureText() string {
	if text := strings.TrimSpace(o.Stderr); text != "" {
		return text
	}
	if text := strings.TrimSpace(o.Stdout); text != "" {
		return text
	}
	return fmt.Sprintf("git exited with status %d", o.Status)
}

// GitRunOptions is one raw git invocation for the legacy git.run escape hatch.
type GitRunOptions struct {
	// Dir is the working directory, passed as -C so the child keeps ours.
	Dir  string
	Args []string
	Tier GitRunTier
	// Timeout overrides the tier's budget; zero uses the tier's.
	Timeout time.Duration
	// Limit bounds stdout; zero means unbounded. A reached limit kills git and
	// sets GitRunOutput.Truncated rather than failing the read.
	Limit int
	// ReadOnly adds --no-optional-locks, so a read never holds the index lock while
	// the user's own git is running.
	ReadOnly bool
	// Env entries for this invocation. They are merged over the runner's own by
	// key, so the caller's value wins; GIT_TERMINAL_PROMPT=0 is still forced.
	Env []string
}
