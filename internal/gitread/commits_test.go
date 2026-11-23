package gitread

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// revParse is one revision's full hash, so a test can ask about the commit it
// just made rather than about whatever HEAD happens to be. Nothing is peeled: an
// annotated tag resolves to its tag object, which is what the tag table reports.
func (r *repository) revParse(revision string) string {
	r.t.Helper()
	reader := gitOrSkip(r.t)
	output, err := reader.Runner.Query(context.Background(), r.root, gitx.TierQuick,
		"rev-parse", "--verify", revision)
	if err != nil || output.Status != 0 {
		r.t.Fatalf("rev-parse %s: %v %s", revision, err, output.FailureText())
	}
	return strings.TrimSpace(output.Stdout)
}

// rootCommit is the repository's first commit, the one that has no parent to
// diff against.
func (r *repository) rootCommit() string {
	r.t.Helper()
	reader := gitOrSkip(r.t)
	output, err := reader.Runner.Query(context.Background(), r.root, gitx.TierQuick,
		"rev-list", "--max-parents=0", "HEAD")
	if err != nil || output.Status != 0 || strings.TrimSpace(output.Stdout) == "" {
		r.t.Fatalf("root commit: %v %s", err, output.FailureText())
	}
	return strings.Fields(output.Stdout)[0]
}

func TestParseCommitFiles(t *testing.T) {
	// A rename is three chunks after the status: the source, then the destination.
	text := fields(
		"M", "README.md",
		"A", "added.txt",
		"D", "deleted.txt",
		"R100", "moved.txt", "renamed.txt",
		"X", "from-a-newer-git.txt",
		"A", "after.txt",
	) + "\x00"

	files := ParseCommitFiles(text)
	want := []CommitFile{
		{Path: "README.md", Status: Modified},
		{Path: "added.txt", Status: Added},
		{Path: "deleted.txt", Status: Deleted},
		{Path: "renamed.txt", OriginalPath: "moved.txt", Status: Renamed},
		{Path: "after.txt", Status: Added},
	}
	if len(files) != len(want) {
		t.Fatalf("files = %v, want %d entries", files, len(want))
	}
	for index := range want {
		if files[index].Path != want[index].Path ||
			files[index].OriginalPath != want[index].OriginalPath ||
			files[index].Status != want[index].Status {
			t.Errorf("file %d = %+v, want %+v", index, files[index], want[index])
		}
	}
}

func TestCommitFilesListsEveryChange(t *testing.T) {
	repo := newRepository(t)
	repo.write("README.md", "one\nTWO\nthree\n")
	repo.write("added.txt", "alpha\nbeta\n")
	repo.git("add", "README.md", "added.txt")
	repo.git("rm", "-q", "deleted.txt")
	repo.git("mv", "moved.txt", "renamed.txt")
	// A NUL in the first bytes is git's own test for binary, and the file is then
	// counted in no columns at all.
	repo.write("blob.bin", string([]byte{'b', 'i', 'n', 0, 1, 2}))
	repo.git("add", "blob.bin")
	repo.git("commit", "-q", "-m", "second")

	reader := gitOrSkip(t)
	files, err := reader.CommitFiles(context.Background(), repo.root, repo.revParse("HEAD"))
	if err != nil {
		t.Fatalf("commit files: %v", err)
	}
	byPath := make(map[string]CommitFile, len(files))
	for _, file := range files {
		byPath[file.Path] = file
	}
	if len(files) != 5 {
		t.Errorf("files = %d, want 5: %v", len(files), files)
	}
	tests := []struct {
		path     string
		kind     ChangeKind
		original string
		added    *int
		removed  *int
		binary   bool
	}{
		{"README.md", Modified, "", intp(1), intp(1), false},
		{"added.txt", Added, "", intp(2), intp(0), false},
		{"deleted.txt", Deleted, "", intp(0), intp(1), false},
		{"renamed.txt", Renamed, "moved.txt", intp(0), intp(0), false},
		{"blob.bin", Added, "", nil, nil, true},
	}
	for _, tc := range tests {
		file, ok := byPath[tc.path]
		if !ok {
			t.Errorf("no entry for %q", tc.path)
			continue
		}
		if file.Status != tc.kind || file.OriginalPath != tc.original {
			t.Errorf("%q = %v from %q, want %v from %q",
				tc.path, file.Status, file.OriginalPath, tc.kind, tc.original)
		}
		if !sameInt(file.Added, tc.added) || !sameInt(file.Removed, tc.removed) {
			t.Errorf("%q counts = %v/%v, want %v/%v", tc.path,
				deref(file.Added), deref(file.Removed), deref(tc.added), deref(tc.removed))
		}
		if file.Binary != tc.binary {
			t.Errorf("%q binary = %v, want %v", tc.path, file.Binary, tc.binary)
		}
	}
}

func TestCommitFilesOfARootCommit(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	files, err := reader.CommitFiles(context.Background(), repo.root, repo.rootCommit())
	if err != nil {
		t.Fatalf("commit files: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("files = %v, want the three the first commit added", files)
	}
	for _, file := range files {
		if file.Status != Added {
			t.Errorf("%q status = %v, want added", file.Path, file.Status)
		}
	}
	if readme := files[0]; readme.Path == "README.md" && !sameInt(readme.Added, intp(3)) {
		t.Errorf("README.md added = %v, want 3", deref(readme.Added))
	}
}

func TestCommitFilesOfAMerge(t *testing.T) {
	repo := newRepository(t)
	repo.git("checkout", "-q", "-b", "side")
	repo.write("side.txt", "side\n")
	repo.git("add", "side.txt")
	repo.git("commit", "-q", "-m", "side work")
	repo.git("checkout", "-q", "main")
	repo.write("main-only.txt", "main\n")
	repo.git("add", "main-only.txt")
	repo.git("commit", "-q", "-m", "main work")
	repo.git("merge", "-q", "--no-ff", "side", "-m", "merge side")

	reader := gitOrSkip(t)
	files, err := reader.CommitFiles(context.Background(), repo.root, repo.revParse("HEAD"))
	if err != nil {
		t.Fatalf("commit files: %v", err)
	}
	// Against the first parent the merge brought in one file; git prints no file
	// list for a merge otherwise.
	if len(files) != 1 || files[0].Path != "side.txt" || files[0].Status != Added {
		t.Fatalf("files = %+v, want just side.txt", files)
	}
}

func TestCommitFilesUnknownCommit(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	// A hash a rewritten history no longer has: the log row is stale, and the
	// caller is told so rather than handed an empty file list.
	_, err := reader.CommitFiles(context.Background(), repo.root,
		"0123456789abcdef0123456789abcdef01234567")
	if !errors.Is(err, ErrNoCommit) {
		t.Errorf("err = %v, want ErrNoCommit", err)
	}
}

func TestCommitPatchOfACommit(t *testing.T) {
	repo := newRepository(t)
	repo.write("README.md", "one\nTWO\nthree\nfour\n")
	repo.git("commit", "-q", "-am", "second")

	reader := gitOrSkip(t)
	patch, err := reader.CommitPatch(context.Background(), repo.root, repo.revParse("HEAD"), "README.md")
	if err != nil {
		t.Fatalf("commit patch: %v", err)
	}
	if patch.Path != "README.md" {
		t.Errorf("path = %q", patch.Path)
	}
	if patch.AddedLines() != 2 || patch.RemovedLines() != 1 {
		t.Errorf("counts = %d/%d, want 2/1", patch.AddedLines(), patch.RemovedLines())
	}
	if patch.Truncated {
		t.Error("a small patch is marked truncated")
	}
}

func TestCommitPatchOfARootCommit(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	patch, err := reader.CommitPatch(context.Background(), repo.root, repo.rootCommit(), "README.md")
	if err != nil {
		t.Fatalf("commit patch: %v", err)
	}
	// A root commit has no parent, so the whole file is the change.
	if patch.AddedLines() != 3 || patch.RemovedLines() != 0 {
		t.Errorf("counts = %d/%d, want 3/0", patch.AddedLines(), patch.RemovedLines())
	}
	for _, hunk := range patch.Hunks {
		for _, line := range hunk.Lines {
			if line.OldNumber != nil {
				t.Errorf("a new file has no old side: %q", line.Text)
			}
		}
	}
}
