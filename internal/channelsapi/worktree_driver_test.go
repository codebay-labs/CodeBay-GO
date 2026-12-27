package channelsapi

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitapi"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/gitwriteapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func runWorktreeTestGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

func newWorktreeDriverTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	runWorktreeTestGit(t, dir, "init", "-q", "-b", "main")
	runWorktreeTestGit(t, dir, "config", "user.email", "tests@example.com")
	runWorktreeTestGit(t, dir, "config", "user.name", "CodeBay Tests")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runWorktreeTestGit(t, dir, "add", "a.txt")
	runWorktreeTestGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func newWorktreeTestDriver(t *testing.T) *daemonDriver {
	t.Helper()
	readSvc, err := gitapi.New()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	writeSvc, err := gitwriteapi.New()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	svc := &Service{gitRead: readSvc, gitWrite: writeSvc}
	return newDaemonDriver(svc)
}

func TestDaemonDriverEnsureWorktreeRejectsBranchMismatch(t *testing.T) {
	repo := newWorktreeDriverTestRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	managed := filepath.Join(repo, gitwrite.ManagedWorktreeDir, "topic-x-dev")
	runWorktreeTestGit(t, repo, "worktree", "add", "-q", "-b", "linked-branch", linked, "main")
	runWorktreeTestGit(t, repo, "worktree", "add", "-q", "-b", "wrong-branch", managed, "main")
	driver := newWorktreeTestDriver(t)

	_, _, _, err := driver.EnsureWorktree(context.Background(), "", linked, "topic-x", "dev")
	if !errors.Is(err, gitwrite.ErrPathExists) {
		t.Fatalf("branch mismatch error = %v, want ErrPathExists", err)
	}
	table, err := driver.svc.gitRead.Worktrees(context.Background(), []byte(`{"directory":"`+linked+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(table.(map[string]any)["worktrees"].([]gitread.Worktree)); got != 3 {
		t.Fatalf("worktrees after mismatch = %d, want 3", got)
	}
}

func TestDaemonDriverEnsureWorktreeReusesFromLinkedRootAndEnforcesLimit(t *testing.T) {
	repo := newWorktreeDriverTestRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	runWorktreeTestGit(t, repo, "worktree", "add", "-q", "-b", "linked-branch", linked, "main")
	managed := filepath.Join(repo, gitwrite.ManagedWorktreeDir, "topic-x-dev")
	runWorktreeTestGit(t, repo, "worktree", "add", "-q", "-b", "cb/topic-x/dev", managed, "main")
	driver := newWorktreeTestDriver(t)

	root, wt, branch, err := driver.EnsureWorktree(context.Background(), "", linked, "topic-x", "dev")
	if err != nil {
		t.Fatalf("reuse: %v", err)
	}
	resolvedRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	resolvedManaged := filepath.Join(resolvedRepo, gitwrite.ManagedWorktreeDir, "topic-x-dev")
	if root != resolvedRepo || wt != resolvedManaged || branch != "cb/topic-x/dev" {
		t.Fatalf("reuse result = (%q, %q, %q)", root, wt, branch)
	}

	for _, entry := range []struct{ name, branch string }{
		{"topic-a-dev", "cb/topic-a/dev"},
		{"topic-b-dev", "cb/topic-b/dev"},
	} {
		runWorktreeTestGit(t, repo, "worktree", "add", "-q", "-b", entry.branch, filepath.Join(repo, gitwrite.ManagedWorktreeDir, entry.name), "main")
	}
	_, _, _, err = driver.EnsureWorktree(context.Background(), "", linked, "topic-new", "dev")
	var coded *protocol.Error
	if !errors.As(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("over-limit error = %v, want invalid_params", err)
	}
	target := filepath.Join(repo, gitwrite.ManagedWorktreeDir, "topic-new-dev")
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused target was created: %v", err)
	}
}
