package gitwrite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// bareRemote is a server-side repository with no worktree: the smallest remote
// that can answer a push.
func bareRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// Name HEAD main: the runner's older git still defaults to master there,
	// and a clone of a bare repo whose HEAD names no branch gets an unborn
	// checkout instead of the commits below.
	gitIn(t, dir, "init", "--bare", "-q", "-b", "main")
	return dir
}

// cloneRepo is a fresh clone with an identity, ready to commit.
func cloneRepo(t *testing.T, remote string) *testRepo {
	t.Helper()
	parent := t.TempDir()
	root := filepath.Join(parent, "work")
	gitIn(t, parent, "clone", "-q", remote, root)
	repo := (&testRepo{t: t, root: root}).withIdentity()
	repo.git("checkout", "-B", "main")
	return repo
}

// pushedRepo has one commit on main and main tracking origin/main.
func pushedRepo(t *testing.T, writer *Writer) (*testRepo, string) {
	t.Helper()
	remote := bareRemote(t)
	repo := cloneRepo(t, remote)
	repo.write("keep.txt", "one\ntwo\nthree\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "first")
	if _, err := writer.Push(context.Background(), repo.root, PushOptions{
		Remote: "origin", Branch: "main", SetUpstream: true,
	}); err != nil {
		t.Fatalf("push: %v", err)
	}
	return repo, remote
}

func TestPushSetsUpstream(t *testing.T) {
	writer := newWriter(t)
	repo, remote := pushedRepo(t, writer)
	head := repo.gitOut("rev-parse", "HEAD")
	if got := gitIn(t, remote, "rev-parse", "refs/heads/main"); got != head {
		t.Errorf("remote main = %s, want %s", got, head)
	}
	if got := repo.gitOut("rev-parse", "--abbrev-ref", "main@{upstream}"); got != "origin/main" {
		t.Errorf("upstream = %q", got)
	}
}

func TestPushRejectsNonFastForward(t *testing.T) {
	writer := newWriter(t)
	ctx := context.Background()
	repo, remote := pushedRepo(t, writer)
	other := cloneRepo(t, remote)
	other.write("other.txt", "other\n")
	other.git("add", "-A")
	other.git("commit", "-m", "other work")
	other.git("push", "origin", "main")

	repo.write("mine.txt", "mine\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "my work")
	if _, err := writer.Push(ctx, repo.root, PushOptions{Remote: "origin", Branch: "main"}); !errors.Is(err, ErrNonFastForward) {
		t.Fatalf("err = %v, want ErrNonFastForward", err)
	}
	if err := writer.FetchAll(ctx, repo.root); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if _, err := writer.Push(ctx, repo.root, PushOptions{
		Remote: "origin", Branch: "main", ForceWithLease: true,
	}); err != nil {
		t.Fatalf("force-with-lease: %v", err)
	}
	if got := gitIn(t, remote, "rev-parse", "refs/heads/main"); got != repo.gitOut("rev-parse", "HEAD") {
		t.Errorf("remote main = %s", got)
	}
}

func TestPushWithoutUpstream(t *testing.T) {
	repo := newRepo(t)
	if _, err := newWriter(t).Push(context.Background(), repo.root, PushOptions{}); !errors.Is(err, ErrNoUpstream) {
		t.Errorf("err = %v, want ErrNoUpstream", err)
	}
}

func TestPullRebasesOntoRemote(t *testing.T) {
	writer := newWriter(t)
	ctx := context.Background()
	repo, remote := pushedRepo(t, writer)
	other := cloneRepo(t, remote)
	other.write("other.txt", "other\n")
	other.git("add", "-A")
	other.git("commit", "-m", "other work")
	other.git("push", "origin", "main")
	remoteTip := other.gitOut("rev-parse", "HEAD")

	repo.write("mine.txt", "mine\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "my work")
	result, err := writer.Pull(ctx, repo.root, PullOptions{Remote: "origin", Branch: "main", Rebase: true})
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if result.Action != ActionPull {
		t.Errorf("action = %s", result.Action)
	}
	if got := repo.gitOut("log", "-2", "--format=%s"); got != "my work\nother work" {
		t.Errorf("log = %q", got)
	}
	if got := repo.gitOut("rev-parse", "HEAD^"); got != remoteTip {
		t.Errorf("HEAD^ = %s, want %s", got, remoteTip)
	}
}

func TestPullRefusesDirtyWorktreeUnlessAutostash(t *testing.T) {
	writer := newWriter(t)
	ctx := context.Background()
	repo, _ := pushedRepo(t, writer)
	repo.write("keep.txt", "one\nTWO\nthree\n")
	if _, err := writer.Pull(ctx, repo.root, PullOptions{Remote: "origin", Branch: "main"}); !errors.Is(err, ErrDirtyWorktree) {
		t.Fatalf("err = %v, want ErrDirtyWorktree", err)
	}
	if _, err := writer.Pull(ctx, repo.root, PullOptions{
		Remote: "origin", Branch: "main", Autostash: true,
	}); err != nil {
		t.Fatalf("pull with autostash: %v", err)
	}
	if got := repo.read("keep.txt"); got != "one\nTWO\nthree\n" {
		t.Errorf("contents = %q", got)
	}
}

func TestPullWithoutUpstream(t *testing.T) {
	repo := newRepo(t)
	repo.git("remote", "add", "origin", bareRemote(t))
	_, err := newWriter(t).Pull(context.Background(), repo.root, PullOptions{})
	if !errors.Is(err, ErrNoUpstream) {
		t.Errorf("err = %v, want ErrNoUpstream", err)
	}
}

func TestPushArgsForceIsLeaseOnly(t *testing.T) {
	args, err := pushArgs(PushOptions{
		Remote: "origin", Branch: "main", SetUpstream: true, ForceWithLease: true, Tags: true,
	})
	if err != nil {
		t.Fatalf("args: %v", err)
	}
	want := "push --set-upstream --force-with-lease --tags origin main"
	if joined := strings.Join(args, " "); joined != want {
		t.Errorf("args = %q, want %q", joined, want)
	}
	for _, arg := range args {
		if arg == "--force" {
			t.Fatalf("args contain a bare --force: %v", args)
		}
	}
	if _, err := pushArgs(PushOptions{Branch: "main"}); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("branch without remote err = %v", err)
	}
	if _, err := pushArgs(PushOptions{Remote: "-origin"}); !errors.Is(err, ErrInvalidOption) {
		t.Errorf("option-like remote err = %v", err)
	}
	pull, err := pullArgs(PullOptions{Remote: "origin", Branch: "main", Rebase: true, Autostash: true})
	if err != nil {
		t.Fatalf("pull args: %v", err)
	}
	if got := strings.Join(pull, " "); got != "pull --rebase --autostash origin main" {
		t.Errorf("pull args = %q", got)
	}
	defaultPull, err := pullArgs(PullOptions{})
	if err != nil || strings.Join(defaultPull, " ") != "pull --no-rebase" {
		t.Errorf("default pull args = %v, %v", defaultPull, err)
	}
}
