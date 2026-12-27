package gitwrite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func addManaged(t *testing.T, writer *Writer, root, name string) (AddedWorktree, error) {
	t.Helper()
	return writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: root,
		Path:           filepath.Join(root, ManagedWorktreeDir, name),
		Branch:         name,
		StartPoint:     "main",
	})
}

func TestManagedWorktreeLimitCountsOnlyManagedTrees(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)

	ordinary, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           filepath.Join(repo.root, ".worktrees", "ordinary"),
		Branch:         "ordinary",
		StartPoint:     "main",
	})
	if err != nil {
		t.Fatalf("ordinary worktree: %v", err)
	}
	if ordinary.Reused {
		t.Fatal("new ordinary worktree reported as reused")
	}
	for _, name := range []string{"topic-a", "topic-b", "topic-c"} {
		added, err := addManaged(t, writer, repo.root, name)
		if err != nil {
			t.Fatalf("managed %s: %v", name, err)
		}
		if added.Reused || !added.CreatedBranch {
			t.Fatalf("managed %s = %+v", name, added)
		}
	}

	_, err = addManaged(t, writer, repo.root, "topic-d")
	if !errors.Is(err, ErrManagedWorktreeLimit) {
		t.Fatalf("fourth managed worktree error = %v, want ErrManagedWorktreeLimit", err)
	}
	if _, err := os.Stat(filepath.Join(repo.root, ManagedWorktreeDir, "topic-d")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused managed worktree was created: %v", err)
	}
	if branchExistsIn(t, repo.root, "topic-d") {
		t.Fatal("refused managed worktree left its branch behind")
	}
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil || len(table) != 5 {
		t.Fatalf("worktrees after limit = %+v (err=%v), want main + ordinary + 3 managed", table, err)
	}
	for _, name := range []string{"topic-a", "topic-b", "topic-c"} {
		if _, err := os.Stat(filepath.Join(repo.root, ManagedWorktreeDir, name)); err != nil {
			t.Fatalf("existing managed worktree %s was removed: %v", name, err)
		}
	}

	// Reuse happens before the limit check and reports Reused.
	reused, err := addManaged(t, writer, repo.root, "topic-a")
	if err != nil {
		t.Fatalf("reuse at limit: %v", err)
	}
	if !reused.Reused || reused.CreatedBranch || !samePath(reused.Path, filepath.Join(repo.root, ManagedWorktreeDir, "topic-a")) {
		t.Fatalf("reused = %+v", reused)
	}
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           filepath.Join(repo.root, ManagedWorktreeDir, "topic-a"),
		Branch:         "other-branch",
	}); !errors.Is(err, ErrPathExists) {
		t.Fatalf("reuse with another branch error = %v, want ErrPathExists", err)
	}

	// Ordinary user worktrees are outside the cap and stay usable while managed
	// worktrees are at the limit.
	secondOrdinary, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           filepath.Join(repo.root, ".worktrees", "ordinary-2"),
		Branch:         "ordinary-2",
		StartPoint:     "main",
	})
	if err != nil {
		t.Fatalf("ordinary worktree after managed limit: %v", err)
	}
	if secondOrdinary.Path == "" {
		t.Fatal("ordinary worktree not created")
	}
	table, err = writer.ListWorktrees(context.Background(), repo.root)
	if err != nil || len(table) != 6 {
		t.Fatalf("worktrees after ordinary add = %+v (err=%v)", table, err)
	}
}

func TestManagedWorktreeLimitSerializesConcurrentCreators(t *testing.T) {
	repo := newRepo(t)
	const attempts = 6
	writers := make([]*Writer, attempts)
	for i := range writers {
		writers[i] = newWriter(t)
	}
	type outcome struct {
		index int
		added AddedWorktree
		err   error
	}
	results := make(chan outcome, attempts)
	var start sync.WaitGroup
	start.Add(1)
	var done sync.WaitGroup
	for i := 0; i < attempts; i++ {
		done.Add(1)
		go func(index int) {
			defer done.Done()
			start.Wait()
			name := "race-" + string(rune('a'+index))
			added, err := addManaged(t, writers[index], repo.root, name)
			results <- outcome{index: index, added: added, err: err}
		}(i)
	}
	start.Done()
	done.Wait()
	close(results)

	succeeded := 0
	created := 0
	for result := range results {
		switch {
		case result.err == nil:
			succeeded++
			if !result.added.Reused {
				created++
			}
		case errors.Is(result.err, ErrManagedWorktreeLimit):
		default:
			t.Fatalf("attempt %d unexpected error: %v", result.index, result.err)
		}
	}
	if succeeded != DefaultManagedWorktreeLimit || created != DefaultManagedWorktreeLimit {
		t.Fatalf("succeeded=%d created=%d, want %d", succeeded, created, DefaultManagedWorktreeLimit)
	}
	table, err := writers[0].ListWorktrees(context.Background(), repo.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := countManagedWorktrees(repo.root, table); got != DefaultManagedWorktreeLimit {
		t.Fatalf("managed worktrees = %d (%+v), want %d", got, table, DefaultManagedWorktreeLimit)
	}
}

func TestManagedWorktreeConcurrentSamePathReusesOneTree(t *testing.T) {
	repo := newRepo(t)
	const attempts = 4
	writers := make([]*Writer, attempts)
	for i := range writers {
		writers[i] = newWriter(t)
	}
	var created atomic.Int32
	var failures atomic.Int32
	var start sync.WaitGroup
	start.Add(1)
	var done sync.WaitGroup
	for i := 0; i < attempts; i++ {
		done.Add(1)
		go func(index int) {
			defer done.Done()
			start.Wait()
			added, err := addManaged(t, writers[index], repo.root, "shared-topic")
			if err != nil {
				failures.Add(1)
				return
			}
			if !added.Reused {
				created.Add(1)
			}
		}(i)
	}
	start.Done()
	done.Wait()
	if failures.Load() != 0 {
		t.Fatalf("%d concurrent reuses failed", failures.Load())
	}
	if created.Load() != 1 {
		t.Fatalf("created %d worktrees for one path, want 1", created.Load())
	}
	table, err := writers[0].ListWorktrees(context.Background(), repo.root)
	if err != nil || len(table) != 2 {
		t.Fatalf("worktrees = %+v (err=%v), want main + shared", table, err)
	}
}

func TestManagedWorktreeLimitUsesMainRootFromLinkedRepositoryRoot(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	ordinary, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           filepath.Join(repo.root, ".worktrees", "ordinary"),
		Branch:         "ordinary",
		StartPoint:     "main",
	})
	if err != nil {
		t.Fatalf("ordinary worktree: %v", err)
	}
	for _, name := range []string{"topic-a", "topic-b", "topic-c"} {
		if _, err := addManaged(t, writer, repo.root, name); err != nil {
			t.Fatalf("managed %s: %v", name, err)
		}
	}
	managedA := filepath.Join(repo.root, ManagedWorktreeDir, "topic-a")
	nestedOrdinary := filepath.Join(ordinary.Path, "nested")
	nestedManaged := filepath.Join(managedA, "nested")
	for _, dir := range []string{nestedOrdinary, nestedManaged} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkedRoots := []string{ordinary.Path, managedA, nestedOrdinary, nestedManaged}
	for index, root := range linkedRoots {
		target := filepath.Join(repo.root, ManagedWorktreeDir, "over-limit-"+string(rune('a'+index)))
		_, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
			RepositoryRoot: root,
			Path:           target,
			Branch:         "bad branch",
		})
		if !errors.Is(err, ErrManagedWorktreeLimit) {
			t.Fatalf("linked root %q over-limit error = %v, want ErrManagedWorktreeLimit", root, err)
		}
		if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("linked root %q refused target was created: %v", root, statErr)
		}
		if branchExistsIn(t, repo.root, "bad branch") {
			t.Fatalf("linked root %q refused target left a branch", root)
		}
		reused, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
			RepositoryRoot: root,
			Path:           managedA,
			Branch:         "topic-a",
		})
		if err != nil {
			t.Fatalf("linked root %q reuse: %v", root, err)
		}
		if !reused.Reused || !samePath(reused.Path, managedA) || !samePath(reused.RepositoryRoot, repo.root) {
			t.Fatalf("linked root %q reused = %+v", root, reused)
		}
		if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
			RepositoryRoot: root,
			Path:           managedA,
			Branch:         "other-branch",
		}); !errors.Is(err, ErrPathExists) {
			t.Fatalf("linked root %q branch mismatch error = %v, want ErrPathExists", root, err)
		}
		if branchExistsIn(t, repo.root, "other-branch") {
			t.Fatalf("linked root %q branch mismatch left a branch", root)
		}
	}
	nestedTarget := filepath.Join(repo.root, ManagedWorktreeDir, "nested-dir", "deep")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: nestedOrdinary,
		Path:           nestedTarget,
		Branch:         "bad branch",
	}); !errors.Is(err, ErrManagedWorktreeLimit) {
		t.Fatalf("nested managed target error = %v, want ErrManagedWorktreeLimit", err)
	}
	if _, err := os.Stat(filepath.Join(repo.root, ManagedWorktreeDir, "nested-dir")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused nested managed target was created: %v", err)
	}
	ordinaryTarget := filepath.Join(repo.root, ".worktrees", "after-limit")
	addedOrdinary, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: ordinary.Path,
		Path:           ordinaryTarget,
		Branch:         "after-limit",
		StartPoint:     "main",
	})
	if err != nil {
		t.Fatalf("ordinary worktree from linked root at limit: %v", err)
	}
	if addedOrdinary.Reused {
		t.Fatalf("ordinary worktree from linked root = %+v", addedOrdinary)
	}
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := countManagedWorktrees(repo.root, table); got != DefaultManagedWorktreeLimit {
		t.Fatalf("managed worktrees = %d, want %d", got, DefaultManagedWorktreeLimit)
	}
}

func TestManagedWorktreeBranchMismatchLeavesNoDirectoryOrBranch(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	target := filepath.Join(repo.root, ManagedWorktreeDir, "branch-mismatch")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           target,
		Branch:         "existing-branch",
		StartPoint:     "main",
	}); err != nil {
		t.Fatalf("create existing worktree: %v", err)
	}
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           target,
		Branch:         "other-branch",
	}); !errors.Is(err, ErrPathExists) {
		t.Fatalf("branch mismatch error = %v, want ErrPathExists", err)
	}
	if branchExistsIn(t, repo.root, "other-branch") {
		t.Fatal("branch mismatch left other-branch behind")
	}
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := findWorktree(table, target)
	if !ok || entry.Branch != "existing-branch" {
		t.Fatalf("existing worktree changed after mismatch: %+v", entry)
	}
	invalidTarget := filepath.Join(repo.root, ManagedWorktreeDir, "invalid-branch")
	if _, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: repo.root,
		Path:           invalidTarget,
		Branch:         "bad branch",
	}); !errors.Is(err, ErrInvalidBranch) {
		t.Fatalf("invalid branch error = %v, want ErrInvalidBranch", err)
	}
	if _, err := os.Stat(invalidTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid branch target was created: %v", err)
	}
	if branchExistsIn(t, repo.root, "bad branch") {
		t.Fatal("invalid branch left a ref behind")
	}
}

func TestManagedWorktreeLimitCountsOverLimitFromLinkedRoot(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	for index := 0; index < 6; index++ {
		name := "seed-" + string(rune('a'+index))
		repo.git("worktree", "add", "-q", "-b", name,
			filepath.Join(repo.root, ManagedWorktreeDir, name), "main")
	}
	linked := filepath.Join(t.TempDir(), "ordinary-linked")
	repo.git("worktree", "add", "-q", "-b", "linked-branch", linked, "main")
	target := filepath.Join(repo.root, ManagedWorktreeDir, "over-six")
	_, err := writer.AddWorktree(context.Background(), AddWorktreeOptions{
		RepositoryRoot: linked,
		Path:           target,
		Branch:         "bad branch",
	})
	if !errors.Is(err, ErrManagedWorktreeLimit) {
		t.Fatalf("over-six linked-root error = %v, want ErrManagedWorktreeLimit", err)
	}
	if _, statErr := os.Stat(target); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused over-six target was created: %v", statErr)
	}
	if branchExistsIn(t, repo.root, "bad branch") {
		t.Fatal("refused over-six target left a branch")
	}
	table, err := writer.ListWorktrees(context.Background(), repo.root)
	if err != nil {
		t.Fatal(err)
	}
	if got := countManagedWorktrees(repo.root, table); got != 6 {
		t.Fatalf("managed worktrees = %d, want 6", got)
	}
}
