package gitwrite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

// secondCommit adds one commit that changes keep.txt, the state a reset moves.
func secondCommit(t *testing.T) *testRepo {
	t.Helper()
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")
	repo.git("commit", "-am", "second")
	return repo
}

func TestPlanResetSoftKeepsChangesStaged(t *testing.T) {
	repo := secondCommit(t)
	writer := newWriter(t)
	ctx := context.Background()
	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanReset(ctx, repo.root, "HEAD~1", ResetSoft)
	})
	if plan.Action != ActionReset || !plan.Destructive {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Impact.LostCommits != 1 {
		t.Errorf("LostCommits = %d", plan.Impact.LostCommits)
	}
	if len(plan.Impact.Moves) != 1 || !strings.HasPrefix(plan.Impact.Moves[0], "main -> ") {
		t.Errorf("Moves = %v", plan.Impact.Moves)
	}
	apply(t, writer, plan)
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "first" {
		t.Errorf("HEAD subject = %q", got)
	}
	if repo.find("keep.txt", gitread.Staged) == nil {
		t.Errorf("the change is not staged: %v", repo.status().Changes)
	}
	if got := repo.read("keep.txt"); got != "one\nTWO\nthree\n" {
		t.Errorf("contents = %q", got)
	}
}

func TestPlanResetMixedUnstagesChanges(t *testing.T) {
	repo := secondCommit(t)
	writer := newWriter(t)
	ctx := context.Background()
	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanReset(ctx, repo.root, "HEAD~1", ResetMixed)
	})
	apply(t, writer, plan)
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "first" {
		t.Errorf("HEAD subject = %q", got)
	}
	if repo.find("keep.txt", gitread.Staged) != nil {
		t.Errorf("the change is still staged: %v", repo.status().Changes)
	}
	if repo.find("keep.txt", gitread.Unstaged) == nil {
		t.Errorf("the change is not in the worktree: %v", repo.status().Changes)
	}
}

func TestPlanResetHardDiscardsChanges(t *testing.T) {
	repo := secondCommit(t)
	writer := newWriter(t)
	ctx := context.Background()
	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanReset(ctx, repo.root, "HEAD~1", ResetHard)
	})
	apply(t, writer, plan)
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "first" {
		t.Errorf("HEAD subject = %q", got)
	}
	if got := repo.read("keep.txt"); got != "one\ntwo\nthree\n" {
		t.Errorf("contents = %q", got)
	}
	if changes := repo.status().Changes; len(changes) != 0 {
		t.Errorf("changes = %v", changes)
	}
}

func TestPlanResetRejectsBadArguments(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if _, err := writer.PlanReset(ctx, repo.root, "no-such-rev", ResetSoft); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("unknown revision err = %v", err)
	}
	if _, err := writer.PlanReset(ctx, repo.root, "HEAD", ResetMode(42)); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("bad mode err = %v", err)
	}
	if _, err := writer.PlanReset(ctx, repo.root, "-x", ResetSoft); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("option-like revision err = %v", err)
	}
}

func TestPlanUncommit(t *testing.T) {
	repo := secondCommit(t)
	writer := newWriter(t)
	ctx := context.Background()
	plan := mustPlan(t, func() (Plan, error) { return writer.PlanUncommit(ctx, repo.root) })
	if plan.Action != ActionUncommit || !plan.Destructive {
		t.Fatalf("plan = %+v", plan)
	}
	if plan.Impact.LostCommits != 1 {
		t.Errorf("LostCommits = %d", plan.Impact.LostCommits)
	}
	apply(t, writer, plan)
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "first" {
		t.Errorf("HEAD subject = %q", got)
	}
	if repo.find("keep.txt", gitread.Staged) == nil {
		t.Errorf("the uncommitted change is not staged: %v", repo.status().Changes)
	}
	if got := repo.gitOut("rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("commit count = %s", got)
	}
}

func TestPlanUncommitWithoutHistory(t *testing.T) {
	writer := newWriter(t)
	ctx := context.Background()
	if _, err := writer.PlanUncommit(ctx, newEmptyRepo(t).withIdentity().root); !errors.Is(err, ErrNoHead) {
		t.Errorf("empty repo err = %v, want ErrNoHead", err)
	}
	if _, err := writer.PlanUncommit(ctx, newRepo(t).root); !errors.Is(err, ErrNoHead) {
		t.Errorf("root commit err = %v, want ErrNoHead", err)
	}
}

func TestCherryPick(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.git("checkout", "-b", "topic")
	repo.write("picked.txt", "picked\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "pick me")
	hash := repo.gitOut("rev-parse", "HEAD")
	repo.git("checkout", "main")
	result, err := writer.CherryPick(ctx, repo.root, hash)
	if err != nil {
		t.Fatalf("cherry-pick: %v", err)
	}
	if result.Detail == "" {
		t.Error("cherry-pick has no detail")
	}
	if !repo.exists("picked.txt") {
		t.Error("picked.txt is missing")
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "pick me" {
		t.Errorf("HEAD subject = %q", got)
	}
}

func TestCherryPickConflict(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.git("checkout", "-b", "side")
	repo.write("keep.txt", "one\nSIDE\nthree\n")
	repo.git("commit", "-am", "side edit")
	hash := repo.gitOut("rev-parse", "HEAD")
	repo.git("checkout", "main")
	repo.write("keep.txt", "one\nMAIN\nthree\n")
	repo.git("commit", "-am", "main edit")
	result, err := writer.CherryPick(ctx, repo.root, hash)
	if !errors.Is(err, ErrConflicted) {
		t.Fatalf("err = %v, want ErrConflicted", err)
	}
	if !contains(result.Paths, "keep.txt") {
		t.Errorf("Paths = %v", result.Paths)
	}
	if _, err := writer.OperationAbort(ctx, repo.root, "cherry-pick"); err != nil {
		t.Fatalf("abort: %v", err)
	}
}

func TestPlanRevert(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("reverted.txt", "gone\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "add reverted")
	hash := repo.gitOut("rev-parse", "HEAD")
	plan := mustPlan(t, func() (Plan, error) { return writer.PlanRevert(ctx, repo.root, hash) })
	if plan.Action != ActionRevert || !plan.Destructive {
		t.Fatalf("plan = %+v", plan)
	}
	apply(t, writer, plan)
	if repo.exists("reverted.txt") {
		t.Error("reverted.txt survived the revert")
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "Revert \"add reverted\"" {
		t.Errorf("HEAD subject = %q", got)
	}
}

func TestInteractiveRebaseReword(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("second.txt", "two\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "second")
	repo.write("third.txt", "three\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "third")
	second := repo.gitOut("rev-parse", "HEAD~1")
	third := repo.gitOut("rev-parse", "HEAD")
	entries := []RebaseEntry{
		{Action: "pick", Hash: second, Subject: "second"},
		{Action: "reword", Hash: third, Subject: "third", Message: "third reworded"},
	}
	if err := writer.InteractiveRebase(ctx, repo.root, "HEAD~2", entries); err != nil {
		t.Fatalf("rebase: %v", err)
	}
	if got := repo.gitOut("log", "--format=%s"); got != "third reworded\nsecond\nfirst" {
		t.Errorf("log = %q", got)
	}
}

func TestInteractiveRebaseConflict(t *testing.T) {
	repo := divergedRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	side := repo.gitOut("rev-parse", "HEAD")
	entries := []RebaseEntry{{Action: "pick", Hash: side, Subject: "side edit"}}
	err := writer.InteractiveRebase(ctx, repo.root, "main", entries)
	if !errors.Is(err, ErrRebaseConflict) {
		t.Fatalf("err = %v, want ErrRebaseConflict", err)
	}
	if _, abortErr := writer.OperationAbort(ctx, repo.root, "rebase"); abortErr != nil {
		t.Fatalf("abort: %v", abortErr)
	}
}

func TestInteractiveRebaseRefusesDirtyWorktree(t *testing.T) {
	repo := secondCommit(t)
	writer := newWriter(t)
	entries := []RebaseEntry{{
		Action: "pick", Hash: repo.gitOut("rev-parse", "HEAD"), Subject: "second",
	}}
	repo.write("keep.txt", "dirty\n")
	if err := writer.InteractiveRebase(context.Background(), repo.root, "HEAD~1", entries); !errors.Is(err, ErrDirtyWorktree) {
		t.Errorf("err = %v, want ErrDirtyWorktree", err)
	}
}

func TestInteractiveRebaseUnknownBase(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	entries := []RebaseEntry{{
		Action: "pick", Hash: repo.gitOut("rev-parse", "HEAD"), Subject: "first",
	}}
	if err := writer.InteractiveRebase(context.Background(), repo.root, "no-such-base", entries); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestRebaseScript(t *testing.T) {
	todo, messages, err := rebaseScript([]RebaseEntry{
		{Action: "pick", Hash: "abc1234", Subject: "first\nline"},
		{Action: "reword", Hash: "def5678", Subject: "second", Message: "new message"},
		{Action: "squash", Hash: "fedcba9", Subject: "third", Message: "folded"},
	})
	if err != nil {
		t.Fatalf("script: %v", err)
	}
	if len(todo) != 4 {
		t.Fatalf("todo = %v", todo)
	}
	if todo[1] != "pick abc1234 first line" {
		t.Errorf("todo[1] = %q", todo[1])
	}
	if todo[2] != "reword def5678 second" {
		t.Errorf("todo[2] = %q", todo[2])
	}
	if len(messages) != 2 || messages[0] != "new message" || messages[1] != "folded" {
		t.Errorf("messages = %v", messages)
	}

	if _, _, err := rebaseScript(nil); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("empty entries err = %v", err)
	}
	bad := []RebaseEntry{{Action: "explode", Hash: "abc1234"}}
	if _, _, err := rebaseScript(bad); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("bad action err = %v", err)
	}
	optionlike := []RebaseEntry{{Action: "pick", Hash: "-x"}}
	if _, _, err := rebaseScript(optionlike); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("option-like hash err = %v", err)
	}
	missing := []RebaseEntry{{Action: "reword", Hash: "abc1234", Subject: "second"}}
	if _, _, err := rebaseScript(missing); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("missing message err = %v", err)
	}
}

func TestQuoteEditorPath(t *testing.T) {
	if got := quoteEditorPath("darwin", "/tmp/a b"); got != "'/tmp/a b'" {
		t.Errorf("darwin quote = %q", got)
	}
	if got := quoteEditorPath("linux", "/tmp/it's"); got != "'/tmp/it'\\''s'" {
		t.Errorf("single quote = %q", got)
	}
	if got := quoteEditorPath("windows", "C:/Program Files/git.exe"); got != "\"C:/Program Files/git.exe\"" {
		t.Errorf("windows quote = %q", got)
	}
}
