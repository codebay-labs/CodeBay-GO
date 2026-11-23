package gitread

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

func TestOperationIdle(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	operation, err := reader.Operation(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	if operation.InProgress || operation.Kind != "" {
		t.Errorf("operation = %+v, want none", operation)
	}
}

func TestOperationOfAMerge(t *testing.T) {
	repo := conflictedRepository(t)
	reader := gitOrSkip(t)
	operation, err := reader.Operation(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	if !operation.InProgress || operation.Kind != OperationMerge {
		t.Errorf("operation = %+v, want a merge", operation)
	}
}

func TestOperationOfACherryPick(t *testing.T) {
	repo := newRepository(t)
	repo.write("f.txt", "base\n")
	repo.git("add", "f.txt")
	repo.git("commit", "-q", "-m", "base")
	repo.git("checkout", "-q", "-b", "side")
	repo.write("f.txt", "side\n")
	repo.git("commit", "-q", "-am", "side")
	side := repo.revParse("side")
	repo.git("checkout", "-q", "main")
	repo.write("f.txt", "main\n")
	repo.git("commit", "-q", "-am", "main")
	repo.git("cherry-pick", side)

	reader := gitOrSkip(t)
	operation, err := reader.Operation(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	if operation.Kind != OperationCherryPick {
		t.Errorf("operation = %+v, want a cherry-pick", operation)
	}
}

func TestOperationOfARebase(t *testing.T) {
	repo := newRepository(t)
	repo.write("f.txt", "base\n")
	repo.git("add", "f.txt")
	repo.git("commit", "-q", "-m", "base")
	repo.git("checkout", "-q", "-b", "topic")
	repo.write("topic.txt", "topic\n")
	repo.git("add", "topic.txt")
	repo.git("commit", "-q", "-m", "topic one")
	repo.write("f.txt", "topic\n")
	repo.git("commit", "-q", "-am", "topic two")
	repo.write("README.md", "one\ntwo\nthree\nfour\n")
	repo.git("commit", "-q", "-am", "topic three")
	repo.git("checkout", "-q", "main")
	repo.write("f.txt", "main\n")
	repo.git("commit", "-q", "-am", "main work")
	repo.git("checkout", "-q", "topic")
	repo.git("rebase", "main")

	reader := gitOrSkip(t)
	operation, err := reader.Operation(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	if operation.Kind != OperationRebase {
		t.Errorf("operation = %+v, want a rebase", operation)
	}
	// The first patch applied and the second conflicted, so the sequencer is two
	// steps into three.
	if operation.Step != 2 || operation.Total != 3 {
		t.Errorf("progress = %d/%d, want 2/3", operation.Step, operation.Total)
	}
}

func TestOperationOfARevert(t *testing.T) {
	repo := newRepository(t)
	repo.write("f.txt", "one\n")
	repo.git("add", "f.txt")
	repo.git("commit", "-q", "-m", "add the file")
	added := repo.revParse("HEAD")
	repo.write("f.txt", "two\n")
	repo.git("commit", "-q", "-am", "change the file")
	repo.git("revert", "--no-edit", added)

	reader := gitOrSkip(t)
	operation, err := reader.Operation(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	if operation.Kind != OperationRevert {
		t.Errorf("operation = %+v, want a revert", operation)
	}
}

func TestOperationInALinkedWorktree(t *testing.T) {
	// A linked worktree's git directory is absolute and lives under .git/worktrees,
	// so the marker lookup has to follow git's answer rather than join the root.
	repo := newRepository(t)
	reader := gitOrSkip(t)
	linked := filepath.Join(t.TempDir(), "feature")
	if _, err := reader.Runner.Query(context.Background(), repo.root, gitx.TierRead,
		"worktree", "add", "-b", "feature", linked); err != nil {
		t.Fatalf("worktree add: %v", err)
	}
	operation, err := reader.Operation(context.Background(), linked)
	if err != nil {
		t.Fatalf("operation: %v", err)
	}
	if operation.InProgress {
		t.Errorf("operation = %+v, want none", operation)
	}
}
