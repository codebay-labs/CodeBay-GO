package gitwriteapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/gitwrite"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// newWRepo builds an isolated repository on branch main with one commit.
// Global and system git configuration are disabled so a developer's signing
// keys, hooks or default branch never leak into the behavior under test.
func newWRepo(t *testing.T) string {
	t.Helper()
	wgitEnv(t)
	dir := t.TempDir()
	wgit(t, dir, "init", "-q")
	wgit(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")
	wgit(t, dir, "config", "user.email", "tests@example.com")
	wgit(t, dir, "config", "user.name", "CodeBay Tests")
	writeFile(t, filepath.Join(dir, "a.txt"), "one\n")
	wgit(t, dir, "add", "a.txt")
	wgit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func wgitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
}

func wgit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := wgitErr(t, dir, args...)
	if err != nil {
		t.Fatalf("git %v in %s: %v (%s)", args, dir, err, out)
	}
	return strings.TrimSpace(out)
}

func wgitErr(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func newWBare(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "remote.git")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	wgit(t, dir, "init", "--bare", "-q")
	// Point the bare repository at main so clones check out the branch we push.
	wgit(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")
	return dir
}

func cloneWRepo(t *testing.T, bare string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	wgit(t, t.TempDir(), "clone", "-q", bare, dir)
	wgit(t, dir, "config", "user.email", "tests@example.com")
	wgit(t, dir, "config", "user.name", "CodeBay Tests")
	return dir
}

func wcall(t *testing.T, fn func(context.Context, json.RawMessage) (any, error), body map[string]any) (any, error) {
	t.Helper()
	if body == nil {
		body = map[string]any{}
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return fn(context.Background(), data)
}

func wantWErr(t *testing.T, err error, code, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s/%s error, got nil", code, reason)
	}
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		t.Fatalf("expected *protocol.Error, got %T: %v", err, err)
	}
	if pe.Code != code {
		t.Fatalf("error code = %q, want %q (message: %s)", pe.Code, code, pe.Message)
	}
	if reason != "" {
		if got := protocol.GitErrorReason(err); got != reason {
			t.Fatalf("error reason = %q, want %q (message: %s)", got, reason, pe.Message)
		}
	}
}

func wdecode[T any](t *testing.T, result any) T {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCommitRPCOptions(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)

	// Sign-off records the committer trailer.
	writeFile(t, filepath.Join(dir, "a.txt"), "two\n")
	if _, err := wcall(t, svc.Stage, map[string]any{"directory": dir, "paths": []string{"a.txt"}}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	res, err := wcall(t, svc.Commit, map[string]any{
		"directory": dir, "message": "signed change", "sign_off": true,
	})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	commit := wdecode[gitwrite.Commit](t, res)
	if commit.Hash == "" {
		t.Fatal("commit hash is empty")
	}
	if body := wgit(t, dir, "log", "-1", "--format=%B"); !strings.Contains(body, "Signed-off-by: CodeBay Tests <tests@example.com>") {
		t.Fatalf("commit body = %q, want sign-off trailer", body)
	}

	// Amend rewrites the top commit instead of adding one.
	writeFile(t, filepath.Join(dir, "a.txt"), "three\n")
	if _, err := wcall(t, svc.Stage, map[string]any{"directory": dir, "paths": []string{"a.txt"}}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if _, err := wcall(t, svc.Commit, map[string]any{
		"directory": dir, "message": "amended change", "amend": true,
	}); err != nil {
		t.Fatalf("amend: %v", err)
	}
	if got := wgit(t, dir, "log", "-1", "--format=%s"); got != "amended change" {
		t.Fatalf("subject = %q, want amended change", got)
	}
	if got := wgit(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commit count = %q, want 2", got)
	}

	// Author overrides the author identity only.
	writeFile(t, filepath.Join(dir, "a.txt"), "four\n")
	if _, err := wcall(t, svc.Stage, map[string]any{"directory": dir, "paths": []string{"a.txt"}}); err != nil {
		t.Fatalf("stage: %v", err)
	}
	if _, err := wcall(t, svc.Commit, map[string]any{
		"directory": dir, "message": "by alice", "author": "Alice <alice@example.com>",
	}); err != nil {
		t.Fatalf("author commit: %v", err)
	}
	if got := wgit(t, dir, "log", "-1", "--format=%an <%ae>"); got != "Alice <alice@example.com>" {
		t.Fatalf("author = %q", got)
	}

	// AllowEmpty permits a commit with no staged changes.
	if _, err := wcall(t, svc.Commit, map[string]any{
		"directory": dir, "message": "empty marker", "allow_empty": true,
	}); err != nil {
		t.Fatalf("allow-empty commit: %v", err)
	}

	// A clean tree without AllowEmpty reports nothing_to_commit.
	_, err = wcall(t, svc.Commit, map[string]any{"directory": dir, "message": "nothing"})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonNothingToCommit)

	// Whitespace-only messages keep the legacy invalid_params contract.
	_, err = wcall(t, svc.Commit, map[string]any{"directory": dir, "message": "   "})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
}

func TestPlanWorkflowRPCs(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)

	writeFile(t, filepath.Join(dir, "a.txt"), "dirty\n")
	writeFile(t, filepath.Join(dir, "u.txt"), "new\n")

	// Plan responses keep the legacy PascalCase wire shape.
	raw, err := wcall(t, svc.PlanDiscard, map[string]any{
		"directory": dir, "paths": []string{"a.txt"},
	})
	if err != nil {
		t.Fatalf("plan discard: %v", err)
	}
	rawJSON, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]any
	if err := json.Unmarshal(rawJSON, &legacy); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Token", "Action", "RepositoryRoot", "Destructive", "Impact", "Commands", "ExpiresAt"} {
		if _, ok := legacy[key]; !ok {
			t.Fatalf("plan JSON missing legacy key %q: %s", key, rawJSON)
		}
	}
	plan := wdecode[gitwrite.Plan](t, raw)
	if plan.Token == "" || plan.Action != gitwrite.ActionDiscard {
		t.Fatalf("plan = %+v", plan)
	}

	// Applying the token restores the tracked file and leaves the untracked one
	// alone; the token is consumed by the same call.
	applied, err := wcall(t, svc.Apply, map[string]any{"token": plan.Token})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	_ = wdecode[gitwrite.Result](t, applied)
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "one\n" {
		t.Fatalf("a.txt = %q, want restored content", got)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "u.txt")); statErr != nil {
		t.Fatalf("untracked file removed by discard: %v", statErr)
	}
}

func TestPlanApplySingleUseAndExpiry(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)

	writeFile(t, filepath.Join(dir, "a.txt"), "dirty\n")
	raw, err := wcall(t, svc.PlanDiscard, map[string]any{"directory": dir, "paths": []string{"a.txt"}})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	plan := wdecode[gitwrite.Plan](t, raw)
	if _, err := wcall(t, svc.Apply, map[string]any{"token": plan.Token}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "one\n" {
		t.Fatalf("a.txt = %q, want restored content", got)
	}

	// A consumed token is unknown.
	_, err = wcall(t, svc.Apply, map[string]any{"token": plan.Token})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonTokenUnknown)

	// A made-up token is unknown as well.
	_, err = wcall(t, svc.Apply, map[string]any{"token": "deadbeef"})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonTokenUnknown)

	// Clean-untracked plans are also single-use and remove only untracked paths.
	writeFile(t, filepath.Join(dir, "u.txt"), "new\n")
	raw, err = wcall(t, svc.PlanCleanUntracked, map[string]any{"directory": dir, "paths": []string{"u.txt"}})
	if err != nil {
		t.Fatalf("plan clean: %v", err)
	}
	clean := wdecode[gitwrite.Plan](t, raw)
	if clean.Action != gitwrite.ActionClean {
		t.Fatalf("clean action = %q", clean.Action)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": clean.Token}); err != nil {
		t.Fatalf("apply clean: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "u.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("u.txt still exists (err=%v)", statErr)
	}

	// Discard refuses untracked paths.
	writeFile(t, filepath.Join(dir, "extra.txt"), "new\n")
	_, err = wcall(t, svc.PlanDiscard, map[string]any{"directory": dir, "paths": []string{"extra.txt"}})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonUntracked)

	// An expired plan reports token_expired.
	reader, err := gitread.New()
	if err != nil {
		t.Fatal(err)
	}
	short := &Service{writer: &gitwrite.Writer{Runner: reader.Runner, PlanTTL: 20 * time.Millisecond}}
	writeFile(t, filepath.Join(dir, "a.txt"), "dirty again\n")
	raw, err = wcall(t, short.PlanDiscard, map[string]any{"directory": dir, "paths": []string{"a.txt"}})
	if err != nil {
		t.Fatalf("short plan: %v", err)
	}
	shortPlan := wdecode[gitwrite.Plan](t, raw)
	time.Sleep(50 * time.Millisecond)
	_, err = wcall(t, short.Apply, map[string]any{"token": shortPlan.Token})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonTokenExpired)
}

func TestHistoryPlanRPCs(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)
	first := wgit(t, dir, "rev-parse", "HEAD")

	writeFile(t, filepath.Join(dir, "b.txt"), "two\n")
	wgit(t, dir, "add", "b.txt")
	wgit(t, dir, "commit", "-q", "-m", "second")
	second := wgit(t, dir, "rev-parse", "HEAD")

	// Uncommit drops the last commit and keeps its changes staged.
	raw, err := wcall(t, svc.PlanUncommit, map[string]any{"directory": dir})
	if err != nil {
		t.Fatalf("plan uncommit: %v", err)
	}
	uncommit := wdecode[gitwrite.Plan](t, raw)
	if uncommit.Action != gitwrite.ActionUncommit {
		t.Fatalf("action = %q", uncommit.Action)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": uncommit.Token}); err != nil {
		t.Fatalf("apply uncommit: %v", err)
	}
	if got := wgit(t, dir, "rev-parse", "HEAD"); got != first {
		t.Fatalf("HEAD = %s, want %s", got, first)
	}
	if st := wgit(t, dir, "status", "--porcelain"); !strings.Contains(st, "A  b.txt") {
		t.Fatalf("status = %q, want staged b.txt", st)
	}

	// Reset hard moves HEAD and the worktree back to the first commit.
	wgit(t, dir, "reset", "-q", "--hard", second)
	raw, err = wcall(t, svc.PlanReset, map[string]any{
		"directory": dir, "revision": first, "mode": "hard",
	})
	if err != nil {
		t.Fatalf("plan reset: %v", err)
	}
	reset := wdecode[gitwrite.Plan](t, raw)
	if reset.Action != gitwrite.ActionReset {
		t.Fatalf("action = %q", reset.Action)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": reset.Token}); err != nil {
		t.Fatalf("apply reset: %v", err)
	}
	if got := wgit(t, dir, "rev-parse", "HEAD"); got != first {
		t.Fatalf("HEAD = %s, want %s", got, first)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "b.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("b.txt still exists after hard reset (err=%v)", statErr)
	}

	// Invalid modes and unknown revisions are rejected before planning.
	_, err = wcall(t, svc.PlanReset, map[string]any{"directory": dir, "revision": first, "mode": "softish"})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.PlanReset, map[string]any{"directory": dir, "revision": "no-such-ref", "mode": "mixed"})
	wantWErr(t, err, protocol.CodeNotFound, protocol.GitReasonUnknownRevision)

	// Revert creates a revert commit and restores the tracked content.
	writeFile(t, filepath.Join(dir, "a.txt"), "changed\n")
	wgit(t, dir, "add", "a.txt")
	wgit(t, dir, "commit", "-q", "-m", "change a")
	changed := wgit(t, dir, "rev-parse", "HEAD")
	raw, err = wcall(t, svc.PlanRevert, map[string]any{"directory": dir, "hash": changed})
	if err != nil {
		t.Fatalf("plan revert: %v", err)
	}
	revert := wdecode[gitwrite.Plan](t, raw)
	if revert.Action != gitwrite.ActionRevert {
		t.Fatalf("action = %q", revert.Action)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": revert.Token}); err != nil {
		t.Fatalf("apply revert: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "one\n" {
		t.Fatalf("a.txt = %q, want one", got)
	}

	// Uncommitting a single-commit repository reports no_head.
	single := newWRepo(t)
	_, err = wcall(t, svc.PlanUncommit, map[string]any{"directory": single})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonNoHead)
}

func TestCherryPickRPCs(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)
	wgit(t, dir, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(dir, "side.txt"), "side\n")
	wgit(t, dir, "add", "side.txt")
	wgit(t, dir, "commit", "-q", "-m", "side commit")
	sideHash := wgit(t, dir, "rev-parse", "HEAD")
	wgit(t, dir, "checkout", "-q", "main")

	if _, err := wcall(t, svc.CherryPick, map[string]any{"directory": dir, "hash": sideHash}); err != nil {
		t.Fatalf("cherry-pick: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "side.txt")); err != nil || string(got) != "side\n" {
		t.Fatalf("side.txt = %q, err=%v", got, err)
	}
	if got := wgit(t, dir, "rev-list", "--count", "HEAD"); got != "2" {
		t.Fatalf("commit count = %q, want 2 (log: %s; status: %s)",
			got, wgit(t, dir, "log", "--oneline", "--all"), wgit(t, dir, "status", "--short"))
	}
	if got := wgit(t, dir, "log", "-1", "--format=%s"); got != "side commit" {
		t.Fatalf("cherry-picked subject = %q, want side commit", got)
	}

	// A conflicting cherry-pick reports conflict and can be aborted.
	conflict := newWRepo(t)
	wgit(t, conflict, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(conflict, "a.txt"), "theirs\n")
	wgit(t, conflict, "add", "a.txt")
	wgit(t, conflict, "commit", "-q", "-m", "theirs")
	theirs := wgit(t, conflict, "rev-parse", "HEAD")
	wgit(t, conflict, "checkout", "-q", "main")
	writeFile(t, filepath.Join(conflict, "a.txt"), "ours\n")
	wgit(t, conflict, "add", "a.txt")
	wgit(t, conflict, "commit", "-q", "-m", "ours")
	before := wgit(t, conflict, "rev-parse", "HEAD")

	_, err := wcall(t, svc.CherryPick, map[string]any{"directory": conflict, "hash": theirs})
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonConflicted)
	if _, err := wcall(t, svc.OperationAbort, map[string]any{"directory": conflict, "kind": "cherry-pick"}); err != nil {
		t.Fatalf("abort cherry-pick: %v", err)
	}
	if got := wgit(t, conflict, "rev-parse", "HEAD"); got != before {
		t.Fatalf("HEAD changed after abort: %s != %s", got, before)
	}
	if st := wgit(t, conflict, "status", "--porcelain"); st != "" {
		t.Fatalf("status after abort = %q, want clean", st)
	}
}

func TestInteractiveRebaseAndMergeConflictRPCOptions(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)
	first := wgit(t, dir, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(dir, "b.txt"), "two\n")
	wgit(t, dir, "add", "b.txt")
	wgit(t, dir, "commit", "-q", "-m", "second")
	second := wgit(t, dir, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(dir, "c.txt"), "three\n")
	wgit(t, dir, "add", "c.txt")
	wgit(t, dir, "commit", "-q", "-m", "third")
	third := wgit(t, dir, "rev-parse", "HEAD")

	// A dirty worktree is refused before git touches the rebase.
	writeFile(t, filepath.Join(dir, "a.txt"), "dirty\n")
	_, err := wcall(t, svc.InteractiveRebase, map[string]any{
		"directory": dir,
		"base":      first,
		"entries": []map[string]any{
			{"action": "pick", "hash": second, "subject": "second"},
			{"action": "pick", "hash": third, "subject": "third"},
		},
	})
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonDirtyWorktree)
	writeFile(t, filepath.Join(dir, "a.txt"), "one\n")

	// Reword the top commit through the interactive sequence editor.
	if _, err := wcall(t, svc.InteractiveRebase, map[string]any{
		"directory": dir,
		"base":      first,
		"entries": []map[string]any{
			{"action": "pick", "hash": second, "subject": "second"},
			{"action": "reword", "hash": third, "subject": "third", "message": "third reworded"},
		},
	}); err != nil {
		t.Fatalf("interactive rebase: %v", err)
	}
	if got := wgit(t, dir, "log", "--format=%s"); got != "third reworded\nsecond\ninit" {
		t.Fatalf("log = %q", got)
	}

	// Merge conflict: resolve to ours and continue.
	conflict := newWRepo(t)
	mainSvc := svc
	wgit(t, conflict, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(conflict, "a.txt"), "theirs\n")
	wgit(t, conflict, "add", "a.txt")
	wgit(t, conflict, "commit", "-q", "-m", "side edit")
	wgit(t, conflict, "checkout", "-q", "main")
	writeFile(t, filepath.Join(conflict, "a.txt"), "ours\n")
	wgit(t, conflict, "add", "a.txt")
	wgit(t, conflict, "commit", "-q", "-m", "main edit")

	_, err = wcall(t, mainSvc.Merge, map[string]any{"directory": conflict, "revision": "side"})
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonConflicted)

	// Unknown conflict sides are rejected.
	_, err = wcall(t, mainSvc.ResolveConflict, map[string]any{
		"directory": conflict, "path": "a.txt", "side": "both",
	})
	wantWErr(t, err, protocol.CodeInvalidParams, "")

	raw, err := wcall(t, mainSvc.ResolveConflict, map[string]any{
		"directory": conflict, "path": "a.txt", "side": "ours",
	})
	if err != nil {
		t.Fatalf("resolve conflict: %v", err)
	}
	resolved := wdecode[protocol.GitConflictResolveResult](t, raw)
	if resolved.Path != "a.txt" || resolved.Side != "ours" {
		t.Fatalf("resolve result = %+v", resolved)
	}
	// Resolving to ours matches HEAD content, so the index-vs-HEAD diff is empty;
	// the conflict must be gone from the unmerged index instead.
	if unmerged, _ := wgitErr(t, conflict, "ls-files", "-u"); unmerged != "" {
		t.Fatalf("unmerged entries remain: %q", unmerged)
	}
	if _, err := wcall(t, mainSvc.OperationContinue, map[string]any{
		"directory": conflict, "kind": "merge",
	}); err != nil {
		t.Fatalf("continue merge: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(conflict, "a.txt")); string(got) != "ours\n" {
		t.Fatalf("a.txt = %q, want ours", got)
	}
	if st := wgit(t, conflict, "status", "--porcelain"); st != "" {
		t.Fatalf("status after continue = %q, want clean", st)
	}

	// Invalid operation kinds are parameter errors.
	_, err = wcall(t, mainSvc.OperationContinue, map[string]any{"directory": conflict, "kind": "merge"})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
}

func TestStashRPCs(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)

	writeFile(t, filepath.Join(dir, "a.txt"), "dirty\n")
	writeFile(t, filepath.Join(dir, "u.txt"), "new\n")
	if _, err := wcall(t, svc.StashPush, map[string]any{
		"directory": dir, "message": "wip", "include_untracked": true,
	}); err != nil {
		t.Fatalf("stash push: %v", err)
	}
	if st := wgit(t, dir, "status", "--porcelain"); st != "" {
		t.Fatalf("status after stash push = %q, want clean", st)
	}
	if got := wgit(t, dir, "stash", "list"); !strings.Contains(got, "wip") {
		t.Fatalf("stash list = %q, want wip", got)
	}

	// Apply keeps the stash entry.
	if _, err := wcall(t, svc.StashApply, map[string]any{"directory": dir, "ref": "stash@{0}"}); err != nil {
		t.Fatalf("stash apply: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "dirty\n" {
		t.Fatalf("a.txt = %q after apply", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "u.txt")); err != nil {
		t.Fatalf("u.txt missing after apply: %v", err)
	}
	if got := wgit(t, dir, "stash", "list"); !strings.Contains(got, "wip") {
		t.Fatalf("stash list = %q after apply, want entry kept", got)
	}

	// Clean the worktree through RPC plans, then pop the stash.
	raw, err := wcall(t, svc.PlanDiscard, map[string]any{"directory": dir, "paths": []string{"a.txt"}})
	if err != nil {
		t.Fatalf("plan discard: %v", err)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": wdecode[gitwrite.Plan](t, raw).Token}); err != nil {
		t.Fatalf("apply discard: %v", err)
	}
	raw, err = wcall(t, svc.PlanCleanUntracked, map[string]any{"directory": dir, "paths": []string{"u.txt"}})
	if err != nil {
		t.Fatalf("plan clean: %v", err)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": wdecode[gitwrite.Plan](t, raw).Token}); err != nil {
		t.Fatalf("apply clean: %v", err)
	}
	if _, err := wcall(t, svc.StashPop, map[string]any{"directory": dir, "ref": "stash@{0}"}); err != nil {
		t.Fatalf("stash pop: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "dirty\n" {
		t.Fatalf("a.txt = %q after pop", got)
	}
	if got := wgit(t, dir, "stash", "list"); got != "" {
		t.Fatalf("stash list = %q after pop, want empty", got)
	}

	// Pop without a ref pops the latest entry; drop removes one by ref.
	wgit(t, dir, "checkout", "--", "a.txt")
	_ = os.Remove(filepath.Join(dir, "u.txt"))
	writeFile(t, filepath.Join(dir, "a.txt"), "stash one\n")
	if _, err := wcall(t, svc.StashPush, map[string]any{"directory": dir, "message": "one"}); err != nil {
		t.Fatalf("stash push one: %v", err)
	}
	if _, err := wcall(t, svc.StashPop, map[string]any{"directory": dir}); err != nil {
		t.Fatalf("stash pop default: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "stash one\n" {
		t.Fatalf("a.txt = %q after default pop", got)
	}
	wgit(t, dir, "checkout", "--", "a.txt")
	writeFile(t, filepath.Join(dir, "a.txt"), "stash two\n")
	if _, err := wcall(t, svc.StashPush, map[string]any{"directory": dir, "message": "two"}); err != nil {
		t.Fatalf("stash push two: %v", err)
	}
	if _, err := wcall(t, svc.StashDrop, map[string]any{"directory": dir, "ref": "stash@{0}"}); err != nil {
		t.Fatalf("stash drop: %v", err)
	}
	if got := wgit(t, dir, "stash", "list"); got != "" {
		t.Fatalf("stash list = %q after drop, want empty", got)
	}

	// Missing refs are parameter errors.
	_, err = wcall(t, svc.StashApply, map[string]any{"directory": dir})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.StashDrop, map[string]any{"directory": dir})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
}

func TestRemoteAndBranchRPCs(t *testing.T) {
	repoA := newWRepo(t)
	svc := newService(t)
	bare := newWBare(t)
	wgit(t, repoA, "remote", "add", "origin", bare)

	pushMain := func(dir string) error {
		_, err := wcall(t, svc.Push, map[string]any{
			"directory": dir, "remote": "origin", "branch": "main",
			"target_branch": "main", "set_upstream": true,
		})
		return err
	}
	if err := pushMain(repoA); err != nil {
		t.Fatalf("initial push: %v", err)
	}
	if got := wgit(t, repoA, "rev-parse", "--abbrev-ref", "main@{upstream}"); got != "origin/main" {
		t.Fatalf("upstream = %q, want origin/main", got)
	}

	// Tags: lightweight and annotated creation, then deletion.
	if _, err := wcall(t, svc.CreateTag, map[string]any{"directory": repoA, "name": "v1"}); err != nil {
		t.Fatalf("create lightweight tag: %v", err)
	}
	if _, err := wcall(t, svc.CreateTag, map[string]any{
		"directory": repoA, "name": "v2", "message": "release two",
	}); err != nil {
		t.Fatalf("create annotated tag: %v", err)
	}
	if got := wgit(t, repoA, "cat-file", "-t", "v1"); got != "commit" {
		t.Fatalf("v1 type = %q, want commit", got)
	}
	if got := wgit(t, repoA, "cat-file", "-t", "v2"); got != "tag" {
		t.Fatalf("v2 type = %q, want tag", got)
	}
	if _, err := wcall(t, svc.DeleteTag, map[string]any{"directory": repoA, "name": "v1"}); err != nil {
		t.Fatalf("delete tag: %v", err)
	}
	if got := wgit(t, repoA, "tag", "-l"); got != "v2" {
		t.Fatalf("tags = %q, want v2", got)
	}
	if _, err := wcall(t, svc.DeleteTag, map[string]any{"directory": repoA, "name": "v1"}); err == nil {
		t.Fatal("deleting a missing tag succeeded")
	}

	// Clone repo B and pull a commit pushed from A.
	repoB := cloneWRepo(t, bare)
	writeFile(t, filepath.Join(repoA, "a.txt"), "from A\n")
	wgit(t, repoA, "add", "a.txt")
	wgit(t, repoA, "commit", "-q", "-m", "from A")
	if err := pushMain(repoA); err != nil {
		t.Fatalf("push from A: %v", err)
	}
	pullRes, err := wcall(t, svc.Pull, map[string]any{
		"directory": repoB, "remote": "origin", "branch": "main",
	})
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if detail := wdecode[gitwrite.Result](t, pullRes).Detail; detail == "" {
		t.Fatal("pull detail is empty")
	}
	if got, _ := os.ReadFile(filepath.Join(repoB, "a.txt")); string(got) != "from A\n" {
		t.Fatalf("B a.txt = %q after pull", got)
	}

	// Fetch a remote branch created in A.
	wgit(t, repoA, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(repoA, "feature.txt"), "feature\n")
	wgit(t, repoA, "add", "feature.txt")
	wgit(t, repoA, "commit", "-q", "-m", "feature work")
	if _, err := wcall(t, svc.Push, map[string]any{
		"directory": repoA, "remote": "origin", "branch": "feature", "target_branch": "feature",
	}); err != nil {
		t.Fatalf("push feature: %v", err)
	}
	raw, err := wcall(t, svc.Fetch, map[string]any{"repository_root": repoB, "remote": "origin"})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	fetched, ok := raw.(map[string]any)
	if !ok || fetched["remote"] != "origin" || fetched["remotes"] != 1 {
		t.Fatalf("fetch result = %#v", raw)
	}
	if got := wgit(t, repoB, "rev-parse", "--verify", "refs/remotes/origin/feature"); got == "" {
		t.Fatal("origin/feature missing after fetch")
	}
	// Fetch with no remote fetches all remotes.
	raw, err = wcall(t, svc.Fetch, map[string]any{"repository_root": repoB})
	if err != nil {
		t.Fatalf("fetch all: %v", err)
	}
	if fetched, ok := raw.(map[string]any); !ok || fetched["fetched"] != repoB {
		t.Fatalf("fetch all result = %#v", raw)
	}

	// A push that would drop a remote commit is rejected as non_fast_forward.
	// A commits on main so the two branches diverge from the same base.
	wgit(t, repoA, "checkout", "-q", "main")
	writeFile(t, filepath.Join(repoB, "a.txt"), "from B\n")
	wgit(t, repoB, "add", "a.txt")
	wgit(t, repoB, "commit", "-q", "-m", "from B")
	writeFile(t, filepath.Join(repoA, "a2.txt"), "from A2\n")
	wgit(t, repoA, "add", "a2.txt")
	wgit(t, repoA, "commit", "-q", "-m", "from A2")
	if err := pushMain(repoA); err != nil {
		t.Fatalf("push A2: %v", err)
	}
	err = pushMain(repoB)
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonNonFastForward)

	// Force-with-lease overwrites once B has observed the new remote tip.
	if _, err := wcall(t, svc.Fetch, map[string]any{"repository_root": repoB, "remote": "origin"}); err != nil {
		t.Fatalf("fetch before lease push: %v", err)
	}
	if _, err := wcall(t, svc.Push, map[string]any{
		"directory": repoB, "remote": "origin", "branch": "main",
		"target_branch": "main", "force_with_lease": true,
	}); err != nil {
		t.Fatalf("force-with-lease push: %v", err)
	}
	if _, err := wcall(t, svc.Pull, map[string]any{
		"directory": repoA, "remote": "origin", "branch": "main", "rebase": true,
	}); err != nil {
		t.Fatalf("pull after lease push: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(repoA, "a.txt")); string(got) != "from B\n" {
		t.Fatalf("A a.txt = %q after lease pull", got)
	}

	// SetUpstream configures tracking for an existing local branch.
	wgit(t, repoB, "checkout", "-q", "-b", "localonly")
	if _, err := wcall(t, svc.SetUpstream, map[string]any{
		"directory": repoB, "remote": "origin", "branch": "main", "local_branch": "localonly",
	}); err != nil {
		t.Fatalf("set upstream: %v", err)
	}
	if got := wgit(t, repoB, "config", "--get", "branch.localonly.remote"); got != "origin" {
		t.Fatalf("branch.localonly.remote = %q", got)
	}
	if got := wgit(t, repoB, "config", "--get", "branch.localonly.merge"); got != "refs/heads/main" {
		t.Fatalf("branch.localonly.merge = %q", got)
	}
	_, err = wcall(t, svc.SetUpstream, map[string]any{
		"directory": repoB, "remote": "origin", "branch": "main", "local_branch": "missing",
	})
	wantWErr(t, err, protocol.CodeNotFound, protocol.GitReasonUnknownRevision)

	// Merge, rebase and fast-forward on dedicated repositories.
	mergeRepo := newWRepo(t)
	wgit(t, mergeRepo, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(mergeRepo, "side.txt"), "side\n")
	wgit(t, mergeRepo, "add", "side.txt")
	wgit(t, mergeRepo, "commit", "-q", "-m", "side")
	wgit(t, mergeRepo, "checkout", "-q", "main")
	if _, err := wcall(t, svc.Merge, map[string]any{"directory": mergeRepo, "revision": "side"}); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mergeRepo, "side.txt")); err != nil {
		t.Fatalf("side.txt missing after merge: %v", err)
	}

	rebaseRepo := newWRepo(t)
	wgit(t, rebaseRepo, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(rebaseRepo, "feature.txt"), "feature\n")
	wgit(t, rebaseRepo, "add", "feature.txt")
	wgit(t, rebaseRepo, "commit", "-q", "-m", "feature")
	wgit(t, rebaseRepo, "checkout", "-q", "main")
	writeFile(t, filepath.Join(rebaseRepo, "main.txt"), "main\n")
	wgit(t, rebaseRepo, "add", "main.txt")
	wgit(t, rebaseRepo, "commit", "-q", "-m", "main work")
	wgit(t, rebaseRepo, "checkout", "-q", "feature")
	if _, err := wcall(t, svc.Rebase, map[string]any{"directory": rebaseRepo, "revision": "main"}); err != nil {
		t.Fatalf("rebase: %v", err)
	}
	if out, err := wgitErr(t, rebaseRepo, "merge-base", "--is-ancestor", "main", "feature"); err != nil {
		t.Fatalf("feature is not rebased on main: %v (%s)", err, out)
	}

	ffRepo := newWRepo(t)
	wgit(t, ffRepo, "checkout", "-q", "-b", "feature")
	writeFile(t, filepath.Join(ffRepo, "ff.txt"), "ff\n")
	wgit(t, ffRepo, "add", "ff.txt")
	wgit(t, ffRepo, "commit", "-q", "-m", "ff work")
	ffTip := wgit(t, ffRepo, "rev-parse", "HEAD")
	wgit(t, ffRepo, "checkout", "-q", "main")
	if _, err := wcall(t, svc.MergeFastForward, map[string]any{
		"repository_root": ffRepo, "start_point": "feature",
	}); err != nil {
		t.Fatalf("fast-forward: %v", err)
	}
	if got := wgit(t, ffRepo, "rev-parse", "HEAD"); got != ffTip {
		t.Fatalf("HEAD = %s, want %s", got, ffTip)
	}

	// Deleting an unmerged branch needs an explicit force plan.
	delRepo := newWRepo(t)
	wgit(t, delRepo, "checkout", "-q", "-b", "unmerged")
	writeFile(t, filepath.Join(delRepo, "x.txt"), "x\n")
	wgit(t, delRepo, "add", "x.txt")
	wgit(t, delRepo, "commit", "-q", "-m", "unmerged work")
	wgit(t, delRepo, "checkout", "-q", "main")
	_, err = wcall(t, svc.PlanDeleteBranch, map[string]any{"repository_root": delRepo, "name": "unmerged"})
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonBranchNotMerged)
	raw, err = wcall(t, svc.PlanDeleteBranch, map[string]any{
		"repository_root": delRepo, "name": "unmerged", "force": true,
	})
	if err != nil {
		t.Fatalf("force delete plan: %v", err)
	}
	plan := wdecode[gitwrite.Plan](t, raw)
	if plan.Action != gitwrite.ActionBranchDelete {
		t.Fatalf("action = %q", plan.Action)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": plan.Token}); err != nil {
		t.Fatalf("apply branch delete: %v", err)
	}
	if out, err := wgitErr(t, delRepo, "rev-parse", "--verify", "refs/heads/unmerged"); err == nil {
		t.Fatalf("branch still exists: %s", out)
	}
}

func TestPatchRPCs(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)
	wgit(t, dir, "config", "user.email", "tests@example.com")
	wgit(t, dir, "config", "user.name", "CodeBay Tests")
	writeFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	wgit(t, dir, "add", "a.txt")
	wgit(t, dir, "commit", "-q", "-m", "three lines")
	writeFile(t, filepath.Join(dir, "b.txt"), "bee\n")
	wgit(t, dir, "add", "b.txt")
	wgit(t, dir, "commit", "-q", "-m", "add b")

	writeFile(t, filepath.Join(dir, "a.txt"), "one\nTWO\nthree\n")
	patch := wgit(t, dir, "diff", "--", "a.txt") + "\n"

	raw, err := wcall(t, svc.StagePatch, map[string]any{"directory": dir, "patch": patch})
	if err != nil {
		t.Fatalf("stage patch: %v", err)
	}
	if res := wdecode[protocol.GitPatchResult](t, raw); !res.Applied {
		t.Fatalf("stage patch result = %+v", res)
	}
	if staged := wgit(t, dir, "diff", "--cached", "--name-only"); staged != "a.txt" {
		t.Fatalf("staged = %q, want a.txt", staged)
	}
	if unstaged := wgit(t, dir, "diff", "--name-only"); unstaged != "" {
		t.Fatalf("unstaged = %q, want empty", unstaged)
	}

	// Reverse staging unstages the same hunk.
	if _, err := wcall(t, svc.StagePatch, map[string]any{
		"directory": dir, "patch": patch, "reverse": true,
	}); err != nil {
		t.Fatalf("reverse stage patch: %v", err)
	}
	if staged := wgit(t, dir, "diff", "--cached", "--name-only"); staged != "" {
		t.Fatalf("staged after reverse = %q, want empty", staged)
	}

	// Reverting the worktree patch restores the file without touching the index.
	if _, err := wcall(t, svc.RevertPatch, map[string]any{"directory": dir, "patch": patch}); err != nil {
		t.Fatalf("revert patch: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "one\ntwo\nthree\n" {
		t.Fatalf("a.txt = %q after revert", got)
	}
	if st := wgit(t, dir, "status", "--porcelain"); st != "" {
		t.Fatalf("status = %q after revert, want clean", st)
	}

	// Multi-file and empty patches are rejected as invalid options.
	writeFile(t, filepath.Join(dir, "a.txt"), "one\nTWO\nthree\n")
	writeFile(t, filepath.Join(dir, "b.txt"), "BEE\n")
	multi := wgit(t, dir, "diff", "--", "a.txt", "b.txt") + "\n"
	_, err = wcall(t, svc.StagePatch, map[string]any{"directory": dir, "patch": multi})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonInvalidOption)
	_, err = wcall(t, svc.StagePatch, map[string]any{"directory": dir, "patch": "   "})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.RevertPatch, map[string]any{"directory": dir, "patch": ""})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
}

func TestWorktreeGroupRPCs(t *testing.T) {
	repo1 := newWRepo(t)
	repo2 := newWRepo(t)
	svc := newService(t)
	groupRoot := filepath.Join(t.TempDir(), "group")
	apiPath := filepath.Join(groupRoot, "api")
	webPath := filepath.Join(groupRoot, "web")

	raw, err := wcall(t, svc.PlanWorktreeGroup, map[string]any{
		"root":   groupRoot,
		"branch": "wg",
		"members": []map[string]any{
			{"repository_root": repo1, "path": apiPath, "directory": "api"},
			{"repository_root": repo2, "path": webPath, "directory": "web"},
		},
	})
	if err != nil {
		t.Fatalf("plan group: %v", err)
	}
	plan := wdecode[gitwrite.Plan](t, raw)
	if plan.Token == "" || plan.Action != gitwrite.ActionWorktreeGroupAdd {
		t.Fatalf("group plan = %+v", plan)
	}
	if _, err := wcall(t, svc.Apply, map[string]any{"token": plan.Token}); err != nil {
		t.Fatalf("apply group plan: %v", err)
	}
	for _, path := range []string{apiPath, webPath} {
		if _, err := os.Stat(filepath.Join(path, "a.txt")); err != nil {
			t.Fatalf("worktree %s missing a.txt: %v", path, err)
		}
	}

	// Dirty one member: removal planning counts it and forces only that plan.
	writeFile(t, filepath.Join(apiPath, "a.txt"), "dirty api\n")
	raw, err = wcall(t, svc.PlanWorktreeGroupRemove, map[string]any{
		"root": groupRoot, "paths": []string{apiPath, webPath},
	})
	if err != nil {
		t.Fatalf("plan group remove: %v", err)
	}
	remove := wdecode[protocol.GitWorktreeGroupRemovePlanResult](t, raw)
	if len(remove.Plans) != 2 {
		t.Fatalf("plans = %d, want 2", len(remove.Plans))
	}
	if remove.Dirty != 1 {
		t.Fatalf("dirty = %d, want 1", remove.Dirty)
	}
	if remove.Root != groupRoot {
		t.Fatalf("root = %q, want %q", remove.Root, groupRoot)
	}
	tokens := make([]string, 0, len(remove.Plans))
	for _, p := range remove.Plans {
		if p.Token == "" {
			t.Fatal("member plan has empty token")
		}
		tokens = append(tokens, p.Token)
	}
	raw, err = wcall(t, svc.ApplyWorktreeGroupRemove, map[string]any{
		"root": groupRoot, "tokens": tokens,
	})
	if err != nil {
		t.Fatalf("apply group remove: %v", err)
	}
	applied := wdecode[protocol.GitWorktreeGroupRemoveApplyResult](t, raw)
	if applied.Applied != 2 || !applied.RootRemoved {
		t.Fatalf("apply result = %+v", applied)
	}
	for _, path := range []string{apiPath, webPath} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("worktree %s still exists (err=%v)", path, statErr)
		}
	}

	// Missing inputs are parameter errors.
	_, err = wcall(t, svc.PlanWorktreeGroup, map[string]any{"root": groupRoot, "branch": "wg"})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.ApplyWorktreeGroupRemove, map[string]any{"root": groupRoot})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
}

func TestWriteRPCErrorMapping(t *testing.T) {
	dir := newWRepo(t)
	svc := newService(t)

	// Parameter validation.
	_, err := wcall(t, svc.Stage, nil)
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.Stage, map[string]any{"directory": dir, "paths": []string{}})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.Commit, map[string]any{"directory": dir})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.PlanReset, map[string]any{"directory": dir})
	wantWErr(t, err, protocol.CodeInvalidParams, "")
	_, err = wcall(t, svc.ResolveConflict, map[string]any{"directory": dir, "path": "a.txt"})
	wantWErr(t, err, protocol.CodeInvalidParams, "")

	// A directory that is not a repository is a not_found error.
	_, err = wcall(t, svc.PlanDiscard, map[string]any{
		"directory": t.TempDir(), "paths": []string{"a.txt"},
	})
	wantWErr(t, err, protocol.CodeNotFound, protocol.GitReasonNotRepository)

	// Invalid branch names are parameter errors.
	_, err = wcall(t, svc.CreateBranch, map[string]any{
		"repository_root": dir, "name": "bad..name",
	})
	wantWErr(t, err, protocol.CodeInvalidParams, protocol.GitReasonInvalidBranch)

	// A merge conflict is reported as conflict.
	conflict := newWRepo(t)
	wgit(t, conflict, "checkout", "-q", "-b", "side")
	writeFile(t, filepath.Join(conflict, "a.txt"), "theirs\n")
	wgit(t, conflict, "add", "a.txt")
	wgit(t, conflict, "commit", "-q", "-m", "side")
	wgit(t, conflict, "checkout", "-q", "main")
	writeFile(t, filepath.Join(conflict, "a.txt"), "ours\n")
	wgit(t, conflict, "add", "a.txt")
	wgit(t, conflict, "commit", "-q", "-m", "main")
	_, err = wcall(t, svc.Merge, map[string]any{"directory": conflict, "revision": "side"})
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonConflicted)
	if _, abortErr := wcall(t, svc.OperationAbort, map[string]any{"directory": conflict, "kind": "merge"}); abortErr != nil {
		t.Fatalf("abort merge: %v", abortErr)
	}

	// Removing a dirty worktree without force reports dirty_worktree.
	wtPath := filepath.Join(t.TempDir(), "wt")
	raw, err := wcall(t, svc.AddWorktree, map[string]any{
		"repository_root": dir, "path": wtPath, "branch": "wt",
	})
	if err != nil {
		t.Fatalf("add worktree: %v", err)
	}
	if added := wdecode[gitwrite.AddedWorktree](t, raw); added.Path != wtPath || added.Branch != "wt" {
		t.Fatalf("added = %+v", added)
	}
	writeFile(t, filepath.Join(wtPath, "a.txt"), "dirty wt\n")
	_, err = wcall(t, svc.PlanRemoveWorktree, map[string]any{
		"repository_root": dir, "path": wtPath,
	})
	wantWErr(t, err, protocol.CodeConflict, protocol.GitReasonDirtyWorktree)
	if _, err := wcall(t, svc.PlanRemoveWorktree, map[string]any{
		"repository_root": dir, "path": wtPath, "force": true,
	}); err != nil {
		t.Fatalf("force plan remove: %v", err)
	}

	// Unknown reset revisions are not_found.
	_, err = wcall(t, svc.PlanReset, map[string]any{
		"directory": dir, "revision": "does-not-exist", "mode": "mixed",
	})
	wantWErr(t, err, protocol.CodeNotFound, protocol.GitReasonUnknownRevision)

	// Rebase base validation follows the same unknown_revision mapping.
	_, err = wcall(t, svc.InteractiveRebase, map[string]any{
		"directory": dir,
		"base":      "no-such-base",
		"entries": []map[string]any{
			{"action": "pick", "hash": wgit(t, dir, "rev-parse", "HEAD"), "subject": "init"},
		},
	})
	wantWErr(t, err, protocol.CodeNotFound, protocol.GitReasonUnknownRevision)
}
