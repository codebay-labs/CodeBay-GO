package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/agentsapi"
	"github.com/codebay-labs/codebay-go/internal/ai"
	"github.com/codebay-labs/codebay-go/internal/aiapi"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/diffnotesapi"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/filesapi"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/projectsapi"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/quota"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/sessionapi"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/settingsapi"
	"github.com/codebay-labs/codebay-go/internal/tabs"
	"github.com/codebay-labs/codebay-go/internal/tabsapi"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/codebay-labs/codebay-go/internal/workspaceapi"
)

// TestMain points every data-directory rule at a scratch directory so no app
// test can ever read or write the real user data tree, and installs an
// in-process daemon behind every RPC call.
func TestMain(m *testing.M) {
	originalTestHome = os.Getenv("HOME")
	home, err := os.MkdirTemp("", "codebay-app-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "app tests: temp home:", err)
		os.Exit(1)
	}
	_ = os.Setenv("HOME", home)
	_ = os.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg"))
	_ = os.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	localRPCFactory = testLocalRPCFactory
	code := m.Run()
	closeTestDaemons()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

var (
	// originalTestHome is the user's home before TestMain moved HOME to the
	// scratch directory; tests may look there for already-cached native
	// libraries instead of downloading them again.
	originalTestHome string

	testDaemonsMu sync.Mutex
	testDaemons   = map[string]*testDaemon{}
)

// testLocalRPCFactory returns the in-process daemon bound to the data
// directory currently selected by the environment.
func testLocalRPCFactory() (localRPCFunc, func()) {
	d := testDaemonForDataDir(paths.DataDir())
	return d.call, func() {}
}

func testDaemonForDataDir(dir string) *testDaemon {
	testDaemonsMu.Lock()
	defer testDaemonsMu.Unlock()
	if d, ok := testDaemons[dir]; ok {
		return d
	}
	d, err := newTestDaemon(dir)
	if err != nil {
		panic("app tests: open in-process daemon: " + err.Error())
	}
	testDaemons[dir] = d
	return d
}

func closeTestDaemons() {
	testDaemonsMu.Lock()
	defer testDaemonsMu.Unlock()
	for _, d := range testDaemons {
		if d.index != nil {
			_ = d.index.Close()
		}
		if d.dir != "" {
			_ = os.RemoveAll(d.dir)
		}
	}
	testDaemons = map[string]*testDaemon{}
}

// wireTestHostRoute installs a localRPCFn that mimics the daemon's host
// router: a non-empty host forwards the call over that host's injected
// transport, while an empty host reaches the in-process daemon. Tests that
// build an App literal with a fake remote backend call this so files.* keeps
// crossing the fake wire instead of falling through to the local daemon.
func wireTestHostRoute(a *App) {
	prev := a.localRPCFn
	a.localRPCFn = func(ctx context.Context, method string, params, out any) error {
		host := ""
		if m, ok := params.(map[string]any); ok {
			host, _ = m["host"].(string)
		}
		if host != "" {
			b := a.remoteBackendFor(host)
			if b == nil || b.transport == nil {
				return protocol.Errorf(protocol.CodeHostUnavailable, "host %q is not connected", host)
			}
			return b.transport.rpc(ctx, method, params, out)
		}
		if prev != nil {
			return prev(ctx, method, params, out)
		}
		fn, _ := testLocalRPCFactory()
		if fn == nil {
			return errLocalDaemonUnavailable
		}
		return fn(ctx, method, params, out)
	}
}

// testDaemon is a minimal in-process control plane registering the desktop
// local RPCs behind the real handlers and auth middleware.
type testDaemon struct {
	reg   *rpc.Registry
	index *indexdb.Store
	// dir holds the scratch index database. It lives outside the test's data
	// directory so tests that make that directory read-only can still run.
	dir string
	// quotaDir is the data directory used for the quota source store and RPC
	// stub state.
	quotaDir string
	// cache is the in-memory daemon-owned remote cache model.
	cache *testCacheStub

	quotaMu         sync.Mutex
	quotaSnaps      map[string]quota.SnapshotResult
	quotaCooldown   map[string]int
	quotaFetchErr   map[string]string
	quotaExtraHosts []string
	quotaCalls      []testQuotaCall
}

func newTestDaemon(dir string) (*testDaemon, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	indexDir, err := os.MkdirTemp("", "codebay-app-index-")
	if err != nil {
		return nil, err
	}
	index, err := indexdb.Open(filepath.Join(indexDir, "session-index.sqlite"))
	if err != nil {
		_ = os.RemoveAll(indexDir)
		return nil, err
	}
	reg := rpc.NewRegistry()
	reg.Use(rpc.AuthMiddleware(reg, nil))

	settingsAPI := settingsapi.New(settings.Open(paths.SettingsFile()))
	reg.RegisterWithMeta(protocol.MethodSettingsGet, rpc.LocalOnlyMeta(false, true), settingsAPI.Get)
	reg.RegisterWithMeta(protocol.MethodSettingsPatch, rpc.LocalOnlyMeta(true, false), settingsAPI.Patch)
	reg.RegisterWithMeta(protocol.MethodSettingsReplace, rpc.LocalOnlyMeta(true, false), settingsAPI.Replace)
	reg.RegisterWithMeta(settingsapi.MethodMarkMigrated, rpc.LocalOnlyMeta(true, true), settingsAPI.MarkMigrated)

	projectsAPI := projectsapi.New(projects.Open(paths.ProjectsFile()), index)
	reg.RegisterWithMeta(protocol.MethodProjectsList, rpc.ScopedMeta(false, true, protocol.ScopeWorkspaceRead), projectsAPI.List)
	reg.RegisterWithMeta(protocol.MethodProjectsAdd, rpc.LocalOnlyMeta(true, false), projectsAPI.Add)
	reg.RegisterWithMeta(protocol.MethodProjectsRemove, rpc.LocalOnlyMeta(true, false), projectsAPI.Remove)
	reg.RegisterWithMeta(protocol.MethodProjectsRename, rpc.LocalOnlyMeta(true, false), projectsAPI.Rename)
	reg.RegisterWithMeta(protocol.MethodProjectsRelocate, rpc.LocalOnlyMeta(true, false), projectsAPI.Relocate)
	reg.RegisterWithMeta(protocol.MethodProjectsTouch, rpc.LocalOnlyMeta(true, true), projectsAPI.Touch)
	reg.RegisterWithMeta(protocol.MethodProjectsSetGroup, rpc.LocalOnlyMeta(true, false), projectsAPI.SetGroupPath)
	reg.RegisterWithMeta(protocol.MethodProjectsSetRemote, rpc.LocalOnlyMeta(true, false), projectsAPI.SetRemote)
	reg.RegisterWithMeta(protocol.MethodProjectsSetSharing, rpc.LocalOnlyMeta(true, false), projectsAPI.SetSharing)
	reg.RegisterWithMeta(protocol.MethodProjectsSetGitRepos, rpc.LocalOnlyMeta(true, false), projectsAPI.SetGitRepos)

	tabsAPI := tabsapi.New(tabs.Open(paths.TerminalTabsFile()))
	reg.RegisterWithMeta(protocol.MethodTabsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), tabsAPI.List)
	reg.RegisterWithMeta(protocol.MethodTabsSave, rpc.LocalOnlyMeta(true, true), tabsAPI.Save)
	reg.RegisterWithMeta(protocol.MethodTabsReorder, rpc.LocalOnlyMeta(true, true), tabsAPI.Reorder)
	reg.RegisterWithMeta(protocol.MethodTabsRemoveWorkspace, rpc.LocalOnlyMeta(true, true), tabsAPI.RemoveWorkspace)

	workspaceAPI := workspaceapi.New(workspace.Open(paths.WorkspaceFile()))
	reg.RegisterWithMeta(protocol.MethodWorkspaceGet, rpc.LocalOnlyMeta(false, true), workspaceAPI.Get)
	reg.RegisterWithMeta(protocol.MethodWorkspaceSave, rpc.LocalOnlyMeta(true, true), workspaceAPI.Save)

	diffnotesAPI := diffnotesapi.New(diffnotes.Open(paths.DiffNotesFile()))
	reg.RegisterWithMeta(protocol.MethodDiffnotesList, rpc.LocalOnlyMeta(false, true), diffnotesAPI.List)
	reg.RegisterWithMeta(protocol.MethodDiffnotesAdd, rpc.LocalOnlyMeta(true, false), diffnotesAPI.Add)
	reg.RegisterWithMeta(protocol.MethodDiffnotesDelete, rpc.LocalOnlyMeta(true, false), diffnotesAPI.Delete)
	reg.RegisterWithMeta(protocol.MethodDiffnotesClear, rpc.LocalOnlyMeta(true, true), diffnotesAPI.Clear)

	sessionsAPI := sessionapi.New(index)
	reg.RegisterWithMeta(protocol.MethodSessionsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessionsAPI.List)
	reg.RegisterWithMeta(protocol.MethodSessionsSearch, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessionsAPI.Search)
	reg.RegisterWithMeta(protocol.MethodSessionsArchive, rpc.ScopedMeta(true, true, protocol.ScopeRuntimeControl), sessionsAPI.Archive)
	reg.RegisterWithMeta("index.status", rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), sessionsAPI.Status)

	agentsAPI := agentsapi.New(index)
	reg.RegisterWithMeta(protocol.MethodAgentsList, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agentsAPI.Kinds)
	reg.RegisterWithMeta(protocol.MethodAgentsScan, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agentsAPI.Scan)
	reg.RegisterWithMeta(protocol.MethodAgentsResolve, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead), agentsAPI.Resolve)

	registerTestFilesAndGitRPCs(reg)

	d := &testDaemon{reg: reg, index: index, dir: indexDir, quotaDir: dir}
	d.cache = newTestCacheStub()
	d.registerCache(reg)
	d.registerQuota(reg)
	registerTestAI(reg, dir)
	registerTestBili(reg)
	if err := reg.ValidateAllMeta(); err != nil {
		_ = os.RemoveAll(indexDir)
		return nil, err
	}
	return d, nil
}

// registerTestBili registers the daemon's bili.* RPCs with a deterministic
// unavailable runtime so UI tests do not depend on the host's Node.js setup.
func registerTestBili(reg *rpc.Registry) {
	reg.RegisterWithMeta(protocol.MethodBiliStatus, rpc.ScopedMeta(false, true, protocol.ScopeRuntimeRead),
		func(context.Context, json.RawMessage) (any, error) {
			return bilicontext.Status{}, nil
		})
	reg.RegisterWithMeta(protocol.MethodBiliInstall, rpc.LocalOnlyMeta(true, false),
		func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{
				"status": bilicontext.Status{Ready: true, NodeInstalled: true, BiliInstalled: true},
				"logs":   []string{},
			}, nil
		})
}

// registerTestAI registers the daemon's ai.* RPCs with a key store rooted in
// the test's data directory, so each isolated test owns its API key.
func registerTestAI(reg *rpc.Registry, dataDir string) {
	aiService := aiapi.New()
	aiService.KeyStoreFor(ai.KeyStoreIn(dataDir))
	reg.RegisterWithMeta(protocol.MethodAIComplete, rpc.LocalOnlyMeta(true, false), aiService.Complete)
	reg.RegisterWithMeta(protocol.MethodAIKeyStatus, rpc.LocalOnlyMeta(false, true), aiService.KeyStatus)
	reg.RegisterWithMeta(protocol.MethodAIKeySet, rpc.LocalOnlyMeta(true, true), aiService.KeySet)
	reg.RegisterWithMeta(protocol.MethodAICompletion, rpc.LocalOnlyMeta(true, false), aiService.Completion)
	reg.RegisterWithMeta(protocol.MethodAIInlineEdit, rpc.LocalOnlyMeta(true, false), aiService.InlineEdit)
}

func (d *testDaemon) call(ctx context.Context, method string, params, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var raw json.RawMessage
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = encoded
	}
	payload, err := json.Marshal(protocol.Request{ID: json.RawMessage("1"), Method: method, Params: raw})
	if err != nil {
		return err
	}
	local := protocol.WithCaller(ctx, &protocol.CallerContext{Kind: protocol.CallerLocalIPC})
	respBytes := d.reg.Handle(local, payload)
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *protocol.Error `json:"error"`
	}
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out == nil || len(resp.Result) == 0 {
		return nil
	}
	return json.Unmarshal(resp.Result, out)
}

// mustPatchTestSettings writes a settings patch through the app's daemon link
// and installs the returned tree, mirroring what the UI does after an edit.
func mustPatchTestSettings(t *testing.T, a *App, patch map[string]any) map[string]any {
	t.Helper()
	values, err := a.patchSettingsNow(patch)
	if err != nil {
		t.Fatalf("patch settings: %v", err)
	}
	a.setSettingsValues(values)
	return values
}

// loadTestSettings reads the settings file the in-process daemon writes.
func loadTestSettings(t *testing.T) map[string]any {
	t.Helper()
	doc, err := settings.Open(paths.SettingsFile()).Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	return doc.Values
}

// loadTestTabs reads the terminal tab strips the in-process daemon writes.
func loadTestTabs(t *testing.T) tabs.Strips {
	t.Helper()
	strips, err := tabs.Open(paths.TerminalTabsFile()).Load()
	if err != nil {
		t.Fatalf("load tabs: %v", err)
	}
	return strips
}

// addTestProject seeds one project in the data directory's projects file.
func addTestProject(t *testing.T, p projects.Project) {
	t.Helper()
	if err := projects.Open(paths.ProjectsFile()).Add(p); err != nil {
		t.Fatalf("add project: %v", err)
	}
}

// isolateDaemonData points this test at a fresh data directory and returns its
// in-process daemon. Tests that construct an App without New or need to seed
// files before the daemon opens its stores use this.
func isolateDaemonData(t *testing.T) *testDaemon {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	return testDaemonForDataDir(dir)
}

// wireTestRPC binds a manually constructed App to the in-process daemon for
// the test's current data directory.
func wireTestRPC(t *testing.T, a *App) *testDaemon {
	t.Helper()
	d := testDaemonForDataDir(paths.DataDir())
	a.localRPCFn = d.call
	if a.remoteCache == nil {
		a.remoteCache = newDaemonCache(a)
	}
	return d
}

// registerTestFilesAndGitRPCs wires the daemon's real files.* and git.* services
// into reg. Both the full test daemon and the channels fixture use it: the app
// reads and writes every file through these RPCs, so any in-process daemon an
// App is pointed at must serve them.
func registerTestFilesAndGitRPCs(reg *rpc.Registry) {
	filesapi.RegisterDesktop(reg)
	filesAPI := filesapi.New(files.New())
	reg.RegisterWithMeta(protocol.MethodFilesList, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.List)
	reg.RegisterWithMeta(protocol.MethodFilesListDir, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.ListDir)
	reg.RegisterWithMeta(protocol.MethodFilesSearch, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Search)
	reg.RegisterWithMeta(protocol.MethodFilesRead, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Read)
	reg.RegisterWithMeta(protocol.MethodFilesWrite, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Write)
	reg.RegisterWithMeta(protocol.MethodFilesStat, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Stat)
	reg.RegisterWithMeta(protocol.MethodFilesRemove, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Remove)
	reg.RegisterWithMeta(protocol.MethodFilesRename, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Rename)
	reg.RegisterWithMeta(protocol.MethodFilesMkdir, rpc.ScopedMeta(true, true, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Mkdir)
	reg.RegisterWithMeta(protocol.MethodFilesCopy, rpc.ScopedMeta(true, false, protocol.ScopeFilesWrite).HostRouted(), filesAPI.Copy)
	reg.RegisterWithMeta(protocol.MethodFilesPreview, rpc.ScopedMeta(false, true, protocol.ScopeFilesRead).HostRouted(), filesAPI.Preview)

	registerTestGitRPCs(reg)
}
