package gitread

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

func TestFilePatchStagedAndUnstaged(t *testing.T) {
	repo := newRepository(t)
	repo.write("README.md", "one\nTWO\nthree\n")
	repo.git("add", "README.md")
	repo.write("README.md", "one\nTWO\nthree\nFOUR\n")

	reader := gitOrSkip(t)
	staged := repo.find("README.md", Staged)
	if staged == nil {
		t.Fatal("no staged row")
	}
	patch, err := reader.FilePatch(context.Background(), repo.root, *staged)
	if err != nil {
		t.Fatalf("staged patch: %v", err)
	}
	if patch.AddedLines() != 1 || patch.RemovedLines() != 1 {
		t.Errorf("staged counts = %d/%d", patch.AddedLines(), patch.RemovedLines())
	}
	if patch.Truncated {
		t.Error("staged patch reported truncated")
	}

	unstaged := repo.find("README.md", Unstaged)
	if unstaged == nil {
		t.Fatal("no unstaged row")
	}
	patch, err = reader.FilePatch(context.Background(), repo.root, *unstaged)
	if err != nil {
		t.Fatalf("unstaged patch: %v", err)
	}
	// Measured against the index, not against HEAD.
	if patch.AddedLines() != 1 || patch.RemovedLines() != 0 {
		t.Errorf("unstaged counts = %d/%d", patch.AddedLines(), patch.RemovedLines())
	}
}

func TestFilePatchFromASubdirectory(t *testing.T) {
	// Every path a change carries is root-relative, so the patch read has to run
	// at the root; from a subdirectory git would resolve the pathspec against it
	// and match nothing.
	repo := newRepository(t)
	sub := filepath.Join(repo.root, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// The edited file sits above the subdirectory, so a pathspec resolved against
	// the subdirectory matches nothing and the patch comes back empty.
	repo.write("top-level.txt", "one\ntwo\n")
	repo.write("nested/inner.txt", "one\ntwo\n")

	reader := gitOrSkip(t)
	status, err := reader.ReadStatus(context.Background(), sub)
	if err != nil {
		t.Fatalf("read status: %v", err)
	}
	tests := []struct {
		path string
		area Area
	}{
		{"top-level.txt", UntrackedArea},
		{"nested/inner.txt", UntrackedArea},
	}
	for _, tc := range tests {
		change := findChange(status.Changes, tc.path)
		if change == nil {
			t.Fatalf("no row for %q", tc.path)
		}
		patch, err := reader.FilePatch(context.Background(), sub, *change)
		if err != nil {
			t.Fatalf("patch for %q: %v", tc.path, err)
		}
		if patch.AddedLines() != 2 {
			t.Errorf("%q added = %d, want 2", tc.path, patch.AddedLines())
		}
	}

	// A tracked edit above the subdirectory goes through a pathspec, which is
	// resolved against the working directory.
	repo.git("add", "top-level.txt")
	repo.git("commit", "-m", "add the top level file")
	repo.write("top-level.txt", "one\nTWO\n")
	tracked := findChange(repo.status().Changes, "top-level.txt")
	if tracked == nil {
		t.Fatal("no row for the tracked edit")
	}
	patch, err := reader.FilePatch(context.Background(), sub, *tracked)
	if err != nil {
		t.Fatalf("tracked patch: %v", err)
	}
	if patch.AddedLines() != 1 || patch.RemovedLines() != 1 {
		t.Errorf("tracked counts = %d/%d, want 1/1",
			patch.AddedLines(), patch.RemovedLines())
	}
}

func TestFilePatchUntrackedIsWholeFile(t *testing.T) {
	repo := newRepository(t)
	repo.write("scratch.txt", "one\ntwo\nthree\n")
	change := repo.find("scratch.txt", UntrackedArea)
	if change == nil {
		t.Fatal("no untracked row")
	}

	reader := gitOrSkip(t)
	patch, err := reader.FilePatch(context.Background(), repo.root, *change)
	if err != nil {
		t.Fatalf("untracked patch: %v", err)
	}
	if patch.AddedLines() != 3 || patch.RemovedLines() != 0 {
		t.Errorf("counts = %d/%d", patch.AddedLines(), patch.RemovedLines())
	}
	for _, hunk := range patch.Hunks {
		for _, line := range hunk.Lines {
			if line.OldNumber != nil {
				t.Errorf("untracked line has an old number: %q", line.Text)
			}
		}
	}
}

func TestFilePatchRenameHasNoHunks(t *testing.T) {
	repo := newRepository(t)
	repo.git("mv", "moved.txt", "renamed.txt")
	change := repo.find("renamed.txt", Staged)
	if change == nil || change.Kind != Renamed {
		t.Fatalf("rename row = %+v", change)
	}

	reader := gitOrSkip(t)
	patch, err := reader.FilePatch(context.Background(), repo.root, *change)
	if err != nil {
		t.Fatalf("rename patch: %v", err)
	}
	if len(patch.Hunks) != 0 {
		t.Errorf("hunks = %d, want none", len(patch.Hunks))
	}
	if !patch.HasNoTextualChanges() {
		t.Error("a pure rename draws the no-textual-changes state")
	}
	if patch.OriginalPath != "moved.txt" {
		t.Errorf("original path = %q", patch.OriginalPath)
	}
}

func TestFilePatchBinary(t *testing.T) {
	repo := newRepository(t)
	path := filepath.Join(repo.root, "blob.bin")
	if err := os.WriteFile(path, []byte{'b', 'i', 'n', 0, 1, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	repo.git("add", "blob.bin")
	change := repo.find("blob.bin", Staged)
	if change == nil {
		t.Fatal("no row for the binary file")
	}

	reader := gitOrSkip(t)
	patch, err := reader.FilePatch(context.Background(), repo.root, *change)
	if err != nil {
		t.Fatalf("binary patch: %v", err)
	}
	if !patch.Binary || len(patch.Hunks) != 0 {
		t.Errorf("binary = %v hunks = %d", patch.Binary, len(patch.Hunks))
	}
}

func TestFilePatchRenamedThenEditedKeepsBothPaths(t *testing.T) {
	// A rename whose destination also changed: the pathspec has to name both, or
	// git answers "new file" and the row draws as added.
	repo := newRepository(t)
	var lines string
	for index := 0; index < 20; index++ {
		lines += "line " + string(rune('a'+index)) + "\n"
	}
	repo.write("long.txt", lines)
	repo.git("add", "long.txt")
	repo.git("commit", "-m", "add a long file")
	repo.git("mv", "long.txt", "renamed-long.txt")
	repo.write("renamed-long.txt", strings.Replace(lines, "line a", "line A", 1))
	repo.git("add", "renamed-long.txt")

	change := repo.find("renamed-long.txt", Staged)
	if change == nil || change.Kind != Renamed {
		t.Fatalf("row = %+v, want a rename", change)
	}
	reader := gitOrSkip(t)
	patch, err := reader.FilePatch(context.Background(), repo.root, *change)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if patch.OriginalPath != "long.txt" {
		t.Errorf("original path = %q", patch.OriginalPath)
	}
	if patch.AddedLines() != 1 || patch.RemovedLines() != 1 {
		t.Errorf("counts = %d/%d, want the one edited line",
			patch.AddedLines(), patch.RemovedLines())
	}
}

func TestFilePatchTruncatesAtTheLimit(t *testing.T) {
	repo := newRepository(t)
	// Past DiffLimit so the read hits its ceiling and git is killed.
	var builder strings.Builder
	for line := 0; builder.Len() < DiffLimit+4096; line++ {
		builder.WriteString("line ")
		builder.WriteString(strings.Repeat("x", 60))
		builder.WriteByte('\n')
	}
	repo.write("huge.txt", builder.String())
	change := repo.find("huge.txt", UntrackedArea)
	if change == nil {
		t.Fatal("no row for the large file")
	}

	reader := gitOrSkip(t)
	patch, err := reader.FilePatch(context.Background(), repo.root, *change)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if !patch.Truncated {
		t.Error("a patch past the ceiling is not marked truncated")
	}
}

func TestFilePatchWithIgnoresWhitespace(t *testing.T) {
	repo := newRepository(t)
	// The same words, re-indented: a whitespace-only change is a change until the
	// reader asks to ignore it.
	repo.write("README.md", "one\n\t two   \nthree\n")
	change := repo.find("README.md", Unstaged)
	if change == nil {
		t.Fatal("no unstaged row")
	}

	reader := gitOrSkip(t)
	plain, err := reader.FilePatch(context.Background(), repo.root, *change)
	if err != nil {
		t.Fatalf("plain patch: %v", err)
	}
	if plain.AddedLines() != 1 || plain.RemovedLines() != 1 {
		t.Errorf("plain counts = %d/%d, want the whitespace change",
			plain.AddedLines(), plain.RemovedLines())
	}

	ignored, err := reader.FilePatchWith(context.Background(), repo.root, *change,
		FilePatchOptions{IgnoreWhitespace: true})
	if err != nil {
		t.Fatalf("ignoring patch: %v", err)
	}
	if len(ignored.Hunks) != 0 || !ignored.HasNoTextualChanges() {
		t.Errorf("hunks = %d, want the change ignored", len(ignored.Hunks))
	}
}

func TestFilePatchWithContextLines(t *testing.T) {
	repo := newRepository(t)
	repo.write("ctx.txt", strings.Repeat("line\n", 10))
	repo.git("add", "ctx.txt")
	repo.git("commit", "-q", "-m", "add the context file")
	// One changed line in the middle, so the hunk's size is the context alone.
	var edited strings.Builder
	edited.WriteString(strings.Repeat("line\n", 4))
	edited.WriteString("LINE\n")
	edited.WriteString(strings.Repeat("line\n", 5))
	repo.write("ctx.txt", edited.String())
	change := repo.find("ctx.txt", Unstaged)
	if change == nil {
		t.Fatal("no unstaged row")
	}

	reader := gitOrSkip(t)
	tight, err := reader.FilePatchWith(context.Background(), repo.root, *change,
		FilePatchOptions{ContextLines: 1})
	if err != nil {
		t.Fatalf("tight patch: %v", err)
	}
	// One changed line draws as a removal and an addition, with one unchanged line
	// either side of it.
	if len(tight.Hunks) != 1 || len(tight.Hunks[0].Lines) != 4 {
		t.Errorf("tight hunks = %+v, want one changed line and one either side", tight.Hunks)
	}

	// The zero value is what FilePatch asks for: three lines either side.
	wide, err := reader.FilePatchWith(context.Background(), repo.root, *change, FilePatchOptions{})
	if err != nil {
		t.Fatalf("wide patch: %v", err)
	}
	if len(wide.Hunks) != 1 || len(wide.Hunks[0].Lines) != 8 {
		t.Errorf("wide hunks = %+v, want three lines either side", wide.Hunks)
	}
}

func TestWorktreesListsMainAndLinked(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	reader.Runner.Query(context.Background(), repo.root, gitx.TierRead,
		"worktree", "add", "-b", "feature", filepath.Join(t.TempDir(), "feature"))

	entries, err := reader.Worktrees(context.Background(), repo.root)
	if err != nil {
		t.Fatalf("worktrees: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if resolvedPath(t, entries[0].Path) != resolvedPath(t, repo.root) {
		t.Errorf("first entry = %q, want the main worktree", entries[0].Path)
	}
	if entries[0].Branch != "main" {
		t.Errorf("main branch = %q", entries[0].Branch)
	}
	if entries[1].Branch != "feature" {
		t.Errorf("linked branch = %q", entries[1].Branch)
	}
}

func TestBranchesAgainstARealRepository(t *testing.T) {
	repo := newRepository(t)
	repo.git("branch", "feature")
	reader := gitOrSkip(t)

	branches, err := reader.Branches(context.Background(), repo.root, "main")
	if err != nil {
		t.Fatalf("branches: %v", err)
	}
	var names []string
	for _, branch := range branches {
		names = append(names, branch.Name)
	}
	if !equalStrings(names, []string{"feature", "main"}) {
		t.Fatalf("branches = %v", names)
	}
	for _, branch := range branches {
		if !branch.MergedIntoTarget {
			t.Errorf("%s is not marked merged into main", branch.Name)
		}
		if branch.Upstream != "" {
			t.Errorf("%s has an upstream: %q", branch.Name, branch.Upstream)
		}
	}
	main := branches[1]
	if main.CheckedOutAt == "" {
		t.Error("main is not marked as checked out")
	}
	if main.Subject != "first" {
		t.Errorf("main subject = %q", main.Subject)
	}
}

func TestBranchesWriteCountAdvances(t *testing.T) {
	repo := newRepository(t)
	repo.git("checkout", "-b", "topic")
	repo.write("topic.txt", "topic\n")
	repo.git("add", "topic.txt")
	repo.git("commit", "-m", "topic work")
	repo.git("checkout", "main")

	reader := gitOrSkip(t)
	branches, err := reader.Branches(context.Background(), repo.root, "main")
	if err != nil {
		t.Fatalf("branches: %v", err)
	}
	var topic *Branch
	for index := range branches {
		if branches[index].Name == "topic" {
			topic = &branches[index]
		}
	}
	if topic == nil {
		t.Fatal("topic is missing from the branch table")
	}
	if topic.MergedIntoTarget {
		t.Error("an unmerged branch is marked merged")
	}
	if topic.CheckedOutAt != "" {
		t.Errorf("topic is checked out at %q, want none", topic.CheckedOutAt)
	}
}

func TestMergedBranches(t *testing.T) {
	repo := newRepository(t)
	repo.git("branch", "old")
	reader := gitOrSkip(t)
	merged, err := reader.MergedBranches(context.Background(), repo.root, "main")
	if err != nil {
		t.Fatalf("merged: %v", err)
	}
	if !equalStrings(merged, []string{"main", "old"}) {
		t.Errorf("merged = %v", merged)
	}
}
