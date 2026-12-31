package gitapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/gitx"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type fixtureRemoteFS struct{ calls int }

func (f *fixtureRemoteFS) ReadDir(ctx context.Context, p string) ([]fs.DirEntry, error) {
	f.calls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.ReadDir(p)
}
func (f *fixtureRemoteFS) Stat(ctx context.Context, p string) (fs.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Stat(p)
}

func TestRemoteReadMethodsAgainstRealGitFixture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SSH command fixture")
	}
	dir := newRepo(t)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	remoteFS := &fixtureRemoteFS{}
	calls := 0
	svc := NewRemote(func(ctx context.Context, opts gitx.Options) (gitx.Output, error) {
		calls++
		argv, err := gitx.RemoteReadArguments(opts)
		if err != nil {
			return gitx.Output{}, err
		}
		cmd := exec.CommandContext(ctx, "git", argv...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
		var out, stderr bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &stderr
		err = cmd.Run()
		result := gitx.Output{Stdout: out.String(), Stderr: stderr.String()}
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				return result, err
			}
			result.Status = exit.ExitCode()
		}
		return result, nil
	}, remoteFS)
	methods := []struct {
		method   string
		extra    map[string]any
		contains string
	}{
		{protocol.MethodGitStatus, nil, "a.txt"},
		{protocol.MethodGitDiff, map[string]any{"path": "a.txt"}, "two"},
		{protocol.MethodGitDiff, map[string]any{"path": "new.txt", "area": "untracked"}, "new"},
		{protocol.MethodGitLog, map[string]any{"revision": "--all"}, "init"},
		{protocol.MethodGitGraph, nil, "init"},
		{protocol.MethodGitBlame, map[string]any{"path": "a.txt"}, "lines"},
		{protocol.MethodGitShow, map[string]any{"hash": "HEAD", "include_patch": true}, "init"},
		{protocol.MethodGitFileHistory, map[string]any{"path": "a.txt"}, "init"},
		{protocol.MethodGitFileAtHead, map[string]any{"path": filepath.Join(dir, "a.txt")}, "one"},
		{protocol.MethodGitUnpushed, nil, "init"},
		{protocol.MethodGitRemotes, nil, "remotes"},
		{protocol.MethodGitTags, nil, "tags"},
		{protocol.MethodGitCurrentBranch, nil, "branch"},
		{protocol.MethodBranchesList, map[string]any{"target": "HEAD"}, "branches"},
		{protocol.MethodGitBranchesContaining, map[string]any{"hash": "HEAD"}, "branches"},
		{protocol.MethodGitConflictVersions, map[string]any{"path": "a.txt"}, "a.txt"},
		{protocol.MethodWorkspacesList, nil, "worktrees"},
		{protocol.MethodGitRepos, nil, "repos"},
	}
	for _, tc := range methods {
		t.Run(tc.method+tc.contains, func(t *testing.T) {
			params := map[string]any{"directory": dir}
			for k, v := range tc.extra {
				params[k] = v
			}
			raw, _ := json.Marshal(params)
			result, handled, err := svc.ReadRemote(context.Background(), tc.method, raw)
			if !handled || err != nil {
				t.Fatalf("handled=%v err=%v", handled, err)
			}
			data, _ := json.Marshal(result)
			if !strings.Contains(string(data), tc.contains) {
				t.Fatalf("got %s expected %q", data, tc.contains)
			}
		})
	}
	if calls < 20 || remoteFS.calls != 1 {
		t.Fatalf("calls=%d fs=%d", calls, remoteFS.calls)
	}
}

func TestRemoteReadRejectsOptionsTraversalAndWrite(t *testing.T) {
	calls := 0
	svc := NewRemote(func(context.Context, gitx.Options) (gitx.Output, error) { calls++; return gitx.Output{}, nil }, nil)
	for _, method := range []string{protocol.MethodGitRun, protocol.MethodGitCommit, protocol.MethodGitOperation, protocol.MethodGitStashList} {
		_, handled, err := svc.ReadRemote(context.Background(), method, []byte(`{"directory":"/project"}`))
		if handled || err != nil {
			t.Fatalf("unexpected handling %s", method)
		}
	}
	for _, tc := range []struct{ method, raw string }{
		{protocol.MethodGitLog, `{"directory":"/project","revision":"--output=/tmp/unsafe"}`},
		{protocol.MethodBranchesList, `{"directory":"/project","target":"--delete"}`},
		{protocol.MethodGitDiff, `{"directory":"/project","commit":"--output=/tmp/unsafe","path":"a"}`},
		{protocol.MethodGitLog, `{"directory":"/project","paths":["a/../../outside"]}`},
	} {
		_, handled, err := svc.ReadRemote(context.Background(), tc.method, []byte(tc.raw))
		if !handled || err == nil {
			t.Fatalf("accepted %s", tc.raw)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid data reached transport: %d", calls)
	}
	// A non-existent remote directory is never inspected on the local machine.
	remoteErr := protocol.Errorf(protocol.CodeHostUnavailable, "fixture unavailable")
	svc = NewRemote(func(context.Context, gitx.Options) (gitx.Output, error) { return gitx.Output{}, remoteErr }, nil)
	_, handled, err := svc.ReadRemote(context.Background(), protocol.MethodGitCurrentBranch, []byte(`{"directory":"/project"}`))
	if !handled || !errors.Is(err, remoteErr) {
		t.Fatalf("host failure hidden: %v", err)
	}
}
