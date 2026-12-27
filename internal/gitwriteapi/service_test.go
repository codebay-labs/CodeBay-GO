package gitwriteapi

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitwrite"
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
	// The repository carries its own identity: a CI runner has no global one, and
	// the writer's precheck correctly refuses to commit without it.
	run("config", "user.email", "tests@example.com")
	run("config", "user.name", "CodeBay Tests")
	writeFile(t, filepath.Join(dir, "a.txt"), "one\n")
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	return dir
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newService(t *testing.T) *Service {
	t.Helper()
	svc, err := New()
	if err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	return svc
}

func params(t *testing.T, body map[string]any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStageUnstageRoundTrip(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	writeFile(t, filepath.Join(dir, "a.txt"), "two\n")
	if _, err := svc.Stage(context.Background(), params(t, map[string]any{
		"directory": dir, "paths": []string{"a.txt"},
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Unstage(context.Background(), params(t, map[string]any{
		"directory": dir, "paths": []string{"a.txt"},
	})); err != nil {
		t.Fatal(err)
	}
}

func TestCommitStagedOnly(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	writeFile(t, filepath.Join(dir, "a.txt"), "two\n")
	if _, err := svc.Stage(context.Background(), params(t, map[string]any{
		"directory": dir, "paths": []string{"a.txt"},
	})); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Commit(context.Background(), params(t, map[string]any{
		"directory": dir, "message": "feat: add line",
	}))
	if err != nil {
		t.Fatal(err)
	}
	commit, ok := got.(gitwrite.Commit)
	if !ok || commit.Hash == "" {
		t.Fatalf("commit result %+v", got)
	}
}

func TestCommitRequiresMessage(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	_, err := svc.Commit(context.Background(), params(t, map[string]any{
		"directory": dir, "message": "  ",
	}))
	if err == nil {
		t.Fatal("expected invalid params")
	}
	var coded *protocol.Error
	if !asProtocolError(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("err %v", err)
	}
}

func TestDiscardPlanThenApply(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	writeFile(t, filepath.Join(dir, "a.txt"), "changed\n")
	plan, err := svc.PlanDiscard(context.Background(), params(t, map[string]any{
		"directory": dir, "paths": []string{"a.txt"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	typed, ok := plan.(gitwrite.Plan)
	if !ok || typed.Token == "" {
		t.Fatalf("plan %+v", plan)
	}
	token := typed.Token
	if _, err := svc.Apply(context.Background(), params(t, map[string]any{"token": token})); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "one\n" {
		t.Fatalf("discard did not restore HEAD: %q", body)
	}
}

func TestPlanTokenIsSingleUse(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	writeFile(t, filepath.Join(dir, "a.txt"), "changed\n")
	plan, err := svc.PlanDiscard(context.Background(), params(t, map[string]any{
		"directory": dir, "paths": []string{"a.txt"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	typed, ok := plan.(gitwrite.Plan)
	if !ok || typed.Token == "" {
		t.Fatalf("plan %+v", plan)
	}
	token := typed.Token
	if _, err := svc.Apply(context.Background(), params(t, map[string]any{"token": token})); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Apply(context.Background(), params(t, map[string]any{"token": token})); err == nil {
		t.Fatal("a plan token was accepted twice")
	}
}

func TestDiscardRejectsUntracked(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	writeFile(t, filepath.Join(dir, "new.txt"), "x\n")
	_, err := svc.PlanDiscard(context.Background(), params(t, map[string]any{
		"directory": dir, "paths": []string{"new.txt"},
	}))
	if err == nil {
		t.Fatal("expected a refusal")
	}
}

func TestCreateAndCheckoutBranch(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	if _, err := svc.CreateBranch(context.Background(), params(t, map[string]any{
		"repository_root": dir, "name": "feat/x",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Checkout(context.Background(), params(t, map[string]any{
		"repository_root": dir, "name": "feat/x",
	})); err != nil {
		t.Fatal(err)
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

func TestRenameBranch(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	if _, err := svc.CreateBranch(context.Background(), params(t, map[string]any{
		"repository_root": dir, "name": "feat/x",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RenameBranch(context.Background(), params(t, map[string]any{
		"repository_root": dir, "name": "feat/x", "new_name": "feat/y",
	})); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteBranchPlanRequiresApply(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	if _, err := svc.CreateBranch(context.Background(), params(t, map[string]any{
		"repository_root": dir, "name": "feat/z",
	})); err != nil {
		t.Fatal(err)
	}
	plan, err := svc.PlanDeleteBranch(context.Background(), params(t, map[string]any{
		"repository_root": dir, "name": "feat/z", "force": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	typed, ok := plan.(gitwrite.Plan)
	if !ok || typed.Token == "" {
		t.Fatalf("plan %+v", plan)
	}
	if _, err := svc.Apply(context.Background(), params(t, map[string]any{"token": typed.Token})); err != nil {
		t.Fatal(err)
	}
}

func TestPruneWorktreesRuns(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	if _, err := svc.PruneWorktrees(context.Background(), params(t, map[string]any{
		"repository_root": dir,
	})); err != nil {
		t.Fatal(err)
	}
}

func TestFetchAllRuns(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	// No remote configured: git accepts a fetch with nothing to do. The call must
	// still answer rather than error on an empty remote list.
	if _, err := svc.Fetch(context.Background(), params(t, map[string]any{
		"repository_root": dir,
	})); err != nil {
		t.Fatal(err)
	}
}

func TestAddWorktreeManagedLimitAndReuse(t *testing.T) {
	dir := newRepo(t)
	svc := newService(t)
	ctx := context.Background()
	create := func(name string) (gitwrite.AddedWorktree, error) {
		t.Helper()
		result, err := svc.AddWorktree(ctx, params(t, map[string]any{
			"repository_root": dir,
			"path":            filepath.Join(dir, gitwrite.ManagedWorktreeDir, name),
			"branch":          name,
		}))
		if err != nil {
			return gitwrite.AddedWorktree{}, err
		}
		added, ok := result.(gitwrite.AddedWorktree)
		if !ok {
			t.Fatalf("AddWorktree result type = %T", result)
		}
		return added, nil
	}
	for _, name := range []string{"svc-a", "svc-b", "svc-c"} {
		if _, err := create(name); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	_, err := create("svc-d")
	var coded *protocol.Error
	if !asProtocolError(err, &coded) || coded.Code != protocol.CodeInvalidParams {
		t.Fatalf("over-limit error = %v, want invalid_params", err)
	}
	reused, err := create("svc-a")
	if err != nil {
		t.Fatalf("reuse: %v", err)
	}
	if !reused.Reused {
		t.Fatalf("reuse result = %+v", reused)
	}
}
