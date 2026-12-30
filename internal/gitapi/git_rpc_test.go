package gitapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// rpcTestEnv isolates the git CLI from the developer's global configuration so
// the RPC tests run the same way on a CI runner and on a workstation.
func rpcTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func gitEnv() []string {
	return append(os.Environ(),
		"GIT_AUTHOR_NAME=CodeBay Tests",
		"GIT_AUTHOR_EMAIL=tests@example.com",
		"GIT_COMMITTER_NAME=CodeBay Tests",
		"GIT_COMMITTER_EMAIL=tests@example.com",
	)
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeRPCTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newRPCTestRepo creates a repository on branch "main" with one commit that
// adds a.txt. The branch name is pinned so assertions do not depend on the
// machine's init.defaultBranch.
func newRPCTestRepo(t *testing.T) string {
	t.Helper()
	rpcTestEnv(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-q")
	// Point HEAD at main before the first commit so the name is deterministic.
	runGit(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")
	runGit(t, dir, "config", "user.name", "CodeBay Tests")
	runGit(t, dir, "config", "user.email", "tests@example.com")
	writeRPCTestFile(t, filepath.Join(dir, "a.txt"), "one\n")
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func newBareRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "--bare", "-q")
	return dir
}

func rpcParams(t *testing.T, body any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decodeResult(t *testing.T, got any, dst any) {
	t.Helper()
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
}

func wantCode(t *testing.T, err error, code string) *protocol.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", code)
	}
	var perr *protocol.Error
	if !errors.As(err, &perr) {
		t.Fatalf("expected *protocol.Error, got %T: %v", err, err)
	}
	if perr.Code != code {
		t.Fatalf("error code = %q (%s), want %q", perr.Code, perr.Message, code)
	}
	return perr
}

func wantReason(t *testing.T, err error, code, reason string) {
	t.Helper()
	perr := wantCode(t, err, code)
	if got := protocol.GitErrorReason(err); got != reason {
		t.Fatalf("error reason = %q, want %q (%s)", got, reason, perr.Message)
	}
}

func TestReadRPCsEndToEnd(t *testing.T) {
	dir := newRPCTestRepo(t)
	svc := newService(t)
	ctx := context.Background()

	// Second commit touching a.txt; a staged new file; an untracked file.
	writeRPCTestFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-q", "-m", "second commit")
	second := runGit(t, dir, "rev-parse", "HEAD")
	writeRPCTestFile(t, filepath.Join(dir, "a.txt"), "one\ntwo\nthree\n")
	writeRPCTestFile(t, filepath.Join(dir, "b.txt"), "staged\n")
	runGit(t, dir, "add", "b.txt")
	writeRPCTestFile(t, filepath.Join(dir, "u.txt"), "untracked\n")

	t.Run("status", func(t *testing.T) {
		got, err := svc.Status(ctx, rpcParams(t, map[string]any{"directory": dir}))
		if err != nil {
			t.Fatal(err)
		}
		var parsed struct {
			Branch         string
			RepositoryRoot string
			Changes        []struct {
				Path string
				Kind string
				Area int
			}
		}
		decodeResult(t, got, &parsed)
		if parsed.Branch != "main" || parsed.RepositoryRoot == "" {
			t.Fatalf("status header %+v", parsed)
		}
		byPath := map[string]int{}
		for _, c := range parsed.Changes {
			byPath[c.Path] = c.Area
		}
		if _, ok := byPath["a.txt"]; !ok {
			t.Fatalf("missing unstaged a.txt: %+v", parsed.Changes)
		}
		if _, ok := byPath["b.txt"]; !ok {
			t.Fatalf("missing staged b.txt: %+v", parsed.Changes)
		}
		if _, ok := byPath["u.txt"]; !ok {
			t.Fatalf("missing untracked u.txt: %+v", parsed.Changes)
		}
	})

	t.Run("diff legacy and areas", func(t *testing.T) {
		// Legacy {directory, path, staged} form.
		got, err := svc.Diff(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "a.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		var patch struct {
			Path   string
			Hunks  []any
			Binary bool
		}
		decodeResult(t, got, &patch)
		if patch.Path != "a.txt" || len(patch.Hunks) != 1 || patch.Binary {
			t.Fatalf("unstaged diff %+v", patch)
		}

		// Legacy staged flag.
		got, err = svc.Diff(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "b.txt", "staged": true}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &patch)
		if patch.Path != "b.txt" || len(patch.Hunks) != 1 {
			t.Fatalf("staged diff %+v", patch)
		}

		// New area spelling.
		got, err = svc.Diff(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "u.txt", "area": "untracked"}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &patch)
		if patch.Path != "u.txt" || len(patch.Hunks) == 0 {
			t.Fatalf("untracked diff %+v", patch)
		}

		if _, err := svc.Diff(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "a.txt", "area": "bogus"})); err == nil {
			t.Fatal("expected invalid area error")
		} else {
			wantCode(t, err, protocol.CodeInvalidParams)
		}
	})

	t.Run("diff ignore whitespace and context lines", func(t *testing.T) {
		wsDir := newRPCTestRepo(t)
		writeRPCTestFile(t, filepath.Join(wsDir, "ws.txt"), "x = 1\n")
		runGit(t, wsDir, "add", "ws.txt")
		runGit(t, wsDir, "commit", "-q", "-m", "add ws")
		writeRPCTestFile(t, filepath.Join(wsDir, "ws.txt"), "x  =  1\n")

		got, err := svc.Diff(ctx, rpcParams(t, map[string]any{"directory": wsDir, "path": "ws.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		var patch struct{ Hunks []any }
		decodeResult(t, got, &patch)
		if len(patch.Hunks) == 0 {
			t.Fatal("expected a whitespace-only diff without ignore_whitespace")
		}

		got, err = svc.Diff(ctx, rpcParams(t, map[string]any{
			"directory": wsDir, "path": "ws.txt", "ignore_whitespace": true,
		}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &patch)
		if len(patch.Hunks) != 0 {
			t.Fatalf("expected no hunks with ignore_whitespace, got %+v", patch)
		}

		// Context lines: change one line of a multi-line file.
		ctxDir := newRPCTestRepo(t)
		writeRPCTestFile(t, filepath.Join(ctxDir, "lines.txt"), "1\n2\n3\n4\n5\n6\n7\n")
		runGit(t, ctxDir, "add", "lines.txt")
		runGit(t, ctxDir, "commit", "-q", "-m", "lines")
		writeRPCTestFile(t, filepath.Join(ctxDir, "lines.txt"), "1\n2\n3\nfour\n5\n6\n7\n")
		got, err = svc.Diff(ctx, rpcParams(t, map[string]any{
			"directory": ctxDir, "path": "lines.txt", "context_lines": 1,
		}))
		if err != nil {
			t.Fatal(err)
		}
		var detailed struct {
			Hunks []struct {
				Lines []struct {
					Kind int
					Text string
				}
			}
		}
		decodeResult(t, got, &detailed)
		if len(detailed.Hunks) != 1 {
			t.Fatalf("expected one hunk, got %+v", detailed)
		}
		contextLines := 0
		for _, line := range detailed.Hunks[0].Lines {
			if line.Kind == int(protocol.GitDiffContext) {
				contextLines++
			}
		}
		if contextLines != 2 {
			t.Fatalf("expected 2 context lines with context_lines=1, got %d: %+v", contextLines, detailed.Hunks[0].Lines)
		}
	})

	t.Run("diff commit mode", func(t *testing.T) {
		got, err := svc.Diff(ctx, rpcParams(t, map[string]any{
			"directory": dir, "path": "a.txt", "commit": second,
		}))
		if err != nil {
			t.Fatal(err)
		}
		var patch struct {
			Path  string
			Hunks []any
		}
		decodeResult(t, got, &patch)
		if patch.Path != "a.txt" || len(patch.Hunks) != 1 {
			t.Fatalf("commit diff %+v", patch)
		}
		// Symbolic revision works too.
		if _, err := svc.Diff(ctx, rpcParams(t, map[string]any{
			"directory": dir, "path": "a.txt", "commit": "HEAD",
		})); err != nil {
			t.Fatalf("commit diff with HEAD: %v", err)
		}
	})

	t.Run("log and graph", func(t *testing.T) {
		got, err := svc.Log(ctx, rpcParams(t, map[string]any{"directory": dir, "limit": 10}))
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Commits []struct {
				Hash    string
				Subject string
			}
			HasMore bool
		}
		decodeResult(t, got, &page)
		if len(page.Commits) != 2 || page.Commits[0].Hash != second || page.HasMore {
			t.Fatalf("log page %+v", page)
		}

		// limit+1 probes HasMore without dropping the requested page size.
		got, err = svc.Log(ctx, rpcParams(t, map[string]any{"directory": dir, "limit": 1}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &page)
		if len(page.Commits) != 1 || !page.HasMore {
			t.Fatalf("limited log page %+v", page)
		}

		// Grep filter and path filter.
		got, err = svc.Log(ctx, rpcParams(t, map[string]any{"directory": dir, "grep": "second"}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &page)
		if len(page.Commits) != 1 || !strings.Contains(page.Commits[0].Subject, "second") {
			t.Fatalf("grep log page %+v", page)
		}
		got, err = svc.Log(ctx, rpcParams(t, map[string]any{"directory": dir, "paths": []string{"a.txt"}}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &page)
		if len(page.Commits) != 2 {
			t.Fatalf("path log page %+v", page)
		}

		got, err = svc.Graph(ctx, rpcParams(t, map[string]any{"directory": dir, "limit": 10}))
		if err != nil {
			t.Fatal(err)
		}
		var graph struct {
			Commits []struct{ Hash string }
			Rows    []struct {
				NodeLane  int
				LaneCount int
			}
			HasMore bool `json:"has_more"`
		}
		decodeResult(t, got, &graph)
		if len(graph.Commits) != 2 || len(graph.Rows) != 2 {
			t.Fatalf("graph %+v", graph)
		}
	})

	t.Run("blame", func(t *testing.T) {
		got, err := svc.Blame(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "a.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		var blame struct {
			Lines []struct {
				Line    int
				Hash    string
				Author  string
				Summary string
			}
			Count int
		}
		decodeResult(t, got, &blame)
		if blame.Count != 3 || len(blame.Lines) != 3 {
			t.Fatalf("blame %+v", blame)
		}
		if blame.Lines[0].Hash == "" || blame.Lines[0].Author == "" {
			t.Fatalf("blame attribution %+v", blame.Lines[0])
		}
		// An absolute path inside the repository is accepted.
		if _, err := svc.Blame(ctx, rpcParams(t, map[string]any{
			"directory": dir, "path": filepath.Join(dir, "a.txt"),
		})); err != nil {
			t.Fatalf("blame by absolute path: %v", err)
		}
	})

	t.Run("show", func(t *testing.T) {
		got, err := svc.Show(ctx, rpcParams(t, map[string]any{"directory": dir, "hash": "HEAD"}))
		if err != nil {
			t.Fatal(err)
		}
		var show struct {
			Commit struct {
				Hash    string
				Subject string
			}
			Files []struct {
				Path   string
				Status string
			}
			Patch   *struct{ Path string }
			Patches []struct{ Path string }
		}
		decodeResult(t, got, &show)
		if show.Commit.Hash != second || len(show.Files) != 1 || show.Files[0].Path != "a.txt" {
			t.Fatalf("show %+v", show)
		}
		if show.Patch != nil || len(show.Patches) != 0 {
			t.Fatalf("show without patch flags returned patches: %+v", show)
		}

		// Per-file patch by path.
		got, err = svc.Show(ctx, rpcParams(t, map[string]any{"directory": dir, "hash": second, "path": "a.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &show)
		if show.Patch == nil || show.Patch.Path != "a.txt" {
			t.Fatalf("show with path %+v", show)
		}

		// Whole-commit patches on request.
		got, err = svc.Show(ctx, rpcParams(t, map[string]any{
			"directory": dir, "hash": second, "include_patch": true,
		}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &show)
		if len(show.Patches) != 1 || show.Patches[0].Path != "a.txt" {
			t.Fatalf("show include_patch %+v", show)
		}

		// Unknown revision is not_found, missing hash is invalid_params.
		_, err = svc.Show(ctx, rpcParams(t, map[string]any{"directory": dir, "hash": "0000000000000000000000000000000000000000"}))
		wantReason(t, err, protocol.CodeNotFound, protocol.GitReasonUnknownRevision)
		_, err = svc.Show(ctx, rpcParams(t, map[string]any{"directory": dir, "hash": "no-such-rev"}))
		wantReason(t, err, protocol.CodeNotFound, protocol.GitReasonUnknownRevision)
		_, err = svc.Show(ctx, rpcParams(t, map[string]any{"directory": dir}))
		wantCode(t, err, protocol.CodeInvalidParams)
	})

	t.Run("file history and file at head", func(t *testing.T) {
		got, err := svc.FileHistory(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "a.txt", "limit": 10}))
		if err != nil {
			t.Fatal(err)
		}
		var history struct {
			Commits []struct{ Hash string }
			Count   int
		}
		decodeResult(t, got, &history)
		if history.Count != 2 || len(history.Commits) != 2 {
			t.Fatalf("file history %+v", history)
		}

		got, err = svc.FileAtHead(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "a.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		var headText struct {
			Text string `json:"text"`
		}
		decodeResult(t, got, &headText)
		if headText.Text != "one\ntwo\n" {
			t.Fatalf("fileAtHead a.txt = %q", headText.Text)
		}
		// A file new in the worktree has no HEAD text and is not an error.
		got, err = svc.FileAtHead(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "u.txt"}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &headText)
		if headText.Text != "" {
			t.Fatalf("fileAtHead u.txt = %q, want empty", headText.Text)
		}
	})

	t.Run("current branch and operation", func(t *testing.T) {
		got, err := svc.CurrentBranch(ctx, rpcParams(t, map[string]any{"directory": dir}))
		if err != nil {
			t.Fatal(err)
		}
		var branch struct {
			Branch string `json:"branch"`
			OK     bool   `json:"ok"`
		}
		decodeResult(t, got, &branch)
		if !branch.OK || branch.Branch != "main" {
			t.Fatalf("currentBranch = %+v", branch)
		}

		// Non-repository directories answer {ok:false} instead of failing: this
		// method backs high-frequency branch refreshes.
		got, err = svc.CurrentBranch(ctx, rpcParams(t, map[string]any{"directory": t.TempDir()}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &branch)
		if branch.OK || branch.Branch != "" {
			t.Fatalf("currentBranch outside repo = %+v", branch)
		}

		// Detached HEAD returns a short OID and ok=true.
		detached := newRPCTestRepo(t)
		runGit(t, detached, "checkout", "-q", "--detach", "HEAD")
		got, err = svc.CurrentBranch(ctx, rpcParams(t, map[string]any{"directory": detached}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &branch)
		if !branch.OK || len(branch.Branch) != 7 {
			t.Fatalf("detached currentBranch = %+v", branch)
		}

		got, err = svc.Operation(ctx, rpcParams(t, map[string]any{"directory": dir}))
		if err != nil {
			t.Fatal(err)
		}
		var op struct {
			Kind       string
			InProgress bool
		}
		decodeResult(t, got, &op)
		if op.InProgress || op.Kind != "" {
			t.Fatalf("operation = %+v", op)
		}
	})

	t.Run("remotes tags and branches", func(t *testing.T) {
		bare := newBareRemote(t)
		runGit(t, dir, "remote", "add", "origin", bare)
		runGit(t, dir, "push", "-q", "-u", "origin", "main")
		runGit(t, dir, "tag", "v1", "HEAD")
		runGit(t, dir, "tag", "-a", "v2", "-m", "release two", "HEAD")

		got, err := svc.Remotes(ctx, rpcParams(t, map[string]any{"directory": dir}))
		if err != nil {
			t.Fatal(err)
		}
		var remotes struct {
			Remotes []struct{ Name, URL string }
			Count   int
		}
		decodeResult(t, got, &remotes)
		if remotes.Count != 1 || remotes.Remotes[0].Name != "origin" {
			t.Fatalf("remotes %+v", remotes)
		}

		got, err = svc.Tags(ctx, rpcParams(t, map[string]any{"directory": dir}))
		if err != nil {
			t.Fatal(err)
		}
		var tags struct {
			Tags []struct {
				Name      string
				Annotated bool
				Message   string
			}
			Count int
		}
		decodeResult(t, got, &tags)
		if tags.Count != 2 {
			t.Fatalf("tags %+v", tags)
		}
		annotated := false
		for _, tag := range tags.Tags {
			if tag.Name == "v2" && tag.Annotated && tag.Message == "release two" {
				annotated = true
			}
		}
		if !annotated {
			t.Fatalf("annotated tag v2 missing: %+v", tags.Tags)
		}

		// A branch with one commit not in main must not be reported merged.
		runGit(t, dir, "checkout", "-q", "-b", "side")
		writeRPCTestFile(t, filepath.Join(dir, "side.txt"), "side\n")
		runGit(t, dir, "add", "side.txt")
		runGit(t, dir, "commit", "-q", "-m", "side work")
		runGit(t, dir, "checkout", "-q", "main")

		got, err = svc.Branches(ctx, rpcParams(t, map[string]any{"directory": dir, "target": "HEAD"}))
		if err != nil {
			t.Fatal(err)
		}
		var branches struct {
			Branches []struct {
				Name             string
				MergedIntoTarget bool
			}
			Count  int
			Root   string
			Target string
		}
		decodeResult(t, got, &branches)
		if branches.Count < 2 || branches.Root == "" || branches.Target == "" {
			t.Fatalf("branches %+v", branches)
		}
		merged := map[string]bool{}
		for _, b := range branches.Branches {
			merged[b.Name] = b.MergedIntoTarget
		}
		if !merged["main"] || merged["side"] {
			t.Fatalf("merged flags %+v", merged)
		}

		// Legacy call without target keeps working and picks a default target.
		got, err = svc.Branches(ctx, rpcParams(t, map[string]any{"directory": dir}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &branches)
		if branches.Target == "" || branches.Count < 2 {
			t.Fatalf("legacy branches %+v", branches)
		}

		// Branches containing the initial commit include both branches.
		first := runGit(t, dir, "rev-list", "--max-parents=0", "HEAD")
		got, err = svc.BranchesContaining(ctx, rpcParams(t, map[string]any{"directory": dir, "hash": first}))
		if err != nil {
			t.Fatal(err)
		}
		var containing struct {
			Branches []string
			Count    int
		}
		decodeResult(t, got, &containing)
		if containing.Count < 2 {
			t.Fatalf("branches containing %+v", containing)
		}
	})

	t.Run("stash and unpushed", func(t *testing.T) {
		stashDir := newRPCTestRepo(t)
		bare := newBareRemote(t)
		runGit(t, stashDir, "remote", "add", "origin", bare)
		runGit(t, stashDir, "push", "-q", "-u", "origin", "main")

		// One local commit not on the remote, then a dirty file to stash.
		writeRPCTestFile(t, filepath.Join(stashDir, "a.txt"), "committed later\n")
		runGit(t, stashDir, "add", "a.txt")
		runGit(t, stashDir, "commit", "-q", "-m", "local only")
		localOnly := runGit(t, stashDir, "rev-parse", "HEAD")
		writeRPCTestFile(t, filepath.Join(stashDir, "a.txt"), "dirty\n")
		runGit(t, stashDir, "stash", "push", "-q", "-m", "wip")

		got, err := svc.StashList(ctx, rpcParams(t, map[string]any{"directory": stashDir}))
		if err != nil {
			t.Fatal(err)
		}
		var stashes struct {
			Stashes []struct {
				Ref     string
				Message string
			}
			Count int
		}
		decodeResult(t, got, &stashes)
		if stashes.Count != 1 || stashes.Stashes[0].Ref == "" {
			t.Fatalf("stashes %+v", stashes)
		}

		got, err = svc.StashFiles(ctx, rpcParams(t, map[string]any{
			"directory": stashDir, "ref": stashes.Stashes[0].Ref,
		}))
		if err != nil {
			t.Fatal(err)
		}
		var files struct {
			Files []string
			Count int
		}
		decodeResult(t, got, &files)
		if files.Count == 0 || files.Files[0] != "a.txt" {
			t.Fatalf("stash files %+v", files)
		}

		got, err = svc.Unpushed(ctx, rpcParams(t, map[string]any{
			"directory": stashDir, "upstream": "origin/main", "limit": 10,
		}))
		if err != nil {
			t.Fatal(err)
		}
		var unpushed struct {
			Commits []struct{ Hash, Subject string }
			Count   int
		}
		decodeResult(t, got, &unpushed)
		if unpushed.Count != 1 || unpushed.Commits[0].Hash != localOnly {
			t.Fatalf("unpushed %+v", unpushed)
		}
		// Empty upstream compares against every remote-tracking ref.
		got, err = svc.Unpushed(ctx, rpcParams(t, map[string]any{"directory": stashDir, "limit": 10}))
		if err != nil {
			t.Fatal(err)
		}
		decodeResult(t, got, &unpushed)
		if unpushed.Count != 1 {
			t.Fatalf("unpushed without upstream %+v", unpushed)
		}
	})

	t.Run("repos and run", func(t *testing.T) {
		root := t.TempDir()
		nested := filepath.Join(root, "backend", "api")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit(t, nested, "init", "-q")
		writeRPCTestFile(t, filepath.Join(nested, "readme.txt"), "hello\n")

		got, err := svc.Repos(ctx, rpcParams(t, map[string]any{"directory": root}))
		if err != nil {
			t.Fatal(err)
		}
		var repos struct {
			Repos []struct {
				Path string `json:"path"`
				Name string `json:"name"`
			} `json:"repos"`
		}
		decodeResult(t, got, &repos)
		if len(repos.Repos) != 1 || repos.Repos[0].Name != "backend/api" || !strings.HasSuffix(repos.Repos[0].Path, filepath.Join("backend", "api")) {
			t.Fatalf("repos %+v", repos)
		}
		if _, err := svc.Repos(ctx, rpcParams(t, map[string]any{})); err == nil {
			t.Fatal("expected directory required")
		} else {
			wantCode(t, err, protocol.CodeInvalidParams)
		}

		// Legacy git.run takes the PascalCase option shape.
		got, err = svc.Run(ctx, rpcParams(t, map[string]any{"Dir": dir, "Args": []string{"rev-parse", "--abbrev-ref", "HEAD"}}))
		if err != nil {
			t.Fatal(err)
		}
		var output struct {
			Status int
			Stdout string
			Stderr string
		}
		decodeResult(t, got, &output)
		if output.Status != 0 || strings.TrimSpace(output.Stdout) != "main" {
			t.Fatalf("run output %+v", output)
		}
		if _, err := svc.Run(ctx, rpcParams(t, map[string]any{"Args": []string{"status"}})); err == nil {
			t.Fatal("expected directory required")
		} else {
			wantCode(t, err, protocol.CodeInvalidParams)
		}
	})
}

func TestConflictReadRPCs(t *testing.T) {
	dir := newRPCTestRepo(t)
	svc := newService(t)
	ctx := context.Background()

	runGit(t, dir, "checkout", "-q", "-b", "side")
	writeRPCTestFile(t, filepath.Join(dir, "a.txt"), "theirs\n")
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-q", "-m", "side change")
	runGit(t, dir, "checkout", "-q", "main")
	writeRPCTestFile(t, filepath.Join(dir, "a.txt"), "ours\n")
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-q", "-m", "main change")

	merge := exec.Command("git", "merge", "side")
	merge.Dir = dir
	merge.Env = gitEnv()
	if out, err := merge.CombinedOutput(); err == nil {
		t.Fatalf("expected merge conflict, got success: %s", out)
	}

	got, err := svc.Operation(ctx, rpcParams(t, map[string]any{"directory": dir}))
	if err != nil {
		t.Fatal(err)
	}
	var op struct {
		Kind       string
		InProgress bool
	}
	decodeResult(t, got, &op)
	if !op.InProgress || op.Kind != "merge" {
		t.Fatalf("operation = %+v", op)
	}

	got, err = svc.ConflictVersions(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "a.txt"}))
	if err != nil {
		t.Fatal(err)
	}
	var versions struct {
		Path   string
		Base   []byte
		Ours   []byte
		Theirs []byte
	}
	decodeResult(t, got, &versions)
	if versions.Path != "a.txt" {
		t.Fatalf("conflict path %+v", versions)
	}
	if string(versions.Base) != "one\n" {
		t.Fatalf("base = %q", versions.Base)
	}
	if string(versions.Ours) != "ours\n" || string(versions.Theirs) != "theirs\n" {
		t.Fatalf("sides ours=%q theirs=%q", versions.Ours, versions.Theirs)
	}

	// git.diff with area "conflicted" returns both sides as a combined diff.
	if _, err := svc.Diff(ctx, rpcParams(t, map[string]any{
		"directory": dir, "path": "a.txt", "area": "conflicted",
	})); err != nil {
		// Combined diffs are not representable as one unified patch; either a
		// patch or a clear error is acceptable, but never a panic.
		t.Logf("conflicted diff error: %v", err)
	}

	runGit(t, dir, "merge", "--abort")
	got, err = svc.Operation(ctx, rpcParams(t, map[string]any{"directory": dir}))
	if err != nil {
		t.Fatal(err)
	}
	decodeResult(t, got, &op)
	if op.InProgress {
		t.Fatalf("operation after abort = %+v", op)
	}
}

func TestReadRPCErrorCodes(t *testing.T) {
	rpcTestEnv(t)
	svc := newService(t)
	ctx := context.Background()
	dir := newRPCTestRepo(t)
	notRepo := t.TempDir()

	// Empty and malformed params.
	if _, err := svc.Status(ctx, nil); err == nil {
		t.Fatal("expected invalid_params for nil params")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if _, err := svc.Status(ctx, json.RawMessage(`not-json`)); err == nil {
		t.Fatal("expected invalid_params for malformed params")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if _, err := svc.Status(ctx, rpcParams(t, map[string]any{})); err == nil {
		t.Fatal("expected invalid_params for missing directory")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}

	// A non-repository directory is not_found with a stable reason.
	_, err := svc.Status(ctx, rpcParams(t, map[string]any{"directory": notRepo}))
	wantReason(t, err, protocol.CodeNotFound, protocol.GitReasonNotRepository)
	_, err = svc.Log(ctx, rpcParams(t, map[string]any{"directory": notRepo}))
	wantReason(t, err, protocol.CodeNotFound, protocol.GitReasonNotRepository)

	// Missing and escaping paths are invalid_params.
	if _, err := svc.Diff(ctx, rpcParams(t, map[string]any{"directory": dir})); err == nil {
		t.Fatal("expected path required")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if _, err := svc.Blame(ctx, rpcParams(t, map[string]any{"directory": dir})); err == nil {
		t.Fatal("expected path required for blame")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if _, err := svc.Blame(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "../outside.txt"})); err == nil {
		t.Fatal("expected escape rejection")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if _, err := svc.StashFiles(ctx, rpcParams(t, map[string]any{"directory": dir})); err == nil {
		t.Fatal("expected ref required")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}
	if _, err := svc.BranchesContaining(ctx, rpcParams(t, map[string]any{"directory": dir})); err == nil {
		t.Fatal("expected hash required")
	} else {
		wantCode(t, err, protocol.CodeInvalidParams)
	}

	// A missing file in a repository is a read error, never internal.
	_, err = svc.Blame(ctx, rpcParams(t, map[string]any{"directory": dir, "path": "missing.txt"}))
	if err == nil {
		t.Fatal("expected blame error for missing file")
	}
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code == protocol.CodeInternal {
		t.Fatalf("blame missing file error = %v", err)
	}
}

func TestReadRPCWrappersUseRepoRootAlias(t *testing.T) {
	dir := newRPCTestRepo(t)
	svc := newService(t)
	ctx := context.Background()
	sub := filepath.Join(dir, "nested", "dir")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	// RepositoryRoot alias and monorepo subdirectories resolve to the top level.
	got, err := svc.Log(ctx, rpcParams(t, map[string]any{"repository_root": sub}))
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Commits []struct{ Hash string }
	}
	decodeResult(t, got, &page)
	if len(page.Commits) != 1 {
		t.Fatalf("log from subdirectory = %+v", page)
	}

	// Status reports its root for callers that need to rebase paths.
	got, err = svc.Status(ctx, rpcParams(t, map[string]any{"directory": sub}))
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		RepositoryRoot string
		Branch         string
	}
	decodeResult(t, got, &status)
	if status.Branch != "main" || status.RepositoryRoot == "" {
		t.Fatalf("status from subdirectory = %+v", status)
	}
}
