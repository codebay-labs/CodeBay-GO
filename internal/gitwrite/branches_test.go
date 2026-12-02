package gitwrite

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCreateBranchDoesNotCheckOut(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	if err := writer.CreateBranch(context.Background(), repo.root, "feature", "main"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if !branchExistsIn(t, repo.root, "feature") {
		t.Fatal("the branch was not created")
	}
	if head := repo.gitOut("symbolic-ref", "--short", "HEAD"); head != "main" {
		t.Errorf("HEAD = %q, want main", head)
	}
	// A name git would read as an option is refused here, not by git.
	for _, name := range []string{"-dash", "bad name", ""} {
		if err := writer.CreateBranch(context.Background(), repo.root, name, "main"); err == nil {
			t.Errorf("CreateBranch accepted %q", name)
		}
	}
	if err := writer.CreateBranch(context.Background(), repo.root, "nope", "no-such-ref"); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestCheckoutSwitchesBranch(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	startPoint := "main"
	if err := writer.Checkout(context.Background(), repo.root, "feature", &startPoint); err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if head := repo.gitOut("symbolic-ref", "--short", "HEAD"); head != "feature" {
		t.Errorf("HEAD = %q", head)
	}
	// Switching back names an existing branch: no start point, no new branch.
	if err := writer.Checkout(context.Background(), repo.root, "main", nil); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	if head := repo.gitOut("symbolic-ref", "--short", "HEAD"); head != "main" {
		t.Errorf("HEAD = %q", head)
	}
}

func TestCheckoutRefusesAnUncommittedCollision(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.git("checkout", "-q", "-b", "other")
	repo.write("keep.txt", "other\n")
	repo.git("commit", "-qam", "other")
	repo.git("checkout", "-q", "main")
	// The same file differs in both branches and is modified here: git refuses
	// rather than overwriting the edit, and this layer has no --force to offer.
	repo.write("keep.txt", "half done\n")

	if err := writer.Checkout(context.Background(), repo.root, "other", nil); err == nil {
		t.Fatal("the checkout overwrote an uncommitted change")
	}
	if contents := repo.read("keep.txt"); contents != "half done\n" {
		t.Errorf("contents = %q, the edit was lost", contents)
	}
	if head := repo.gitOut("symbolic-ref", "--short", "HEAD"); head != "main" {
		t.Errorf("HEAD = %q", head)
	}
}

func TestMergeBringsBranchIntoCheckout(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	// A branch name with a slash must not read as remote "feat" and fetch it.
	repo.git("checkout", "-q", "-b", "feat/x")
	repo.write("feature.txt", "feature\n")
	repo.git("add", "-A")
	repo.git("commit", "-qm", "feature work")
	repo.git("checkout", "-q", "main")

	result, err := writer.Merge(context.Background(), repo.root, "feat/x")
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if result.Action != ActionMerge {
		t.Errorf("action = %q, want %q", result.Action, ActionMerge)
	}
	if !repo.exists("feature.txt") {
		t.Error("the merge did not bring the branch's file")
	}
	if _, err := writer.Merge(context.Background(), repo.root, "no-such-ref"); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestRenameBranch(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.git("branch", "old", "main")
	if err := writer.RenameBranch(context.Background(), repo.root, "old", "new"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if branchExistsIn(t, repo.root, "old") || !branchExistsIn(t, repo.root, "new") {
		t.Error("the rename did not happen")
	}
	if err := writer.RenameBranch(context.Background(), repo.root, "absent", "other"); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestDeleteBranchProtectsUnmergedWork(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.git("checkout", "-q", "-b", "unmerged")
	repo.write("only-here.txt", "work\n")
	repo.git("add", "-A")
	repo.git("commit", "-qm", "unmerged work")
	repo.git("checkout", "-q", "main")
	repo.git("branch", "merged", "main")

	// A merged branch needs no force.
	apply(t, writer, mustPlan(t, func() (Plan, error) {
		return writer.PlanDeleteBranch(context.Background(), repo.root, "merged", false)
	}))
	if branchExistsIn(t, repo.root, "merged") {
		t.Error("the merged branch survived")
	}
	// An unmerged one is refused, and -d is what would have refused it.
	if _, err := writer.PlanDeleteBranch(context.Background(), repo.root, "unmerged", false); !errors.Is(err, ErrBranchNotMerged) {
		t.Fatalf("err = %v, want ErrBranchNotMerged", err)
	}
	if !branchExistsIn(t, repo.root, "unmerged") {
		t.Error("the refused branch is gone anyway")
	}
	apply(t, writer, mustPlan(t, func() (Plan, error) {
		return writer.PlanDeleteBranch(context.Background(), repo.root, "unmerged", true)
	}))
	if branchExistsIn(t, repo.root, "unmerged") {
		t.Error("the forced delete left the branch behind")
	}
}

func TestDeleteBranchRefusesACheckedOutBranch(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	// git refuses this itself; a plan should say why before the dialog.
	if _, err := writer.PlanDeleteBranch(context.Background(), repo.root, "main", true); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("err = %v, want ErrInvalidOption", err)
	}
	if _, err := writer.PlanDeleteBranch(context.Background(), repo.root, "absent", true); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

func TestMergeFastForward(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.git("checkout", "-q", "-b", "ahead")
	repo.write("ahead.txt", "one\n")
	repo.git("add", "-A")
	repo.git("commit", "-qm", "ahead")
	repo.git("checkout", "-q", "main")

	result, err := writer.MergeFastForward(context.Background(), repo.root, "ahead")
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if result.Action != ActionMergeFastForward || result.Detail == "" || !repo.exists("ahead.txt") {
		t.Errorf("result = %+v, the merge brought nothing in", result)
	}

	// Diverged: a merge commit is what --ff-only exists to refuse.
	repo.git("checkout", "-q", "-b", "diverged", "main~1")
	repo.write("diverged.txt", "x\n")
	repo.git("add", "-A")
	repo.git("commit", "-qm", "diverged")
	repo.git("checkout", "-q", "main")
	repo.write("main.txt", "y\n")
	repo.git("add", "-A")
	repo.git("commit", "-qm", "main moves")
	if _, err := writer.MergeFastForward(context.Background(), repo.root, "diverged"); !errors.Is(err, ErrNotFastForward) {
		t.Fatalf("err = %v, want ErrNotFastForward", err)
	}
	if _, err := writer.MergeFastForward(context.Background(), repo.root, "-x"); !errors.Is(err, ErrUnknownRevision) {
		t.Errorf("err = %v, want ErrUnknownRevision", err)
	}
}

// clonePair is two clones of one bare origin, the shape a fetch needs.
func clonePair(t *testing.T) (origin, first, second string) {
	t.Helper()
	folder := t.TempDir()
	origin = filepath.Join(folder, "origin.git")
	first = newRepo(t).root
	// The bare origin needs an explicit initial branch: a runner without
	// init.defaultBranch creates master, and the clone then has no main to push.
	gitIn(t, folder, "init", "-q", "--bare", "-b", "main", origin)
	gitIn(t, first, "remote", "add", "origin", origin)
	gitIn(t, first, "push", "-q", "origin", "main")

	second = filepath.Join(folder, "second")
	gitIn(t, folder, "clone", "-q", origin, second)
	gitIn(t, second, "config", "user.email", "tests@example.com")
	gitIn(t, second, "config", "user.name", "CodeBay Tests")
	return origin, first, second
}

func TestFetchWritesTheRefspecItWasGiven(t *testing.T) {
	writer := newWriter(t)
	_, repo, _ := clonePair(t)

	if err := writer.Fetch(context.Background(), repo, "origin",
		"+refs/heads/main:refs/remotes/origin/main"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if gitIn(t, repo, "rev-parse", "--verify", "refs/remotes/origin/main") == "" {
		t.Fatal("the refspec wrote nothing")
	}
	// A remote read as an option or a refspec with a space is refused here.
	if err := writer.Fetch(context.Background(), repo, "-bad", ""); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("err = %v, want ErrInvalidOption", err)
	}
	if err := writer.Fetch(context.Background(), repo, "origin", "a b"); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("err = %v, want ErrInvalidOption", err)
	}
}

func TestFetchThenMergeFastForwardsABranch(t *testing.T) {
	writer := newWriter(t)
	_, repo, second := clonePair(t)
	if err := os.WriteFile(filepath.Join(second, "from-remote.txt"), []byte("remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, second, "add", "-A")
	gitIn(t, second, "commit", "-qm", "remote work")
	gitIn(t, second, "push", "-q", "origin", "main")

	// The pair a branch update is made of: the ref arrives, then --ff-only moves
	// the checkout to it.
	before := gitIn(t, repo, "rev-parse", "HEAD")
	if err := writer.Fetch(context.Background(), repo, "origin", "+refs/heads/main:refs/remotes/origin/main"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, err := writer.MergeFastForward(context.Background(), repo, "origin/main"); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if after := gitIn(t, repo, "rev-parse", "HEAD"); after == before {
		t.Error("the branch did not move")
	}
	if !(&testRepo{t: t, root: repo}).exists("from-remote.txt") {
		t.Error("the merged commit brought nothing in")
	}
}

func TestFetchRefusesADivergedBranch(t *testing.T) {
	writer := newWriter(t)
	_, repo, second := clonePair(t)
	if err := os.WriteFile(filepath.Join(second, "theirs.txt"), []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, second, "add", "-A")
	gitIn(t, second, "commit", "-qm", "theirs")
	gitIn(t, second, "push", "-q", "origin", "main")

	// A local commit the remote does not have: the merge has no fast-forward.
	mine := &testRepo{t: t, root: repo}
	mine.write("mine.txt", "mine\n")
	mine.git("add", "-A")
	mine.git("commit", "-qm", "mine")
	before := gitIn(t, repo, "rev-parse", "HEAD")

	if err := writer.Fetch(context.Background(), repo, "origin", "+refs/heads/main:refs/remotes/origin/main"); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, err := writer.MergeFastForward(context.Background(), repo, "origin/main"); !errors.Is(err, ErrNotFastForward) {
		t.Fatalf("err = %v, want ErrNotFastForward", err)
	}
	if after := gitIn(t, repo, "rev-parse", "HEAD"); after != before {
		t.Error("the branch moved anyway")
	}
}

func TestPlanCommandRunsAsData(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")
	plan := mustPlan(t, func() (Plan, error) {
		return writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"})
	})
	command := plan.Commands[0]
	// The same words exec gets, with no shell in between: this is what proves the
	// display form is not the executable form.
	cmd := exec.Command(writer.Runner.Executable, append([]string{"-C", command.Dir}, command.Args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("running the planned command: %v (%s)", err, out)
	}
	if contents := repo.read("keep.txt"); contents != "one\ntwo\nthree\n" {
		t.Errorf("contents = %q", contents)
	}
}

func mustPlan(t *testing.T, plan func() (Plan, error)) Plan {
	t.Helper()
	built, err := plan()
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	return built
}

// The bug this guards: without a fetch the merge answers "already up to date"
// for a branch the remote has moved past, which reads as success.
func TestMergeFastForwardFetchesFirst(t *testing.T) {
	writer := newWriter(t)
	_, repo, second := clonePair(t)
	if err := os.WriteFile(filepath.Join(second, "moved.txt"), []byte("moved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, second, "add", "-A")
	gitIn(t, second, "commit", "-qm", "remote moved on")
	gitIn(t, second, "push", "-q", "origin", "main")

	before := gitIn(t, repo, "rev-parse", "HEAD")
	// One call, no separate fetch: that is the shape the client sends.
	if _, err := writer.MergeFastForward(context.Background(), repo, "origin/main"); err != nil {
		t.Fatalf("merge: %v", err)
	}
	after := gitIn(t, repo, "rev-parse", "HEAD")
	if before == after {
		t.Fatal("the branch did not move: the merge ran against a stale tracking ref")
	}
	if after != gitIn(t, second, "rev-parse", "HEAD") {
		t.Fatalf("HEAD = %s, want the remote tip %s", after, gitIn(t, second, "rev-parse", "HEAD"))
	}
}

// A revision that names no remote is merged as given: the fetch has no target.
func TestMergeFastForwardAcceptsALocalRevision(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t).root
	tip := gitIn(t, repo, "rev-parse", "HEAD")
	if _, err := writer.MergeFastForward(context.Background(), repo, tip); err != nil {
		t.Fatalf("merge: %v", err)
	}
}
