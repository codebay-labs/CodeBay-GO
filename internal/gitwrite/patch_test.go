package gitwrite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

func TestStagePatchForwardAndReverse(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("keep.txt", "one\nTWO\nthree\n")
	patch := repo.gitOut("diff", "--", "keep.txt")
	if err := writer.StagePatch(ctx, repo.root, asPatch(patch), false); err != nil {
		t.Fatalf("stage forward: %v", err)
	}
	if repo.find("keep.txt", gitread.Staged) == nil {
		t.Fatalf("keep.txt is not staged: %v", repo.status().Changes)
	}
	cached := repo.gitOut("diff", "--cached", "--", "keep.txt")
	if err := writer.StagePatch(ctx, repo.root, asPatch(cached), true); err != nil {
		t.Fatalf("stage reverse: %v", err)
	}
	if repo.find("keep.txt", gitread.Staged) != nil {
		t.Errorf("keep.txt is still staged: %v", repo.status().Changes)
	}
	if repo.find("keep.txt", gitread.Unstaged) == nil {
		t.Errorf("the worktree edit was lost: %v", repo.status().Changes)
	}
}

// asPatch restores the trailing newline the fixture helper trims; git apply
// rejects a diff that does not end with one.
func asPatch(diff string) []byte {
	return []byte(diff + "\n")
}

func TestStagePatchRejectsBadInput(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("keep.txt", "one\nTWO\nthree\n")
	if err := writer.StagePatch(ctx, repo.root, []byte("this is not a patch\n"), false); err == nil {
		t.Fatal("a bad patch was applied")
	}
	if repo.find("keep.txt", gitread.Staged) != nil {
		t.Errorf("a failed patch staged something: %v", repo.status().Changes)
	}
	if err := writer.StagePatch(ctx, repo.root, []byte("  \n"), false); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("empty patch err = %v, want ErrInvalidOption", err)
	}
	if repo.find("keep.txt", gitread.Staged) != nil {
		t.Errorf("a refused patch staged something: %v", repo.status().Changes)
	}
}

func TestStagePatchRejectsUnsupportedPayloads(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	ctx := context.Background()
	multi := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-x\n+y\n" +
		"diff --git a/b.txt b/b.txt\n--- a/b.txt\n+++ b/b.txt\n@@ -1 +1 @@\n-x\n+y\n"
	cases := map[string]string{
		"two files": multi,
		"binary":    "diff --git a/a.png b/a.png\nGIT binary patch\nliteral 3\nKcmZ?\n",
		"nul byte":  "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-x\n+y\n\x00",
		"rename":    "diff --git a/old.txt b/new.txt\nsimilarity index 100%\nrename from old.txt\nrename to new.txt\n",
	}
	for name, patch := range cases {
		t.Run(name, func(t *testing.T) {
			if err := writer.StagePatch(ctx, repo.root, []byte(patch), false); !errors.Is(err, ErrInvalidOption) {
				t.Errorf("err = %v, want ErrInvalidOption", err)
			}
		})
	}
	// Content may mention a diff header; only a line that starts one is a file.
	mention := "diff --git a/doc.md b/doc.md\n--- a/doc.md\n+++ b/doc.md\n@@ -1 +1 @@\n-x\n+diff --git a/fake b/fake\n"
	if err := checkStagePatch([]byte(mention)); err != nil {
		t.Errorf("a hunk mentioning a header was refused: %v", err)
	}
}

// conflictRepo leaves a merge stopped on keep.txt: both branches changed the middle line.
func conflictRepo(t *testing.T) *testRepo {
	t.Helper()
	repo := newRepo(t)
	repo.git("checkout", "-b", "side")
	repo.write("keep.txt", "one\nSIDE\nthree\n")
	repo.git("commit", "-am", "side edit")
	repo.git("checkout", "main")
	repo.write("keep.txt", "one\nMAIN\nthree\n")
	repo.git("commit", "-am", "main edit")
	if out, err := repo.gitErr("merge", "side"); err == nil {
		t.Fatalf("merge side did not conflict: %s", out)
	}
	return repo
}

func TestResolveConflictTheirsContinuesMerge(t *testing.T) {
	repo := conflictRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if err := writer.ResolveConflict(ctx, repo.root, "keep.txt", Theirs); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := repo.read("keep.txt"); got != "one\nSIDE\nthree\n" {
		t.Errorf("contents = %q", got)
	}
	if repo.find("keep.txt", gitread.Conflicted) != nil {
		t.Errorf("keep.txt is still conflicted: %v", repo.status().Changes)
	}
	if repo.find("keep.txt", gitread.Staged) == nil {
		t.Errorf("keep.txt resolved but not staged: %v", repo.status().Changes)
	}
	if _, err := writer.OperationContinue(ctx, repo.root, "merge"); err != nil {
		t.Fatalf("continue: %v", err)
	}
	if repo.exists(".git/MERGE_HEAD") {
		t.Error("MERGE_HEAD is still there")
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); !strings.HasPrefix(got, "Merge") {
		t.Errorf("merge commit subject = %q", got)
	}
}

func TestResolveConflictOursThenAbort(t *testing.T) {
	repo := conflictRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if err := writer.ResolveConflict(ctx, repo.root, "keep.txt", Ours); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := repo.read("keep.txt"); got != "one\nMAIN\nthree\n" {
		t.Errorf("contents = %q", got)
	}
	if _, err := writer.OperationAbort(ctx, repo.root, "merge"); err != nil {
		t.Fatalf("abort: %v", err)
	}
	if repo.exists(".git/MERGE_HEAD") {
		t.Error("MERGE_HEAD survived the abort")
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "main edit" {
		t.Errorf("HEAD subject = %q", got)
	}
}

func TestResolveConflictRejectsBadArguments(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if err := writer.ResolveConflict(ctx, repo.root, "keep.txt", ConflictSide(9)); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("bad side err = %v, want ErrInvalidOption", err)
	}
	if err := writer.ResolveConflict(ctx, repo.root, "../outside.txt", Ours); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("bad path err = %v, want ErrInvalidPath", err)
	}
}

func TestRevertWorktreePatch(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	repo.write("keep.txt", "one\nTWO\nthree\n")
	diff := repo.gitOut("diff", "keep.txt") + "\n"
	if err := writer.RevertWorktreePatch(ctx, repo.root, []byte(diff)); err != nil {
		t.Fatalf("revert worktree patch: %v", err)
	}
	if got := repo.read("keep.txt"); got != "one\ntwo\nthree\n" {
		t.Errorf("after revert keep.txt = %q", got)
	}
}
