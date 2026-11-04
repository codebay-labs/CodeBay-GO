package gitread

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBranchNameFromHead(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		want     string
		ok       bool
	}{
		{name: "symbolic ref", contents: "ref: refs/heads/main\n", want: "main", ok: true},
		{name: "nested branch", contents: "ref: refs/heads/feat/login\n", want: "feat/login", ok: true},
		{name: "detached", contents: "6addb9b7c753aa12cdc6c0f22d7c7fe4b43ec8eb\n", want: "6addb9b", ok: true},
		{name: "short sha", contents: "6addb9b\n", want: "6addb9b", ok: true},
		{name: "empty", contents: "\n"},
		{name: "bare ref", contents: "ref:"},
		{name: "remote ref kept whole", contents: "ref: refs/remotes/origin/main\n",
			want: "refs/remotes/origin/main", ok: true},
		{name: "tag ref kept whole", contents: "ref: refs/tags/v1\n", want: "refs/tags/v1", ok: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := BranchNameFromHead(tc.contents)
			if ok != tc.ok || got != tc.want {
				t.Errorf("branch = %q ok = %v, want %q and %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCurrentBranch(t *testing.T) {
	root := t.TempDir()
	gitDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(gitDir, "HEAD")

	if err := os.WriteFile(head, []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if branch, ok := CurrentBranch(root); !ok || branch != "main" {
		t.Errorf("branch = %q ok = %v", branch, ok)
	}
	// Detached: the file holds the SHA itself.
	if err := os.WriteFile(head, []byte("6addb9b7c753aa12cd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if branch, ok := CurrentBranch(root); !ok || branch != "6addb9b" {
		t.Errorf("detached = %q ok = %v", branch, ok)
	}
}

func TestCurrentBranchFollowsGitdirIndirection(t *testing.T) {
	// A linked worktree's .git is a file: "gitdir: <path>" at the real directory,
	// absolute or resolved against the directory holding .git.
	tests := []struct {
		name    string
		pointer func(realGit string) string
	}{
		{name: "absolute", pointer: func(realGit string) string { return "gitdir: " + realGit + "\n" }},
		{name: "relative", pointer: func(string) string { return "gitdir: ../worktrees/feature\n" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			realGit := filepath.Join(root, "worktrees", "feature")
			if err := os.MkdirAll(realGit, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(realGit, "HEAD"),
				[]byte("ref: refs/heads/feature/login\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			worktree := filepath.Join(root, "checkout")
			if err := os.MkdirAll(worktree, 0o755); err != nil {
				t.Fatal(err)
			}
			pointer := []byte(tc.pointer(realGit))
			if err := os.WriteFile(filepath.Join(worktree, ".git"), pointer, 0o644); err != nil {
				t.Fatal(err)
			}
			if branch, ok := CurrentBranch(worktree); !ok || branch != "feature/login" {
				t.Errorf("branch = %q ok = %v", branch, ok)
			}
		})
	}
}

func TestCurrentBranchOutsideARepository(t *testing.T) {
	if branch, ok := CurrentBranch(t.TempDir()); ok {
		t.Errorf("branch = %q in a plain directory", branch)
	}
}

func TestIsRepositoryRoot(t *testing.T) {
	root := t.TempDir()
	if IsRepositoryRoot(root) {
		t.Error("a plain directory reported as a repository root")
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !IsRepositoryRoot(root) {
		t.Error("a directory with .git is not reported as a repository root")
	}
}
