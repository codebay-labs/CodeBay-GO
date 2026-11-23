package gitwrite

import (
	"errors"
	"strings"
	"testing"
)

func TestClassifyNetwork(t *testing.T) {
	cases := []struct {
		name string
		text string
		want error
	}{
		{"auth", "fatal: Authentication failed for 'https://example.com/repo.git'", ErrAuthFailed},
		{"prompt", "fatal: could not read Username for 'https://example.com': terminal prompts disabled", ErrAuthFailed},
		{"upstream", "fatal: No configured push destination.", ErrNoUpstream},
		{"non-fast-forward", "! [rejected]        main -> main (fetch first)", ErrNonFastForward},
		{"lease", "! [rejected]        main -> main (stale info)", ErrNonFastForward},
		{"dns", "fatal: unable to access 'https://example.com/': Could not resolve host: example.com", ErrNetwork},
		{"refused", "fatal: unable to access 'https://example.com/': Failed to connect: Connection refused", ErrNetwork},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			err := classifyNetwork(&Error{Command: "push", Status: 128, Stderr: test.text})
			if !errors.Is(err, test.want) {
				t.Errorf("err = %v, want %v", err, test.want)
			}
		})
	}
}

func TestClassifyNetworkLeavesUnknownText(t *testing.T) {
	original := &Error{Command: "push", Status: 1, Stderr: "fatal: something unexpected"}
	err := classifyNetwork(original)
	for _, sentinel := range []error{ErrAuthFailed, ErrNoUpstream, ErrNonFastForward, ErrNetwork} {
		if errors.Is(err, sentinel) {
			t.Errorf("unexpected %v", sentinel)
		}
	}
	if !strings.Contains(err.Error(), "something unexpected") {
		t.Errorf("git's text was lost: %v", err)
	}
	foreign := errors.New("not git")
	if got := classifyNetwork(foreign); got != foreign {
		t.Errorf("a foreign error was classified: %v", got)
	}
}

func TestClassifyHistory(t *testing.T) {
	rebase := &Error{Command: "rebase", Status: 1,
		Stderr: "error: could not apply abc1234... side edit\nhint: Resolve all conflicts manually"}
	if err := classifyHistory(rebase, "rebase"); !errors.Is(err, ErrRebaseConflict) {
		t.Errorf("rebase err = %v", err)
	}
	merge := &Error{Command: "merge", Status: 1,
		Stderr: "CONFLICT (content): Merge conflict in keep.txt"}
	if err := classifyHistory(merge, "merge"); !errors.Is(err, ErrMergeConflict) {
		t.Errorf("merge err = %v", err)
	}
	cherry := &Error{Command: "cherry-pick", Status: 1,
		Stderr: "The previous cherry-pick is now empty"}
	if err := classifyHistory(cherry, "cherry-pick"); !errors.Is(err, ErrNothingToCommit) {
		t.Errorf("empty cherry-pick err = %v", err)
	}
	dirty := &Error{Command: "merge", Status: 1,
		Stderr: "error: Your local changes to the following files would be overwritten by merge:"}
	if err := classifyHistory(dirty, "merge"); !errors.Is(err, ErrDirtyWorktree) {
		t.Errorf("dirty err = %v", err)
	}
	unknown := &Error{Command: "merge", Status: 1, Stderr: "fatal: not a git repository"}
	if err := classifyHistory(unknown, "merge"); errors.Is(err, ErrMergeConflict) || errors.Is(err, ErrDirtyWorktree) {
		t.Errorf("unknown text was classified: %v", err)
	}
	conflicted := &Error{Command: "revert", Status: 1,
		Stderr: "error: could not revert abc1234... something\nCONFLICT (content): Merge conflict in keep.txt"}
	if err := classifyHistory(conflicted, "revert"); !errors.Is(err, ErrConflicted) {
		t.Errorf("revert err = %v", err)
	}
}

func TestClassifyPullPrefersNetwork(t *testing.T) {
	auth := &Error{Command: "pull", Status: 128,
		Stderr: "fatal: Authentication failed for 'https://example.com/repo.git'"}
	if err := classifyPull(auth, true); !errors.Is(err, ErrAuthFailed) {
		t.Errorf("auth err = %v", err)
	}
	conflict := &Error{Command: "pull", Status: 1,
		Stderr: "CONFLICT (content): Merge conflict in keep.txt"}
	if err := classifyPull(conflict, true); !errors.Is(err, ErrRebaseConflict) {
		t.Errorf("rebase pull conflict err = %v", err)
	}
	if err := classifyPull(conflict, false); !errors.Is(err, ErrMergeConflict) {
		t.Errorf("merge pull conflict err = %v", err)
	}
}
