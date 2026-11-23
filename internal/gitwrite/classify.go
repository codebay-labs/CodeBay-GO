package gitwrite

import (
	"errors"
	"fmt"
	"strings"
)

// The sentinels a caller branches on come from git's own words: git is the only
// thing that knows a push was rejected or a rebase stopped, and its stderr is
// where it says so. The *Error stays inside the message, so a panel can still
// show git's exact text.

// classifyNetwork maps a network command's refusal to the sentinel a caller
// acts on.
func classifyNetwork(err error) error {
	text := lowerText(err)
	if sentinel := networkSentinel(text); sentinel != nil {
		return wrapFailure(sentinel, err)
	}
	return err
}

// classifyHistory maps a history command's refusal, naming the operation a
// conflict stopped.
func classifyHistory(err error, kind string) error {
	text := lowerText(err)
	if sentinel := historySentinel(err, text, kind); sentinel != nil {
		return wrapFailure(sentinel, err)
	}
	return err
}

// classifyPull is the network mapping then the history one: credentials or an
// unreachable host are not a conflict, even when git's text also names a branch.
func classifyPull(err error, rebase bool) error {
	text := lowerText(err)
	if sentinel := networkSentinel(text); sentinel != nil {
		return wrapFailure(sentinel, err)
	}
	kind := "merge"
	if rebase {
		kind = "rebase"
	}
	if sentinel := historySentinel(err, text, kind); sentinel != nil {
		return wrapFailure(sentinel, err)
	}
	return err
}

// networkSentinel is ordered by what a caller can do about it: credentials
// first, then the missing destination, then a remote that moved, then a remote
// that could not be reached.
func networkSentinel(text string) error {
	switch {
	case text == "":
		return nil
	case containsAny(text,
		"authentication failed", "could not read username", "could not read password",
		"invalid username or password", "permission denied (publickey)",
		"access denied", "terminal prompts disabled"):
		return ErrAuthFailed
	case containsAny(text, "no configured push destination", "has no upstream branch",
		"no upstream branch", "no tracking information"):
		return ErrNoUpstream
	case containsAny(text, "non-fast-forward", "fetch first", "rejected", "stale info"):
		return ErrNonFastForward
	case containsAny(text, "could not resolve host", "unable to access", "connection refused",
		"connection timed out", "operation timed out", "network is unreachable",
		"no route to host", "ssl certificate"):
		return ErrNetwork
	}
	return nil
}

// historySentinel names the operation that stopped: a rebase and a merge read
// differently to a person, and a cherry-pick conflict is the same state under
// another name.
func historySentinel(err error, text, kind string) error {
	switch {
	case text == "":
		return nil
	case containsAny(text, "conflict", "needs merge", "unmerged", "could not apply",
		"after resolving the conflicts"):
		switch kind {
		case "rebase":
			return ErrRebaseConflict
		case "merge":
			return ErrMergeConflict
		default:
			return ErrConflicted
		}
	case IsNothingStaged(err), containsAny(text, "previous cherry-pick is now empty"):
		return ErrNothingToCommit
	case containsAny(text, "unstaged changes", "uncommitted changes", "local changes",
		"would be overwritten"):
		return ErrDirtyWorktree
	}
	return nil
}

// lowerText is git's refusal as one lowercase sentence. An error git did not
// produce is left unclassified.
func lowerText(err error) string {
	var refusal *Error
	if !errors.As(err, &refusal) {
		return ""
	}
	return strings.ToLower(refusal.Stdout + "\n" + refusal.Stderr)
}

// wrapFailure keeps git's words after the sentinel.
func wrapFailure(sentinel, err error) error {
	return fmt.Errorf("%w: %s", sentinel, refusalText(err))
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
