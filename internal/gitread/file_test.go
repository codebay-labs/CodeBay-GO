package gitread

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestFileAtHEADReadsTheLastCommit is the baseline the editor draws its change
// bars against: the committed text, an empty answer for a file HEAD has never
// seen, and a refusal for a path outside the repository.
func TestFileAtHEADReadsTheLastCommit(t *testing.T) {
	reader := gitOrSkip(t)
	repo := newRepository(t)
	ctx := context.Background()
	nl := string([]byte{10})
	want := "one" + nl + "two" + nl + "three" + nl

	if err := os.WriteFile(filepath.Join(repo.root, "README.md"), []byte("one"+nl), 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := reader.FileAtHEAD(ctx, repo.root, filepath.Join(repo.root, "README.md"))
	if err != nil {
		t.Fatalf("FileAtHEAD: %v", err)
	}
	if text != want {
		t.Fatalf("HEAD text = %q, want %q", text, want)
	}

	// A file that only exists in the working tree has no committed text, and
	// that is an empty baseline rather than a failure.
	if err := os.WriteFile(filepath.Join(repo.root, "fresh.txt"), []byte("new"+nl), 0o644); err != nil {
		t.Fatal(err)
	}
	text, err = reader.FileAtHEAD(ctx, repo.root, filepath.Join(repo.root, "fresh.txt"))
	if err != nil || text != "" {
		t.Fatalf("an untracked file = %q, %v; want empty and no error", text, err)
	}

	// A file outside the repository has no git story to tell.
	outside := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(outside, []byte("x"+nl), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.FileAtHEAD(ctx, repo.root, outside); !errors.Is(err, ErrNotARepository) {
		t.Fatalf("outside the repository: err = %v, want ErrNotARepository", err)
	}
}
