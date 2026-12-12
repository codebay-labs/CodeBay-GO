package gitwrite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitx"
)

// TestConcurrentWritesSerialise is the reason the gate exists: two writes on one
// index race for index.lock, and the loser fails with a message no caller can act
// on.
func TestConcurrentWritesSerialise(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	const writers = 8
	for index := range writers {
		repo.write(fmt.Sprintf("file-%d.txt", index), "one\n")
	}

	var (
		wait sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for index := range writers {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			if err := writer.Stage(context.Background(), repo.root,
				[]string{fmt.Sprintf("file-%d.txt", index)}); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(index)
	}
	wait.Wait()
	if len(errs) > 0 {
		t.Fatalf("concurrent stages failed: %v", errs)
	}
	// Every write landed: serialisation is not "no errors", it is "no lost writes".
	for index := range writers {
		if repo.find(fmt.Sprintf("file-%d.txt", index), gitread.Staged) == nil {
			t.Errorf("file-%d.txt is not staged", index)
		}
	}
}

func TestConcurrentCommitAndStageDoNotLoseFiles(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	repo.write("staged.txt", "committed\n")
	if err := writer.Stage(context.Background(), repo.root, []string{"staged.txt"}); err != nil {
		t.Fatal(err)
	}
	repo.write("later.txt", "later\n")

	var wait sync.WaitGroup
	wait.Add(2)
	commitErr := make(chan error, 1)
	go func() {
		defer wait.Done()
		_, err := writer.Commit(context.Background(), repo.root, "one file")
		commitErr <- err
	}()
	go func() {
		defer wait.Done()
		_ = writer.Stage(context.Background(), repo.root, []string{"later.txt"})
	}()
	wait.Wait()
	if err := <-commitErr; err != nil {
		t.Fatalf("commit: %v", err)
	}
	// Whichever order they ran in: the edit is still on disk, the committed file
	// is in history rather than still staged, and the newest commit is this one.
	if contents := repo.read("later.txt"); contents != "later\n" {
		t.Errorf("later.txt = %q", contents)
	}
	if repo.find("staged.txt", gitread.Staged) != nil {
		t.Error("the committed file is still staged")
	}
	if subject := repo.gitOut("log", "-1", "--format=%s"); subject != "one file" {
		t.Errorf("newest commit is %q", subject)
	}
}

func TestWriteRefusesANonRepository(t *testing.T) {
	writer := newWriter(t)
	plain := t.TempDir()
	if err := writer.Stage(context.Background(), plain, []string{"a.txt"}); !errors.Is(err, gitread.ErrNotARepository) {
		t.Errorf("err = %v, want ErrNotARepository", err)
	}
	if _, err := writer.Commit(context.Background(), plain, "message"); !errors.Is(err, gitread.ErrNotARepository) {
		t.Errorf("err = %v, want ErrNotARepository", err)
	}
	if err := writer.Stage(context.Background(), "", []string{"a.txt"}); !errors.Is(err, ErrNoDirectory) {
		t.Errorf("err = %v, want ErrNoDirectory", err)
	}
}

func TestWritesWorkFromASubdirectory(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	sub := repo.root + "/nested"
	repo.write("nested/inner.txt", "one\n")

	// The caller's directory may be a project inside a monorepo; paths are
	// repository-root-relative, so the write joins them against the root.
	if err := writer.Stage(context.Background(), sub, []string{"nested/inner.txt"}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if repo.find("nested/inner.txt", gitread.Staged) == nil {
		t.Error("the file from the subdirectory was not staged")
	}
}

func TestWriteTimedOutIsReported(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	writer.Timeout = time.Nanosecond
	// A one-nanosecond budget is what a caller's own deadline looks like from
	// here, and it must not read as git refusing.
	if err := writer.Stage(context.Background(), repo.root, []string{"keep.txt"}); !errors.Is(err, gitx.ErrTimeout) {
		t.Errorf("err = %v, want gitx.ErrTimeout", err)
	}
}

func TestWriteErrorKeepsGitStderr(t *testing.T) {
	writer := newWriter(t)
	repo := newRepo(t)
	// A path git cannot match is the cheapest real refusal to read.
	err := writer.Stage(context.Background(), repo.root, []string{"no-such-file.txt"})
	var refusal *Error
	if !asError(err, &refusal) {
		t.Fatalf("err = %v, want *Error", err)
	}
	if !strings.Contains(strings.ToLower(refusal.Text()), "did not match") {
		t.Errorf("refusal = %q", refusal.Text())
	}
	if refusal.Status == 0 || refusal.Command != "add" {
		t.Errorf("refusal = %+v", refusal)
	}
}

func TestCommandNameSkipsGlobalOptions(t *testing.T) {
	cases := map[string][]string{
		"add":     {"--literal-pathspecs", "add", "--", "a.txt"},
		"commit":  {"commit", "-m", "message", "--"},
		"var":     {"-c", "user.useConfigOnly=true", "var", "GIT_AUTHOR_IDENT"},
		"restore": {"restore", "--source=HEAD", "--", "a.txt"},
		"git":     {},
	}
	for want, args := range cases {
		if got := commandName(args); got != want {
			t.Errorf("commandName(%v) = %q, want %q", args, got, want)
		}
	}
}

func TestCleanPaths(t *testing.T) {
	good, err := cleanPaths([]string{"a.txt", "dir/b.txt", "a.txt", "./c.txt"})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(good) != 3 || good[2] != "c.txt" {
		t.Errorf("paths = %v, want duplicates dropped and ./ removed", good)
	}
	for _, path := range []string{"", "  ", "/etc/passwd", "../escape", "dir/../../escape", "~/secrets"} {
		if _, err := cleanPaths([]string{path}); err == nil {
			t.Errorf("cleanPaths accepted %q", path)
		}
	}
}

func TestGateKeysSortSoGroupsCannotDeadlock(t *testing.T) {
	var table gateTable
	release, err := table.hold(context.Background(), "b", "a", "b")
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
	// The second holder wants the pair in the other order: with keys taken in
	// submission order this would deadlock.
	done := make(chan struct{})
	go func() {
		defer close(done)
		inner, err := table.hold(context.Background(), "a", "b")
		if err == nil {
			inner()
		}
	}()
	select {
	case <-done:
		t.Error("the second holder ran while the first held both gates")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the second holder never got the gates")
	}
}

func TestGateHonoursCancellation(t *testing.T) {
	var table gateTable
	release, err := table.hold(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := table.hold(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a deadline", err)
	}
}

// TestRepositoryDoesNotRewriteRemotePathViaLocalSymlink guards against macOS
// rewriting non-existent remote Linux paths under /home/... into
// /System/Volumes/Data/home/... via ancestor symlink traversal.
func TestRepositoryDoesNotRewriteRemotePathViaLocalSymlink(t *testing.T) {
	const remoteRoot = "/home/nonexistent-codebay-remote-user/workspace/repo"
	var seenDirs []string
	writer := &Writer{
		Runner: gitx.Runner{
			Remote: func(ctx context.Context, opts gitx.Options) (gitx.Output, error) {
				seenDirs = append(seenDirs, opts.Dir)
				if len(opts.Args) > 0 && opts.Args[0] == "rev-parse" {
					return gitx.Output{Status: 0, Stdout: remoteRoot + "\n.git\n"}, nil
				}
				return gitx.Output{Status: 0}, nil
			},
		},
	}
	if err := writer.Stage(context.Background(), remoteRoot, []string{"file.txt"}); err != nil {
		t.Fatalf("remote stage failed: %v", err)
	}
	if len(seenDirs) < 2 {
		t.Fatalf("expected rev-parse + add calls, got %v", seenDirs)
	}
	for i, dir := range seenDirs {
		if dir != remoteRoot {
			t.Fatalf("call %d dir = %q, want %q (rewritten by local symlink?)", i, dir, remoteRoot)
		}
	}
}
