package gitwrite

import (
	"context"
	"errors"
	"testing"
)

// divergedRepo has main and side each editing the same line of keep.txt and
// leaves side checked out: the state a rebase stops in.
func divergedRepo(t *testing.T) *testRepo {
	t.Helper()
	repo := newRepo(t)
	repo.git("checkout", "-b", "side")
	repo.write("keep.txt", "one\nSIDE\nthree\n")
	repo.git("commit", "-am", "side edit")
	repo.git("checkout", "main")
	repo.write("keep.txt", "one\nMAIN\nthree\n")
	repo.git("commit", "-am", "main edit")
	repo.git("checkout", "side")
	return repo
}

func rebaseConflictRepo(t *testing.T) *testRepo {
	t.Helper()
	repo := divergedRepo(t)
	if out, err := repo.gitErr("rebase", "main"); err == nil {
		t.Fatalf("rebase main did not conflict: %s", out)
	}
	return repo
}

func TestOperationAbortRebase(t *testing.T) {
	repo := rebaseConflictRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if _, err := writer.OperationAbort(ctx, repo.root, "rebase"); err != nil {
		t.Fatalf("abort: %v", err)
	}
	if repo.exists(".git/rebase-merge") || repo.exists(".git/rebase-apply") {
		t.Error("a rebase directory survived the abort")
	}
	if got := repo.read("keep.txt"); got != "one\nSIDE\nthree\n" {
		t.Errorf("contents = %q", got)
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "side edit" {
		t.Errorf("HEAD subject = %q", got)
	}
}

func TestOperationSkipRebase(t *testing.T) {
	repo := rebaseConflictRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if _, err := writer.OperationSkip(ctx, repo.root, "rebase"); err != nil {
		t.Fatalf("skip: %v", err)
	}
	if repo.exists(".git/rebase-merge") || repo.exists(".git/rebase-apply") {
		t.Error("a rebase directory survived the skip")
	}
	if got := repo.read("keep.txt"); got != "one\nMAIN\nthree\n" {
		t.Errorf("contents = %q", got)
	}
	if got := repo.gitOut("log", "-1", "--format=%s"); got != "main edit" {
		t.Errorf("HEAD subject = %q", got)
	}
}

func TestOperationContinueRebase(t *testing.T) {
	repo := rebaseConflictRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if err := writer.ResolveConflict(ctx, repo.root, "keep.txt", Theirs); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, err := writer.OperationContinue(ctx, repo.root, "rebase"); err != nil {
		t.Fatalf("continue: %v", err)
	}
	if repo.exists(".git/rebase-merge") || repo.exists(".git/rebase-apply") {
		t.Error("a rebase directory survived the continue")
	}
	if got := repo.gitOut("log", "-2", "--format=%s"); got != "side edit\nmain edit" {
		t.Errorf("log = %q", got)
	}
}

func TestOperationRejectsBadKinds(t *testing.T) {
	repo := newRepo(t)
	writer := newWriter(t)
	ctx := context.Background()
	if _, err := writer.OperationContinue(ctx, repo.root, "frobnicate"); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("unknown kind err = %v, want ErrInvalidOption", err)
	}
	if _, err := writer.OperationSkip(ctx, repo.root, "merge"); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("merge skip err = %v, want ErrInvalidOption", err)
	}
}
