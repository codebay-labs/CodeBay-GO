package gitwrite

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

// These tests run real git in a throwaway repository: a write is only correct if
// git itself agrees, and a stub would only agree with the stub.

func newWriter(t *testing.T) *Writer {
	t.Helper()
	writer, err := New()
	if err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	return writer
}

// isolatedWriter sees no user config, so a missing identity can be tested.
func isolatedWriter(t *testing.T) *Writer {
	t.Helper()
	writer := newWriter(t)
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		switch key, _, _ := strings.Cut(entry, "="); key {
		case "HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_AUTHOR_NAME",
			"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL":
		default:
			env = append(env, entry)
		}
	}
	writer.Runner.Env = append(env,
		"HOME="+t.TempDir(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull)
	return writer
}

// testRepo is one throwaway repository.
type testRepo struct {
	t    *testing.T
	root string
}

// newRepo has one commit on main, with a file in each area that writes touch.
func newRepo(t *testing.T) *testRepo {
	t.Helper()
	repo := newEmptyRepo(t).withIdentity()
	repo.write("keep.txt", "one\ntwo\nthree\n")
	repo.write("renamed.txt", "move me\n")
	repo.write("deleted.txt", "gone soon\n")
	repo.git("add", "-A")
	repo.git("commit", "-m", "first")
	return repo
}

// newEmptyRepo is initialised and nothing else: no commit, no identity.
func newEmptyRepo(t *testing.T) *testRepo {
	t.Helper()
	newWriter(t)
	repo := &testRepo{t: t, root: t.TempDir()}
	repo.git("init", "-b", "main")
	return repo
}

// withIdentity gives a repository the identity a commit needs.
func (r *testRepo) withIdentity() *testRepo {
	r.t.Helper()
	r.git("config", "user.email", "tests@example.com")
	r.git("config", "user.name", "CodeBay Tests")
	return r
}

// git is an invocation the fixture expects to succeed.
func (r *testRepo) git(args ...string) {
	r.t.Helper()
	if out, err := r.gitErr(args...); err != nil {
		r.t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

// gitErr is for the invocations whose failure is the point.
func (r *testRepo) gitErr(args ...string) (string, error) {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.root}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *testRepo) gitOut(args ...string) string {
	r.t.Helper()
	out, err := r.gitErr(args...)
	if err != nil {
		r.t.Fatalf("git %v: %v (%s)", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (r *testRepo) write(name, contents string) {
	r.t.Helper()
	path := filepath.Join(r.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) read(name string) string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.root, name))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

func (r *testRepo) exists(name string) bool {
	_, err := os.Stat(filepath.Join(r.root, name))
	return err == nil
}

func (r *testRepo) status() gitread.Status {
	r.t.Helper()
	status, err := newWriter(r.t).Reader().ReadStatus(context.Background(), r.root)
	if err != nil {
		r.t.Fatalf("read status: %v", err)
	}
	return status
}

func (r *testRepo) find(path string, area gitread.Area) *gitread.FileChange {
	r.t.Helper()
	status := r.status()
	for index := range status.Changes {
		if status.Changes[index].Path == path && status.Changes[index].Area == area {
			return &status.Changes[index]
		}
	}
	return nil
}

func (r *testRepo) areas(path string) []gitread.Area {
	r.t.Helper()
	var areas []gitread.Area
	for _, change := range r.status().Changes {
		if change.Path == path {
			areas = append(areas, change.Area)
		}
	}
	return areas
}

// withFolder is several repositories beside each other, which is what a group is
// made of.
func withFolder(t *testing.T, names ...string) (string, []string) {
	t.Helper()
	folder := t.TempDir()
	roots := make([]string, 0, len(names))
	for _, name := range names {
		root := filepath.Join(folder, name)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		repo := &testRepo{t: t, root: root}
		repo.git("init", "-b", "main")
		repo.write("README.md", "one\n")
		repo.withIdentity()
		repo.git("add", "-A")
		repo.git("commit", "-m", "first")
		roots = append(roots, root)
	}
	return folder, roots
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v (%s)", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func branchExistsIn(t *testing.T, root, branch string) bool {
	t.Helper()
	cmd := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return cmd.Run() == nil
}

// apply applies a token, failing the test on error.
func apply(t *testing.T, writer *Writer, plan Plan) Result {
	t.Helper()
	result, err := writer.Apply(context.Background(), plan.Token)
	if err != nil {
		t.Fatalf("apply %s: %v", plan.Action, err)
	}
	return result
}

// asError is errors.As for a *Error, which keeps the import lists short.
func asError(err error, target **Error) bool { return errors.As(err, target) }
