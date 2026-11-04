package gitread

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// These run real git in a throwaway repository, so the parsers are checked against
// the output that produced them rather than against a guess.

func gitOrSkip(t *testing.T) *Reader {
	t.Helper()
	reader, err := New()
	if err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	return reader
}

type repository struct {
	t    *testing.T
	root string
}

// newRepository initialises a repository with one commit on main.
func newRepository(t *testing.T) *repository {
	t.Helper()
	reader := gitOrSkip(t)
	root := t.TempDir()
	repo := &repository{t: t, root: root}
	repo.write("README.md", "one\ntwo\nthree\n")
	repo.write("moved.txt", "move me\n")
	repo.write("deleted.txt", "gone soon\n")
	repo.git("init", "-b", "main")
	repo.git("config", "user.email", "tests@example.com")
	repo.git("config", "user.name", "CodeBay Tests")
	repo.git("add", "-A")
	repo.git("commit", "-m", "first")
	_ = reader
	return repo
}

func (r *repository) git(args ...string) {
	r.t.Helper()
	reader := gitOrSkip(r.t)
	if _, err := reader.Runner.Query(context.Background(), r.root, gitx.TierRead, args...); err != nil {
		// A non-zero exit is an answer for some of these; only a spawn failure
		// would matter, and Query reports that as an error too.
		r.t.Logf("git %v: %v", args, err)
	}
}

func (r *repository) write(name, contents string) {
	r.t.Helper()
	path := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// arrangeChanges puts one change of each kind in the working tree.
func (r *repository) arrangeChanges() {
	r.write("README.md", "one\nTWO\nthree\nfour\n")
	r.write("staged.txt", "alpha\nbeta\n")
	r.git("add", "staged.txt")
	r.write("untracked.txt", "scratch one\nscratch two\nscratch three\n")
	r.git("mv", "moved.txt", "renamed.txt")
	r.git("rm", "-q", "deleted.txt")
}

func (r *repository) status() Status {
	r.t.Helper()
	reader := gitOrSkip(r.t)
	status, err := reader.ReadStatus(context.Background(), r.root)
	if err != nil {
		r.t.Fatalf("read status: %v", err)
	}
	return status
}

func (r *repository) find(path string, area Area) *FileChange {
	r.t.Helper()
	for index, change := range r.status().Changes {
		if change.Path == path && change.Area == area {
			return &r.status().Changes[index]
		}
	}
	return nil
}

func TestReadStatusReadsEveryArea(t *testing.T) {
	repo := newRepository(t)
	repo.arrangeChanges()
	status := repo.status()

	if status.Branch != "main" {
		t.Errorf("branch = %q, want main", status.Branch)
	}
	tests := []struct {
		path    string
		area    Area
		kind    ChangeKind
		added   *int
		removed *int
	}{
		{"README.md", Unstaged, Modified, intp(2), intp(1)},
		{"staged.txt", Staged, Added, intp(2), intp(0)},
		{"deleted.txt", Staged, Deleted, intp(0), intp(1)},
		{"renamed.txt", Staged, Renamed, intp(0), intp(0)},
		{"untracked.txt", UntrackedArea, Untracked, intp(3), intp(0)},
	}
	for _, tc := range tests {
		change := repo.find(tc.path, tc.area)
		if change == nil {
			t.Errorf("no %v row for %q", tc.area, tc.path)
			continue
		}
		if change.Kind != tc.kind {
			t.Errorf("%q kind = %v, want %v", tc.path, change.Kind, tc.kind)
		}
		if !sameInt(change.Added, tc.added) || !sameInt(change.Removed, tc.removed) {
			t.Errorf("%q counts = %v/%v, want %v/%v", tc.path,
				change.Added, change.Removed, tc.added, tc.removed)
		}
	}
	if rename := repo.find("renamed.txt", Staged); rename != nil && rename.OriginalPath != "moved.txt" {
		t.Errorf("rename source = %q", rename.OriginalPath)
	}
	if conflicted := changesIn(status.Changes, Conflicted); len(conflicted) != 0 {
		t.Errorf("conflicted = %v", conflicted)
	}
}

func TestReadStatusRowsAreSortedByAreaThenPath(t *testing.T) {
	repo := newRepository(t)
	repo.arrangeChanges()
	status := repo.status()
	for index := 1; index < len(status.Changes); index++ {
		previous, current := status.Changes[index-1], status.Changes[index]
		if previous.Area > current.Area {
			t.Errorf("row %d area %v follows %v", index, current.Area, previous.Area)
		}
		if previous.Area == current.Area && previous.Path > current.Path {
			t.Errorf("row %d path %q follows %q", index, current.Path, previous.Path)
		}
	}
}

func TestReadStatusPartiallyStagedFile(t *testing.T) {
	repo := newRepository(t)
	repo.write("README.md", "one\nTWO\nthree\n")
	repo.git("add", "README.md")
	repo.write("README.md", "one\nTWO\nthree\nFOUR\n")

	var rows []FileChange
	for _, change := range repo.status().Changes {
		if change.Path == "README.md" {
			rows = append(rows, change)
		}
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	staged, unstaged := rows[0], rows[1]
	if staged.Area != Staged || unstaged.Area != Unstaged {
		t.Fatalf("areas = %v/%v", staged.Area, unstaged.Area)
	}
	if staged.Added == nil || *staged.Added != 1 || staged.Removed == nil || *staged.Removed != 1 {
		t.Errorf("staged counts = %v/%v", deref(staged.Added), deref(staged.Removed))
	}
	// Measured against the index, not against HEAD.
	if unstaged.Added == nil || *unstaged.Added != 1 {
		t.Errorf("unstaged added = %v, want 1", deref(unstaged.Added))
	}
	if unstaged.Removed == nil || *unstaged.Removed != 0 {
		t.Errorf("unstaged removed = %v, want 0", deref(unstaged.Removed))
	}
}

func TestReadStatusCleanTree(t *testing.T) {
	repo := newRepository(t)
	status := repo.status()
	if len(status.Changes) != 0 {
		t.Errorf("changes = %v, want none", status.Changes)
	}
	if status.Branch != "main" {
		t.Errorf("branch = %q", status.Branch)
	}
}

func TestReadStatusOutsideARepository(t *testing.T) {
	reader := gitOrSkip(t)
	_, err := reader.ReadStatus(context.Background(), t.TempDir())
	if !errors.Is(err, ErrNotARepository) {
		t.Errorf("err = %v, want ErrNotARepository", err)
	}
}

func TestReadStatusFromASubdirectory(t *testing.T) {
	repo := newRepository(t)
	sub := filepath.Join(repo.root, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Untracked files both beside the subdirectory and above it: git prints both
	// paths relative to the root, so the count must join against the root too.
	repo.write("nested/inner.txt", "one\ntwo\n")
	repo.write("top-level.txt", "one\n")

	reader := gitOrSkip(t)
	status, err := reader.ReadStatus(context.Background(), sub)
	if err != nil {
		t.Fatalf("read status: %v", err)
	}
	// A monorepo subdirectory answers with the root, not with the directory asked
	// about.
	if resolvedPath(t, status.RepositoryRoot) != resolvedPath(t, repo.root) {
		t.Errorf("root = %q, want %q", status.RepositoryRoot, repo.root)
	}
	for _, path := range []string{"nested/inner.txt", "top-level.txt"} {
		change := findChange(status.Changes, path)
		if change == nil {
			t.Fatalf("no row for %q", path)
		}
		if change.Added == nil {
			t.Errorf("%q has no line count", path)
		}
	}
	if change := findChange(status.Changes, "nested/inner.txt"); change != nil &&
		change.Added != nil && *change.Added != 2 {
		t.Errorf("nested/inner.txt lines = %d, want 2", *change.Added)
	}
}

func TestReadStatusBinaryFile(t *testing.T) {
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
	if !change.Binary {
		t.Error("binary = false")
	}
	if change.Added != nil {
		t.Errorf("added = %v, want nil", *change.Added)
	}
}

func TestReadStatusAwkwardPaths(t *testing.T) {
	// NUL separation and core.quotePath=false are what keep these readable: a
	// newline-joined listing could not carry the tab, and the default quoting would
	// escape every non-ASCII character.
	tests := []struct {
		name     string
		path     string
		contents string
	}{
		{name: "spaces", path: "my docs/my notes.md", contents: "note\n"},
		{name: "unicode", path: "wéird näme.txt", contents: "note\n"},
		{name: "tab", path: "tab\there.txt", contents: "note\n"},
		{name: "quote", path: "quote" + string(rune(34)) + "here.txt", contents: "note" + string(rune(10))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepository(t)
			repo.write(tc.path, tc.contents)
			change := repo.find(tc.path, UntrackedArea)
			if change == nil {
				t.Fatalf("no row for %q", tc.path)
			}
			if change.Added == nil || *change.Added != 1 {
				t.Errorf("added = %v, want 1", deref(change.Added))
			}
			reader := gitOrSkip(t)
			patch, err := reader.FilePatch(context.Background(), repo.root, *change)
			if err != nil {
				t.Fatalf("patch: %v", err)
			}
			if patch.AddedLines() != 1 {
				t.Errorf("added lines = %d, want 1", patch.AddedLines())
			}
		})
	}
}

func TestRepositoryRootFromSubdirectory(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	sub := filepath.Join(repo.root, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := reader.RepositoryRoot(context.Background(), sub)
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	if resolved := resolvedPath(t, root); resolved != resolvedPath(t, repo.root) {
		t.Errorf("root = %q, want %q", resolved, resolvedPath(t, repo.root))
	}
}

func changesIn(changes []FileChange, area Area) []FileChange {
	var out []FileChange
	for _, change := range changes {
		if change.Area == area {
			out = append(out, change)
		}
	}
	return out
}

func findChange(changes []FileChange, path string) *FileChange {
	for index := range changes {
		if changes[index].Path == path {
			return &changes[index]
		}
	}
	return nil
}

func resolvedPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path
	}
	return resolved
}

func deref(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}
