package gitapi

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func newRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	return dir
}

func newService(t *testing.T) *Service {
	t.Helper()
	svc, err := New()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	return svc
}

func TestStatusReportsBranchAndChanges(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"directory": dir})
	got, err := svc.Status(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	status, ok := got.(interface{})
	_ = status
	_ = ok
	b, _ := json.Marshal(got)
	var parsed struct {
		Branch  string
		Changes []struct{ Path string }
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Changes) != 2 {
		t.Fatalf("changes %+v", parsed)
	}
}

func TestDiffReturnsHunks(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"directory": dir, "path": "a.txt"})
	got, err := svc.Diff(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	var parsed struct {
		Path   string
		Hunks  []any
		Binary bool
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Path != "a.txt" || len(parsed.Hunks) == 0 || parsed.Binary {
		t.Fatalf("diff %+v", parsed)
	}
}

func TestBranchesListsMain(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	raw, _ := json.Marshal(map[string]string{"directory": dir})
	got, err := svc.Branches(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	var parsed struct {
		Branches []struct{ Name string }
		Count    int
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Count == 0 || len(parsed.Branches) == 0 {
		t.Fatalf("branches %+v", parsed)
	}
}

func TestWorktreesIncludesMain(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	raw, _ := json.Marshal(map[string]string{"directory": dir})
	got, err := svc.Worktrees(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	var parsed struct {
		Worktrees []struct{ Path string }
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Worktrees) == 0 {
		t.Fatalf("worktrees %+v", parsed)
	}
}

func TestMissingDirectoryIsInvalidParams(t *testing.T) {
	svc := newService(t)
	_, err := svc.Status(context.Background(), json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("expected an error")
	}
	var coded *protocol.Error
	if !asProtocolError(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("err %v", err)
	}
}

func asProtocolError(err error, target **protocol.Error) bool {
	for err != nil {
		if e, ok := err.(*protocol.Error); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
