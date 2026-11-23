package gitread

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// conflictedRepository leaves f.txt unresolved between main and side: the base
// has "1 2 3", ours changed the last line to MAIN and theirs to SIDE.
func conflictedRepository(t *testing.T) *repository {
	t.Helper()
	repo := newRepository(t)
	repo.write("f.txt", "1\n2\n3\n")
	repo.git("add", "f.txt")
	repo.git("commit", "-q", "-m", "base")
	repo.git("checkout", "-q", "-b", "side")
	repo.write("f.txt", "1\n2\nSIDE\n")
	repo.git("commit", "-q", "-am", "side")
	repo.git("checkout", "-q", "main")
	repo.write("f.txt", "1\n2\nMAIN\n")
	repo.git("commit", "-q", "-am", "main")
	// Exits non-zero on the conflict, which is the state this read is about.
	repo.git("merge", "side")
	return repo
}

func TestConflictVersionsOfAMerge(t *testing.T) {
	repo := conflictedRepository(t)
	reader := gitOrSkip(t)
	versions, err := reader.ConflictVersions(context.Background(), repo.root, "f.txt")
	if err != nil {
		t.Fatalf("conflict versions: %v", err)
	}
	if versions.Path != "f.txt" {
		t.Errorf("path = %q", versions.Path)
	}
	// Stage 1 is the ancestor, 2 ours, 3 theirs.
	if string(versions.Base) != "1\n2\n3\n" {
		t.Errorf("base = %q", versions.Base)
	}
	if string(versions.Ours) != "1\n2\nMAIN\n" {
		t.Errorf("ours = %q", versions.Ours)
	}
	if string(versions.Theirs) != "1\n2\nSIDE\n" {
		t.Errorf("theirs = %q", versions.Theirs)
	}
}

func TestConflictVersionsWithoutAConflict(t *testing.T) {
	repo := newRepository(t)
	reader := gitOrSkip(t)
	// A path with no unmerged stage is simply not conflicted; that is not a read
	// failure, and all three sides stay nil.
	versions, err := reader.ConflictVersions(context.Background(), repo.root, "README.md")
	if err != nil {
		t.Fatalf("conflict versions: %v", err)
	}
	if versions.Base != nil || versions.Ours != nil || versions.Theirs != nil {
		t.Errorf("sides = %q/%q/%q, want all nil", versions.Base, versions.Ours, versions.Theirs)
	}
}

func TestConflictVersionsOfAModifyDeleteConflict(t *testing.T) {
	// One side deleted the file, so that stage has no entry at all — a normal
	// shape of a conflict, and nil is how it reads.
	repo := newRepository(t)
	repo.git("checkout", "-q", "-b", "side")
	repo.write("deleted.txt", "side edit\n")
	repo.git("commit", "-q", "-am", "side edits the file")
	repo.git("checkout", "-q", "main")
	repo.git("rm", "-q", "deleted.txt")
	repo.git("commit", "-q", "-m", "main deletes the file")
	repo.git("merge", "side")

	reader := gitOrSkip(t)
	versions, err := reader.ConflictVersions(context.Background(), repo.root, "deleted.txt")
	if err != nil {
		t.Fatalf("conflict versions: %v", err)
	}
	if string(versions.Base) != "gone soon\n" {
		t.Errorf("base = %q", versions.Base)
	}
	if versions.Ours != nil {
		t.Errorf("ours = %q, want nil for the side that deleted the file", versions.Ours)
	}
	if string(versions.Theirs) != "side edit\n" {
		t.Errorf("theirs = %q", versions.Theirs)
	}
}

func TestConflictVersionsRefusesAHugeSide(t *testing.T) {
	repo := newRepository(t)
	// Both sides rewrite the first line of a file past DiffLimit, so each stage is
	// too large to hand over whole and the read is refused rather than truncated.
	padding := strings.Repeat("padding line\n", 200000)
	repo.write("big.txt", "x\n"+padding)
	repo.git("add", "big.txt")
	repo.git("commit", "-q", "-m", "big base")
	repo.git("checkout", "-q", "-b", "side")
	repo.write("big.txt", "SIDE\n"+padding)
	repo.git("commit", "-q", "-am", "side")
	repo.git("checkout", "-q", "main")
	repo.write("big.txt", "MAIN\n"+padding)
	repo.git("commit", "-q", "-am", "main")
	repo.git("merge", "side")

	reader := gitOrSkip(t)
	_, err := reader.ConflictVersions(context.Background(), repo.root, "big.txt")
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v, want ErrUnsupported", err)
	}
}
