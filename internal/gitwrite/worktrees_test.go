package gitwrite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAddWorktreeCreatesTheBranchAndTheDirectory(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	path := filepath.Join(t.TempDir(), "feature")

	added, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "feature", StartPoint: "main",
	})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if !added.CreatedBranch || added.Path != path {
		t.Errorf("added = %+v", added)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the directory is gone: %v", err)
	}
	if !branchExistsIn(t, repo.root, "feature") {
		t.Error("the branch was not created")
	}
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(table) != 2 {
		t.Fatalf("worktrees = %+v", table)
	}
	if head := gitIn(t, path, "symbolic-ref", "--short", "HEAD"); head != "feature" {
		t.Errorf("the new worktree has %q checked out", head)
	}
	// The repository itself never moved.
	if head := repo.gitOut("symbolic-ref", "--short", "HEAD"); head != "main" {
		t.Errorf("the main repository is on %q", head)
	}
}

func TestAddWorktreeChecksOutAnExistingBranch(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.git("branch", "existing", "main")
	path := filepath.Join(t.TempDir(), "existing")

	added, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "existing", StartPoint: "main",
	})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// Without -b git reads the argument as a start point and detaches HEAD.
	if added.CreatedBranch {
		t.Error("the add claims it created an existing branch")
	}
	if head := gitIn(t, path, "symbolic-ref", "--short", "HEAD"); head != "existing" {
		t.Errorf("HEAD = %q, want the branch checked out", head)
	}
}

func TestAddWorktreeRefusesWhatItCannotDo(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "occupied"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := map[string]AddWorktreeOptions{
		"path exists":   {Path: filepath.Join(base, "occupied"), Branch: "taken"},
		"relative path": {Path: "relative/wt", Branch: "rel"},
		"unknown start point": {Path: filepath.Join(base, "unknown"),
			Branch: "unknown", StartPoint: "no-such-ref"},
		"invalid branch":     {Path: filepath.Join(base, "invalid"), Branch: "bad name"},
		"branch checked out": {Path: filepath.Join(base, "duplicate"), Branch: "main"},
	}
	for name, options := range cases {
		t.Run(name, func(t *testing.T) {
			options.RepositoryRoot = repo.root
			if _, err := writer.AddWorktree(context.Background(), options); err == nil {
				t.Fatalf("add accepted %+v", options)
			}
		})
	}
	// A refusal leaves nothing behind: not a directory, not a branch.
	for _, path := range []string{"unknown", "invalid", "duplicate"} {
		if _, err := os.Stat(filepath.Join(base, path)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was created", path)
		}
	}
	if branchExistsIn(t, repo.root, "unknown") {
		t.Error("the branch of a failed add was left behind")
	}
}

func TestRemoveWorktreeNeedsForceForADirtyOne(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	path := filepath.Join(t.TempDir(), "dirty")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "dirty", StartPoint: "main",
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "scratch.txt"), []byte("scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The untracked file is what git worktree remove refuses on, and what would be
	// gone for good if this forced without asking.
	if _, err := writer.PlanRemoveWorktree(context.Background(), repo.root, path, false); !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("err = %v, want ErrDirtyWorktree", err)
	}
	plan, err := writer.PlanRemoveWorktree(context.Background(), repo.root, path, true)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !plan.Impact.Dirty || plan.Impact.Untracked != 1 || plan.Impact.WorktreeBranch != "dirty" {
		t.Errorf("impact = %+v", plan.Impact)
	}
	apply(t, writer, plan)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the directory survived: %v", err)
	}
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil || len(table) != 1 {
		t.Errorf("worktrees = %+v (%v)", table, err)
	}
	// Removing a worktree never deletes its branch.
	if !branchExistsIn(t, repo.root, "dirty") {
		t.Error("the branch was deleted with the worktree")
	}
}

func TestRemoveWorktreeRefusesTheMainOne(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	if _, err := writer.PlanRemoveWorktree(context.Background(), repo.root, repo.root, true); !errors.Is(err, ErrMainWorktree) {
		t.Errorf("err = %v, want ErrMainWorktree", err)
	}
	if _, err := writer.PlanRemoveWorktree(context.Background(), repo.root,
		filepath.Join(t.TempDir(), "not-a-worktree"), true); !errors.Is(err, ErrNotAWorktree) {
		t.Errorf("err = %v, want ErrNotAWorktree", err)
	}
}

func TestRemoveWorktreePrunesADirectoryThatIsGone(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	// Under the repository, so the path keeps its spelling after deletion.
	path := filepath.Join(repo.root, "vanished")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "vanished", StartPoint: "main",
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}

	plan, err := writer.PlanRemoveWorktree(context.Background(), repo.root, path, false)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	// worktree remove refuses a path it cannot see; prune clears the entry.
	if len(plan.Commands) != 1 || plan.Commands[0].Args[1] != "prune" {
		t.Errorf("commands = %v", plan.Commands)
	}
	apply(t, writer, plan)
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil || len(table) != 1 {
		t.Errorf("worktrees = %+v (%v)", table, err)
	}
}

func TestPruneWorktrees(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	path := filepath.Join(repo.root, "pruned")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "pruned", StartPoint: "main",
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.PruneWorktrees(context.Background(), repo.root); err != nil {
		t.Fatalf("prune: %v", err)
	}
	if table, err := writer.ListWorktrees(context.Background(), repo.root); err != nil || len(table) != 1 {
		t.Errorf("worktrees = %+v (%v)", table, err)
	}
}
func TestPlanCarriesTheCallersSessionCount(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	path := filepath.Join(t.TempDir(), "busy")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root, Path: path, Branch: "busy", StartPoint: "main",
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
	// Running sessions belong to the caller: only it knows which worktree a live
	// terminal is sitting in.
	writer.Sessions = func(_, worktreePath string) int {
		if samePath(worktreePath, path) {
			return 2
		}
		return 0
	}
	plan, err := writer.PlanRemoveWorktree(context.Background(), repo.root, path, false)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	// git reports resolved paths, so the plan's is the kernel's spelling.
	if plan.Impact.RunningSessions != 2 || !samePath(plan.Impact.WorktreePath, path) {
		t.Errorf("impact = %+v", plan.Impact)
	}
}
