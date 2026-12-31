package daemoncmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// gitRPCMetaWant is the expected metadata of one git-family RPC.
type gitRPCMetaWant struct {
	scopes     []string
	mutating   bool
	idempotent bool
	hostRouted bool
	localOnly  bool
}

// gitRPCMethodMetas lists every Git read/write method registered by
// registerGitRPCs and the metadata each one must carry.
func gitRPCMethodMetas() map[string]gitRPCMetaWant {
	readGit := gitRPCMetaWant{scopes: []string{protocol.ScopeGitRead}, idempotent: true, hostRouted: true}
	readWorkspace := gitRPCMetaWant{scopes: []string{protocol.ScopeWorkspaceRead}, idempotent: true, hostRouted: true}
	writeGit := gitRPCMetaWant{scopes: []string{protocol.ScopeGitWrite}, mutating: true, hostRouted: true}
	local := gitRPCMetaWant{localOnly: true}

	methods := map[string]gitRPCMetaWant{}
	for _, method := range []string{
		protocol.MethodGitStatus,
		protocol.MethodGitDiff,
		protocol.MethodGitLog,
		protocol.MethodGitGraph,
		protocol.MethodGitBlame,
		protocol.MethodGitShow,
		protocol.MethodGitFileHistory,
		protocol.MethodGitFileAtHead,
		protocol.MethodGitUnpushed,
		protocol.MethodGitOperation,
		protocol.MethodGitRemotes,
		protocol.MethodGitStashList,
		protocol.MethodGitStashFiles,
		protocol.MethodGitTags,
		protocol.MethodGitCurrentBranch,
		protocol.MethodBranchesList,
		protocol.MethodGitBranchesContaining,
		protocol.MethodGitConflictVersions,
	} {
		methods[method] = readGit
	}
	for _, method := range []string{
		protocol.MethodGitRepos,
		protocol.MethodWorkspacesList,
	} {
		methods[method] = readWorkspace
	}
	for _, method := range []string{
		protocol.MethodGitStage,
		protocol.MethodGitUnstage,
		protocol.MethodGitCommit,
		protocol.MethodGitDiscardPlan,
		protocol.MethodGitCleanPlan,
		protocol.MethodGitPlanApply,
		protocol.MethodGitResetPlan,
		protocol.MethodGitRevertPlan,
		protocol.MethodGitUncommitPlan,
		protocol.MethodGitCherryPick,
		protocol.MethodGitRebaseInteractive,
		protocol.MethodGitOperationContinue,
		protocol.MethodGitOperationSkip,
		protocol.MethodGitOperationAbort,
		protocol.MethodGitStashPush,
		protocol.MethodGitStashPop,
		protocol.MethodGitStashApply,
		protocol.MethodGitStashDrop,
		protocol.MethodGitPush,
		protocol.MethodGitPull,
		protocol.MethodGitTagCreate,
		protocol.MethodGitTagDelete,
		protocol.MethodGitUpstreamSet,
		protocol.MethodGitConflictResolve,
		protocol.MethodGitStagePatch,
		protocol.MethodGitRevertPatch,
		protocol.MethodBranchesCreate,
		protocol.MethodBranchesCheckout,
		protocol.MethodBranchesRename,
		protocol.MethodBranchesFetch,
		protocol.MethodBranchesDeletePlan,
		protocol.MethodBranchesFastForward,
		protocol.MethodBranchesMerge,
		protocol.MethodBranchesRebase,
		protocol.MethodWorkspacesCreate,
		protocol.MethodWorkspacesRemovePlan,
		protocol.MethodWorkspacesPrune,
		protocol.MethodGitWorktreeGroupPlan,
		protocol.MethodGitWorktreeGroupRemovePlan,
		protocol.MethodGitWorktreeGroupRemoveApply,
	} {
		methods[method] = writeGit
	}
	methods[protocol.MethodGitRun] = local
	return methods
}

func TestGitRPCsRegisterExpectedMeta(t *testing.T) {
	h := newMetaTestHandler(t)
	if h.metaErr != nil {
		t.Fatalf("handler metadata error: %v", h.metaErr)
	}
	if err := h.rpc.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v, want nil", err)
	}

	expected := gitRPCMethodMetas()
	registered := make(map[string]struct{})
	for _, method := range h.rpc.Methods() {
		registered[method] = struct{}{}
	}

	// Every git-family method registered on the daemon must be declared in the
	// expected table: adding a new git.*/branches.*/workspaces.* method requires
	// updating its scope, mutating/idempotent pair and host-routing flag here.
	for method := range registered {
		family := strings.HasPrefix(method, "git.") ||
			strings.HasPrefix(method, "branches.") ||
			strings.HasPrefix(method, "workspaces.")
		if !family {
			continue
		}
		if _, ok := expected[method]; !ok {
			t.Errorf("git-family method %q is registered but missing from the expected metadata table", method)
		}
	}

	for method, want := range expected {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok {
			t.Errorf("method %q is not registered", method)
			continue
		}
		if !meta.Declared {
			t.Errorf("%s: Declared = false", method)
		}
		if !meta.Valid() {
			t.Errorf("%s: metadata is not valid: %+v", method, meta)
		}
		if meta.LocalOnly != want.localOnly {
			t.Errorf("%s: LocalOnly = %v, want %v", method, meta.LocalOnly, want.localOnly)
		}
		if meta.Public {
			t.Errorf("%s: Public = true, want false", method)
		}
		if meta.HostRoutable != want.hostRouted {
			t.Errorf("%s: HostRoutable = %v, want %v", method, meta.HostRoutable, want.hostRouted)
		}
		if meta.Mutating != want.mutating {
			t.Errorf("%s: Mutating = %v, want %v", method, meta.Mutating, want.mutating)
		}
		if meta.Idempotent != want.idempotent {
			t.Errorf("%s: Idempotent = %v, want %v", method, meta.Idempotent, want.idempotent)
		}
		gotScopes := append([]string(nil), meta.RequiredScopes...)
		sort.Strings(gotScopes)
		wantScopes := append([]string(nil), want.scopes...)
		sort.Strings(wantScopes)
		if !reflect.DeepEqual(gotScopes, wantScopes) {
			t.Errorf("%s: RequiredScopes = %v, want %v", method, gotScopes, wantScopes)
		}
		if len(meta.AnyOfScopes) != 0 {
			t.Errorf("%s: AnyOfScopes = %v, want none", method, meta.AnyOfScopes)
		}
	}
}

// hostRoutedGitCalls returns the fake remote calls that used method.
func hostRoutedGitCalls(env *hostsE2EEnv, method string) []fakeHostCall {
	var out []fakeHostCall
	for _, call := range env.fake.snapshotCalls() {
		if call.Method == method {
			out = append(out, call)
		}
	}
	return out
}

func decodeHostCallParams(t *testing.T, call fakeHostCall) map[string]any {
	t.Helper()
	var params map[string]any
	if err := json.Unmarshal(call.Params, &params); err != nil {
		t.Fatalf("decode forwarded %s params %s: %v", call.Method, call.Params, err)
	}
	return params
}

// newGitRPCTestRepo creates a small committed repository without depending on
// the developer's global git configuration or identity.
func newGitRPCTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGitRPCCommand(t, dir, "init", "-q")
	runGitRPCCommand(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	runGitRPCCommand(t, dir, "add", "a.txt")
	runGitRPCCommand(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func runGitRPCCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitRPCsHostRouteAndScopeMatrix(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	env := newHostsE2EEnv(t)
	repo := newGitRPCTestRepo(t)
	env.setMachineHosts(t, "devbox")
	local := localRPCContext()

	// A host-routed read for a known-but-disconnected host fails closed with
	// host_unavailable before reaching any handler.
	res := callTestRPC(t, env.h, local, protocol.MethodGitStatus, map[string]any{
		"host": "devbox", "directory": repo,
	})
	wantProtocolError(t, res, protocol.CodeHostUnavailable)
	if reason := hostUnavailableReason(t, res.Error); reason != "disconnected" {
		t.Fatalf("git.status before connect reason = %q, want disconnected", reason)
	}

	var connected protocol.HostStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "devbox"}, &connected)
	if !connected.Connected {
		t.Fatalf("hosts.connect = %+v, want connected", connected)
	}

	// Without a host parameter, or with an empty one, the call runs locally.
	var localStatus protocol.GitStatus
	mustCallTestRPC(t, env.h, local, protocol.MethodGitStatus, map[string]any{"directory": repo}, &localStatus)
	if localStatus.Branch != "main" || localStatus.RepositoryRoot == "" {
		t.Fatalf("local git.status = %+v, want branch main with repository root", localStatus)
	}
	emptyHostStatus := protocol.GitStatus{}
	mustCallTestRPC(t, env.h, local, protocol.MethodGitStatus, map[string]any{
		"host": "", "directory": repo,
	}, &emptyHostStatus)
	if emptyHostStatus.Branch != "main" {
		t.Fatalf("git.status with empty host = %+v, want local branch main", emptyHostStatus)
	}
	if calls := hostRoutedGitCalls(env, protocol.MethodGitStatus); len(calls) != 0 {
		t.Fatalf("local git.status was forwarded %d time(s)", len(calls))
	}

	// A non-string host is rejected by host routing before execution.
	res = callTestRPC(t, env.h, local, protocol.MethodGitStatus, map[string]any{
		"host": 42, "directory": repo,
	})
	wantProtocolError(t, res, protocol.CodeInvalidParams)

	// A non-empty host forwards the read with host stripped from the params.
	var remoteRead map[string]any
	mustCallTestRPC(t, env.h, local, protocol.MethodGitStatus, map[string]any{
		"host": "devbox", "directory": repo,
	}, &remoteRead)
	if remoteRead["ok"] != true {
		t.Fatalf("forwarded git.status result = %#v, want fake remote result", remoteRead)
	}
	statusCalls := hostRoutedGitCalls(env, protocol.MethodGitStatus)
	if len(statusCalls) != 1 {
		t.Fatalf("forwarded git.status calls = %d, want 1", len(statusCalls))
	}
	if params := decodeHostCallParams(t, statusCalls[0]); len(params) != 1 || params["directory"] != repo {
		t.Fatalf("forwarded git.status params = %v, want directory only (host stripped)", params)
	}

	// A non-empty host forwards a write under git:write.
	mustCallTestRPC(t, env.h, local, protocol.MethodGitStage, map[string]any{
		"host": "devbox", "directory": repo, "paths": []string{"a.txt"},
	}, nil)
	stageCalls := hostRoutedGitCalls(env, protocol.MethodGitStage)
	if len(stageCalls) != 1 {
		t.Fatalf("forwarded git.stage calls = %d, want 1", len(stageCalls))
	}
	if params := decodeHostCallParams(t, stageCalls[0]); params["directory"] != repo {
		t.Fatalf("forwarded git.stage params = %v", params)
	} else if _, ok := params["host"]; ok {
		t.Fatalf("forwarded git.stage params still contain host: %v", params)
	}

	// Paired devices start with the default mobile scopes, which never include
	// git:read/git:write; the call is refused before host forwarding.
	deviceID, defaultScopes := setupPairedHandler(t, env.h)
	defaultCtx := pairedRPCContext(deviceID, 1, defaultScopes...)
	before := len(hostRoutedGitCalls(env, protocol.MethodGitStatus))
	res = callTestRPC(t, env.h, defaultCtx, protocol.MethodGitStatus, map[string]any{
		"host": "devbox", "directory": repo,
	})
	wantProtocolError(t, res, protocol.CodeForbiddenScope)
	if after := len(hostRoutedGitCalls(env, protocol.MethodGitStatus)); after != before {
		t.Fatalf("forbidden paired git.status reached remote daemon (%d -> %d)", before, after)
	}

	// A paired device granted git:read may forward reads but not writes.
	device, err := env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeGitRead})
	if err != nil {
		t.Fatalf("setDeviceScopes(git:read): %v", err)
	}
	pairedRead := pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeGitRead)
	mustCallTestRPC(t, env.h, pairedRead, protocol.MethodGitStatus, map[string]any{
		"host": "devbox", "directory": repo,
	}, &remoteRead)
	if got := len(hostRoutedGitCalls(env, protocol.MethodGitStatus)); got != before+1 {
		t.Fatalf("paired git.status forwarded calls = %d, want %d", got, before+1)
	}
	stageBefore := len(hostRoutedGitCalls(env, protocol.MethodGitStage))
	res = callTestRPC(t, env.h, pairedRead, protocol.MethodGitStage, map[string]any{
		"host": "devbox", "directory": repo, "paths": []string{"a.txt"},
	})
	wantProtocolError(t, res, protocol.CodeForbiddenScope)
	if got := len(hostRoutedGitCalls(env, protocol.MethodGitStage)); got != stageBefore {
		t.Fatalf("paired git:read-only git.stage reached remote daemon (%d -> %d)", stageBefore, got)
	}

	// A paired device granted git:write may forward writes.
	device, err = env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeGitWrite})
	if err != nil {
		t.Fatalf("setDeviceScopes(git:write): %v", err)
	}
	pairedWrite := pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeGitWrite)
	mustCallTestRPC(t, env.h, pairedWrite, protocol.MethodGitStage, map[string]any{
		"host": "devbox", "directory": repo, "paths": []string{"a.txt"},
	}, nil)
	if got := len(hostRoutedGitCalls(env, protocol.MethodGitStage)); got != stageBefore+1 {
		t.Fatalf("paired git.stage forwarded calls = %d, want %d", got, stageBefore+1)
	}

	// git.repos and workspaces.list keep their workspace:read scope.
	repoBefore := len(hostRoutedGitCalls(env, protocol.MethodGitRepos))
	res = callTestRPC(t, env.h, pairedWrite, protocol.MethodGitRepos, map[string]any{
		"host": "devbox", "directory": repo,
	})
	wantProtocolError(t, res, protocol.CodeForbiddenScope)
	if got := len(hostRoutedGitCalls(env, protocol.MethodGitRepos)); got != repoBefore {
		t.Fatalf("paired git.repos without workspace:read reached remote daemon (%d -> %d)", repoBefore, got)
	}
	device, err = env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeWorkspaceRead})
	if err != nil {
		t.Fatalf("setDeviceScopes(workspace:read): %v", err)
	}
	pairedWorkspace := pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeWorkspaceRead)
	mustCallTestRPC(t, env.h, pairedWorkspace, protocol.MethodGitRepos, map[string]any{
		"host": "devbox", "directory": repo,
	}, nil)
	if got := len(hostRoutedGitCalls(env, protocol.MethodGitRepos)); got != repoBefore+1 {
		t.Fatalf("paired git.repos forwarded calls = %d, want %d", got, repoBefore+1)
	}
	// git.repos strips host as well.
	reposCalls := hostRoutedGitCalls(env, protocol.MethodGitRepos)
	if params := decodeHostCallParams(t, reposCalls[len(reposCalls)-1]); params["directory"] != repo {
		t.Fatalf("forwarded git.repos params = %v", params)
	} else if _, ok := params["host"]; ok {
		t.Fatalf("forwarded git.repos params still contain host: %v", params)
	}

	// git.run is local-only: paired devices are refused even when they hold
	// git:write, and a local caller's call never reaches the remote daemon.
	device, err = env.h.pairing.setDeviceScopes(deviceID, []string{protocol.ScopeGitWrite})
	if err != nil {
		t.Fatalf("setDeviceScopes(git:write): %v", err)
	}
	pairedWrite = pairedRPCContext(deviceID, device.ScopeRev, protocol.ScopeGitWrite)
	runParams := map[string]any{
		"host": "devbox", "Dir": repo, "Args": []string{"rev-parse", "--abbrev-ref", "HEAD"},
	}
	res = callTestRPC(t, env.h, pairedWrite, protocol.MethodGitRun, runParams)
	wantProtocolError(t, res, protocol.CodeLocalOnly)
	if calls := hostRoutedGitCalls(env, protocol.MethodGitRun); len(calls) != 0 {
		t.Fatalf("paired git.run was forwarded to remote daemon (%d calls)", len(calls))
	}

	// Local IPC keeps the legacy raw git.run working, with its PascalCase
	// request fields, and the host parameter is not consumed for it.
	var runOut protocol.GitRunOutput
	mustCallTestRPC(t, env.h, local, protocol.MethodGitRun, runParams, &runOut)
	if runOut.Status != 0 || strings.TrimSpace(runOut.Stdout) != "main" {
		t.Fatalf("local git.run = %+v (stderr %q), want main branch", runOut, runOut.Stderr)
	}
	if calls := hostRoutedGitCalls(env, protocol.MethodGitRun); len(calls) != 0 {
		t.Fatalf("local git.run was forwarded to remote daemon (%d calls)", len(calls))
	}
}

func TestForwardedGitWriteRetryKeepsIdempotencyKey(t *testing.T) {
	env := newHostsE2EEnv(t)
	env.setMachineHosts(t, "devbox")
	local := localRPCContext()
	mustCallTestRPC(t, env.h, local, protocol.MethodHostsConnect, map[string]any{"host": "devbox"}, nil)
	call := func(key string) {
		raw := fmt.Sprintf(`{"id":"write","method":"git.commit","idempotency_key":%q,"params":{"host":"devbox","directory":"/repo","message":"sample"}}`, key)
		if got := callHandlerRPC(t, env.h, local, raw); got.Error != nil {
			t.Fatal(got.Error)
		}
	}
	call("operation-one")
	call("operation-one")
	call("operation-two")
	rows := hostRoutedGitCalls(env, protocol.MethodGitCommit)
	if len(rows) != 3 || rows[0].Key == "" || rows[0].Key != rows[1].Key || rows[0].Key == rows[2].Key {
		t.Fatalf("wrong forwarded idempotency keys: %+v", rows)
	}
}
