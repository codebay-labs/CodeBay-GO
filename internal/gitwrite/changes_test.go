package gitwrite

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

func TestStageMovesIntoTheIndex(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")
	repo.write("added.txt", "new\n")

	if got := repo.areas("keep.txt"); len(got) != 1 || got[0] != gitread.Unstaged {
		t.Fatalf("before stage, areas = %v", got)
	}
	if err := writer.Stage(context.Background(), repo.root,
		[]string{"keep.txt", "added.txt"}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if repo.find("keep.txt", gitread.Staged) == nil || repo.find("added.txt", gitread.Staged) == nil {
		t.Error("a path was not staged")
	}
	// Staging moves a row rather than adding one.
	if got := repo.areas("keep.txt"); len(got) != 1 {
		t.Errorf("a staged file has %d rows: %v", len(got), got)
	}

	// A deletion is staged by the same command.
	if err := os.Remove(filepath.Join(repo.root, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Stage(context.Background(), repo.root, []string{"deleted.txt"}); err != nil {
		t.Fatalf("stage deletion: %v", err)
	}
	if change := repo.find("deleted.txt", gitread.Staged); change == nil ||
		change.Kind != gitread.Deleted {
		t.Errorf("deletion = %+v", change)
	}
}

func TestStageIsLiteralAndRefusesUnsafePaths(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	// A path git would otherwise read as a pathspec: the literal form is what
	// keeps the file beside it out of the index.
	repo.write("star*.txt", "star\n")
	repo.write("star1.txt", "one\n")
	if err := writer.Stage(context.Background(), repo.root, []string{"star*.txt"}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if repo.find("star*.txt", gitread.Staged) == nil {
		t.Error("the literal path is not staged")
	}
	if repo.find("star1.txt", gitread.Staged) != nil {
		t.Error("the pathspec matched a file it should not have")
	}

	if err := writer.Stage(context.Background(), repo.root, nil); err != nil {
		t.Errorf("an empty list is a no-op, got %v", err)
	}
	for _, path := range []string{"../outside.txt", "/etc/passwd", "", "  ", "~/secrets"} {
		if err := writer.Stage(context.Background(), repo.root, []string{path}); err == nil {
			t.Errorf("stage accepted %q", path)
		}
	}
}

func TestUnstageLeavesTheWorktreeAlone(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")
	if err := writer.Stage(context.Background(), repo.root, []string{"keep.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Unstage(context.Background(), repo.root, []string{"keep.txt"}); err != nil {
		t.Fatalf("unstage: %v", err)
	}
	if repo.find("keep.txt", gitread.Unstaged) == nil {
		t.Error("the edit is not back in the worktree")
	}
	if repo.find("keep.txt", gitread.Staged) != nil {
		t.Error("the path is still staged")
	}
	// The file on disk still holds the edit: unstage is not discard.
	if contents := repo.read("keep.txt"); contents != "one\nTWO\nthree\n" {
		t.Errorf("contents = %q", contents)
	}
}

func TestUnstageWorksBeforeTheFirstCommit(t *testing.T) {
	writer := newWriter(t)
	repo := newEmptyRepo(t)
	repo.write("first.txt", "one\n")
	repo.git("add", "first.txt")

	// No HEAD to reset to: the empty tree is what the index is emptied against.
	if err := writer.Unstage(context.Background(), repo.root, []string{"first.txt"}); err != nil {
		t.Fatalf("unstage without HEAD: %v", err)
	}
	if repo.find("first.txt", gitread.UntrackedArea) == nil {
		t.Errorf("changes = %+v, want the file back as untracked", repo.status().Changes)
	}
}

func TestCommitTakesOnlyWhatIsStaged(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("added.txt", "new\n")
	repo.write("keep.txt", "one\nTWO\nthree\n")
	if err := writer.Stage(context.Background(), repo.root, []string{"added.txt"}); err != nil {
		t.Fatal(err)
	}

	commit, err := writer.Commit(context.Background(), repo.root, "add a file")
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if commit.Hash == "" || !strings.Contains(commit.Summary, "add a file") {
		t.Errorf("commit = %+v", commit)
	}
	if files := repo.gitOut("show", "--name-only", "--format=", "HEAD"); files != "added.txt" {
		t.Errorf("the commit took %q", files)
	}
	if repo.find("keep.txt", gitread.Unstaged) == nil {
		t.Error("the unstaged edit is gone")
	}
}

func TestCommitPassesGitRefusalThrough(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)

	_, err := writer.Commit(context.Background(), repo.root, "nothing staged")
	var refusal *Error
	if !asError(err, &refusal) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if !strings.Contains(refusal.Text(), "nothing") || refusal.Status == 0 {
		t.Errorf("refusal = %+v", refusal)
	}
	if !IsNothingStaged(err) {
		t.Error("IsNothingStaged said no")
	}
	if _, err := writer.Commit(context.Background(), repo.root, "   \n\t "); !errors.Is(err, ErrEmptyMessage) {
		t.Errorf("err = %v, want ErrEmptyMessage", err)
	}
}

func TestCommitReportsAMissingIdentity(t *testing.T) {
	writer := isolatedWriter(t)
	repo := newEmptyRepo(t)
	repo.write("first.txt", "one\n")
	repo.git("add", "first.txt")

	_, err := writer.Commit(context.Background(), repo.root, "no identity")
	if !errors.Is(err, ErrNoIdentity) {
		t.Fatalf("err = %v, want ErrNoIdentity", err)
	}
}

func TestDiscardRestoresTrackedWork(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("keep.txt", "one\nTWO\nthree\n")

	plan, err := writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !plan.Destructive || !plan.Impact.Dirty || plan.Impact.Tracked != 1 {
		t.Errorf("plan = %+v", plan)
	}
	if len(plan.Commands) != 1 || !strings.Contains(plan.Commands[0].String(), "restore") {
		t.Errorf("commands = %+v", plan.Commands)
	}
	apply(t, writer, plan)
	if contents := repo.read("keep.txt"); contents != "one\ntwo\nthree\n" {
		t.Errorf("contents = %q", contents)
	}
	if len(repo.status().Changes) != 0 {
		t.Errorf("changes = %+v", repo.status().Changes)
	}
}

func TestDiscardRestoresAStagedRename(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.git("mv", "renamed.txt", "moved-away.txt")

	plan, err := writer.PlanDiscard(context.Background(), repo.root, []string{"moved-away.txt"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	// Both sides of the rename: restoring only the destination leaves the source
	// staged as a deletion.
	if len(plan.Impact.Paths) != 2 {
		t.Errorf("paths = %v, want both sides of the rename", plan.Impact.Paths)
	}
	apply(t, writer, plan)
	if !repo.exists("renamed.txt") || repo.exists("moved-away.txt") {
		t.Error("the rename was not undone")
	}
	if changes := repo.status().Changes; len(changes) != 0 {
		t.Errorf("changes = %+v", changes)
	}
}

func TestDiscardRefusesConflictsAndUntrackedPaths(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)

	repo.write("scratch.txt", "scratch\n")
	if _, err := writer.PlanDiscard(context.Background(), repo.root, []string{"scratch.txt"}); !errors.Is(err, ErrUntracked) {
		t.Errorf("err = %v, want ErrUntracked", err)
	}

	// A conflict has ours, theirs and the merged result: three answers, and this
	// layer cannot ask which was meant.
	repo.git("checkout", "-q", "-b", "side")
	repo.write("keep.txt", "side\n")
	repo.git("commit", "-qam", "side")
	repo.git("checkout", "-q", "main")
	repo.write("keep.txt", "main\n")
	repo.git("commit", "-qam", "main")
	if _, err := repo.gitErr("merge", "side"); err == nil {
		t.Fatal("the merge should have conflicted")
	}
	if repo.find("keep.txt", gitread.Conflicted) == nil {
		t.Fatalf("changes = %+v, want a conflict", repo.status().Changes)
	}
	if _, err := writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"}); !errors.Is(err, ErrConflicted) {
		t.Errorf("err = %v, want ErrConflicted", err)
	}
}

func TestDiscardOfACleanPathIsAnEmptyPlan(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	plan, err := writer.PlanDiscard(context.Background(), repo.root, []string{"keep.txt"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plan.Commands) != 0 {
		t.Errorf("commands = %+v, want none", plan.Commands)
	}
	apply(t, writer, plan)
	if contents := repo.read("keep.txt"); contents != "one\ntwo\nthree\n" {
		t.Errorf("contents = %q", contents)
	}
}

func TestDiscardNeedsACommitAndAPath(t *testing.T) {
	writer := newWriter(t)
	repo := newEmptyRepo(t)
	repo.write("first.txt", "one\n")
	if _, err := writer.PlanDiscard(context.Background(), repo.root, []string{"first.txt"}); !errors.Is(err, ErrNoHead) {
		t.Errorf("err = %v, want ErrNoHead", err)
	}
	committed := newRepo(t)
	if _, err := writer.PlanDiscard(context.Background(), committed.root, nil); !errors.Is(err, ErrNoPaths) {
		t.Errorf("err = %v, want ErrNoPaths", err)
	}
}

func TestCleanUntrackedDeletesFilesAndDirs(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("scratch.txt", "temp\n")
	repo.write("docs/new-note.md", "draft\n")
	repo.write("keep.txt", "modified tracked\n")

	plan, err := writer.PlanCleanUntracked(context.Background(), repo.root, []string{"scratch.txt", "docs/"})
	if err != nil {
		t.Fatalf("PlanCleanUntracked failed: %v", err)
	}
	if plan.Action != ActionClean || len(plan.Commands) != 1 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if _, err := writer.Apply(context.Background(), plan.Token); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if repo.exists("scratch.txt") {
		t.Error("scratch.txt should be deleted")
	}
	if repo.exists("docs/new-note.md") {
		t.Error("docs/new-note.md should be deleted")
	}
	if got := repo.read("keep.txt"); got != "modified tracked\n" {
		t.Errorf("tracked keep.txt should be untouched, got %q", got)
	}
}

func TestCleanUntrackedRefusesTrackedAndConflicted(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("keep.txt", "edited\n")
	if _, err := writer.PlanCleanUntracked(context.Background(), repo.root, []string{"keep.txt"}); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("tracked path err = %v, want ErrInvalidPath", err)
	}

	conflict := newRepo(t)
	conflict.git("checkout", "-q", "-b", "side")
	conflict.write("keep.txt", "side\n")
	conflict.git("commit", "-qam", "side")
	conflict.git("checkout", "-q", "main")
	conflict.write("keep.txt", "main\n")
	conflict.git("commit", "-qam", "main")
	if _, err := conflict.gitErr("merge", "side"); err == nil {
		t.Fatal("the merge should have conflicted")
	}
	if _, err := writer.PlanCleanUntracked(context.Background(), conflict.root, []string{"keep.txt"}); !errors.Is(err, ErrConflicted) {
		t.Errorf("conflicted path err = %v, want ErrConflicted", err)
	}
}

func TestCleanUntrackedWorksWithoutHead(t *testing.T) {
	writer := newWriter(t)
	repo := newEmptyRepo(t)
	repo.write("first.txt", "one\n")
	plan, err := writer.PlanCleanUntracked(context.Background(), repo.root, []string{"first.txt"})
	if err != nil {
		t.Fatalf("PlanCleanUntracked without HEAD failed: %v", err)
	}
	if _, err := writer.Apply(context.Background(), plan.Token); err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if repo.exists("first.txt") {
		t.Error("first.txt should be deleted")
	}
}

func TestCleanUntrackedDeletesNestedGitRepo(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	sub := repo.root + "/chatbot-client"
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	subCmd := exec.Command("git", "-C", sub, "init", "-q")
	if out, err := subCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init nested: %v %s", err, out)
	}
	if err := os.WriteFile(sub+"/README.md", []byte("nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := writer.PlanCleanUntracked(context.Background(), repo.root, []string{"chatbot-client/"})
	if err != nil {
		t.Fatalf("PlanCleanUntracked nested repo failed: %v", err)
	}
	if _, err := writer.Apply(context.Background(), plan.Token); err != nil {
		t.Fatalf("Apply nested repo failed: %v", err)
	}
	if repo.exists("chatbot-client") {
		t.Fatal("nested untracked git repository should be deleted with -ffd")
	}
}
