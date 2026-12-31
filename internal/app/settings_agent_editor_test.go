package app

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/settingsapi"
	"github.com/egoist/mygo/ui"
)

func TestAgentSettingsSharedByMachine(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.projectList = []projects.Project{{ID: "one"}, {ID: "two"}, {ID: "remote", Remote: "orb"}}
	old := map[string]any{"agents": []any{"codex", map[string]any{"isEnabled": false, "executablePath": "/old/codex"}}}
	a.settingsValues = map[string]any{"projectAgentSettings": map[string]any{"one": old}, "defaultSessionAgent": "codex", "agents": []any{"codex", map[string]any{"isEnabled": true, "executablePath": "/local/codex"}}}
	a.remotes = map[string]*remoteBackend{"orb": {settings: map[string]any{"defaultSessionAgent": "claudeCode", "agents": []any{"claudeCode", map[string]any{"isEnabled": true, "executablePath": "/srv/claude"}}}}}
	for _, pr := range a.projectList {
		a.activeProject = pr.ID
		kind, path := "codex", "/local/codex"
		if pr.Remote != "" {
			kind, path = "claudeCode", "/srv/claude"
		}
		if a.draftAgentKind() != kind || !a.agentEnabledFor(pr, kind) || a.agentSettingsFor(pr, kind).ExecutablePath != path {
			t.Fatalf("project %s did not use its machine settings", pr.ID)
		}
	}
}

type agentScopeServer struct {
	api         *settingsapi.Service
	biliReady   bool
	biliInstall func(opts bilicontext.InstallOptions) bilicontext.Status
}

func (f agentScopeServer) Handle(conn string, frame ipc.Frame) ([]ipc.Frame, error) {
	if frame.Type != ipc.TypeRPC {
		return filesFake{}.Handle(conn, frame)
	}
	var req protocol.Request
	if err := json.Unmarshal(frame.Payload, &req); err != nil {
		return nil, err
	}
	var result any
	var err error
	switch req.Method {
	case protocol.MethodSettingsGet:
		result, err = f.api.Get(context.Background(), req.Params)
	case protocol.MethodSettingsPatch:
		result, err = f.api.Patch(context.Background(), req.Params)
	case protocol.MethodAgentsList:
		st := bilicontext.Status{Ready: f.biliReady, NodeInstalled: f.biliReady, BiliInstalled: f.biliReady}
		result = map[string]any{"installed": map[string]string{"codex": "/remote/bin/codex"}, "bili": st}
	case protocol.MethodBiliStatus:
		result = bilicontext.Status{Ready: f.biliReady, NodeInstalled: f.biliReady, BiliInstalled: f.biliReady}
	case protocol.MethodBiliInstall:
		var opts bilicontext.InstallOptions
		_ = json.Unmarshal(req.Params, &opts)
		var st bilicontext.Status
		if f.biliInstall != nil {
			st = f.biliInstall(opts)
		} else {
			st = bilicontext.Status{Ready: true, NodeInstalled: true, NodeVersion: "v22.14.0", BiliInstalled: true, BiliVersion: "0.1.219"}
		}
		result = map[string]any{"status": st, "logs": []string{"installed"}}
	}
	if err != nil {
		return nil, err
	}
	return []ipc.Frame{{Type: ipc.TypeRPC, Payload: protocol.EncodeResponse(req.ID, result, nil)}}, nil
}

func TestAgentSettingsIndependentRemote(t *testing.T) {
	settingsTestHome(t)
	dir, err := os.MkdirTemp("", "cbag")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store := settings.Open(dir + "/settings.json")
	socket := dir + "/d.sock"
	server, err := ipc.Listen(socket, agentScopeServer{api: settingsapi.New(store)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) })
	defer transport.closeAll()
	b := &remoteBackend{host: "orb", transport: transport}
	b.lastAlive.Store(time.Now().UnixNano())
	a := New()
	a.settingsLoadOnce()
	a.remotes = map[string]*remoteBackend{"orb": b}
	a.projectList = []projects.Project{{ID: "local", Name: "Local"}, {ID: "r", Remote: "orb", Name: "Remote"}}
	a.activeProject = "local"
	a.openAgentSettingsFor("orb")
	waitFor(t, func() bool { a.stateMu.Lock(); defer a.stateMu.Unlock(); return !a.agentEditor.loading }, "remote detection timed out")
	if a.editorInstalls()["codex"] != "/remote/bin/codex" || a.agentEditor.failure != "" {
		t.Fatalf("remote detection: %+v", a.agentEditor)
	}
	tt := ui.NewTester(a.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	if !tt.HasText("/remote/bin/codex") {
		t.Fatalf("missing remote path: %v", tt.Texts())
	}
	if err := tt.Click("Codex"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	doc, err := store.Load()
	if err != nil || !agentEnabledIn(doc.Values, "codex") || a.agentEnabled("codex") || a.activeProject != "local" {
		t.Fatalf("wrong save destination: %v", err)
	}
	for _, label := range []string{"切换机器", "本机"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
	}
	tt.Frame()
	if tt.HasText("/remote/bin/codex") || !tt.HasText("本机") {
		t.Fatal("stale remote settings after switching back")
	}
}

func TestAgentSettingsDefaultLocalOnEntry(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.projectList = []projects.Project{{ID: "r", Remote: "orb", Name: "Remote"}, {ID: "p", Name: "Local project"}}
	a.activeProject = "r"
	a.openAgentSettings()
	tt := ui.NewTester(a.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	checkLocal := func() {
		t.Helper()
		if !tt.HasText("此处的设置适用于这台机器上的所有项目。") || tt.HasText("机器：") || !tt.HasText("本机") || tt.HasText("机器默认配置") || tt.HasText("独立配置") || a.agentEditor.host != "" || a.activeProject != "r" {
			t.Fatalf("expected local defaults without changing the active project: %v", tt.Texts())
		}
	}
	machine, hasMachine := tt.Find("切换机器")
	hint, hasHint := tt.Find("此处的设置适用于这台机器上的所有项目。")
	if !hasMachine || !hasHint || machine.Y+machine.H > hint.Y {
		t.Fatalf("expected hint below selector: %v %v", machine, hint)
	}
	if err := tt.Click("切换机器"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	var matched bool
	for _, node := range tt.AccessAll() {
		if node.Role == ui.RoleMenu {
			matched = true
			if node.Bounds.X != machine.X || node.Bounds.W != machine.W {
				t.Fatalf("menu %v does not match selector %v", node.Bounds, machine)
			}
		}
	}
	if !matched || !tt.HasText("orb") {
		t.Fatalf("missing machine popup: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(300 * time.Millisecond)
	if tt.HasText("orb") {
		t.Fatal("popup stayed open")
	}
	checkLocal()
	a.agentEditor = agentEditorState{host: "orb"}
	for _, label := range []string{"通用", "Agents"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	checkLocal()
	a.agentEditor = agentEditorState{host: "orb"}
	a.settingsOpen = false
	a.openSettings()
	tt.Frame()
	checkLocal()
}

func TestSettingsMachineBiliInstallLocalAndRemote(tst *testing.T) {
	settingsTestHome(tst)
	dir, err := os.MkdirTemp("", "cbbili")
	if err != nil {
		tst.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store := settings.Open(dir + "/settings.json")
	socket := dir + "/d.sock"
	var remoteInstalls int
	var lastRemoteMirror bilicontext.MirrorConfig
	srv, err := ipc.Listen(socket, agentScopeServer{
		api: settingsapi.New(store),
		biliInstall: func(opts bilicontext.InstallOptions) bilicontext.Status {
			remoteInstalls++
			lastRemoteMirror = opts.Mirror
			return bilicontext.Status{
				Ready:         true,
				NodeInstalled: true,
				NodeVersion:   "v22.14.0",
				BiliInstalled: true,
				BiliVersion:   "0.1.219",
			}
		},
	})
	if err != nil {
		tst.Fatal(err)
	}
	defer srv.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) })
	defer transport.closeAll()
	b := &remoteBackend{host: "orb", transport: transport}
	b.lastAlive.Store(time.Now().UnixNano())

	a := New()
	a.settingsLoadOnce()
	a.remotes = map[string]*remoteBackend{"orb": b}
	a.projectList = []projects.Project{{ID: "local", Name: "Local"}, {ID: "r", Remote: "orb", Name: "Remote"}}
	a.activeProject = "local"
	var localInstalls int
	a.biliHosts = map[string]*biliHostState{
		"": {loaded: true, status: bilicontext.Status{Ready: false}},
	}
	a.biliLocalInst = func(context.Context, []string, bilicontext.ProgressFn) (bilicontext.Status, error) {
		localInstalls++
		return bilicontext.Status{
			Ready:         true,
			NodeInstalled: true,
			NodeVersion:   "v22.14.0",
			BiliInstalled: true,
			BiliVersion:   "0.1.219",
		}, nil
	}

	a.openAgentSettingsFor("")
	tt := ui.NewTester(a.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	if !tt.HasText(t("未安装", "Not installed")) || !tt.HasText(t("安装到本机", "Install locally")) {
		tst.Fatalf("expected local bili card to show not installed: %v", tt.Texts())
	}
	if err := tt.Click(t("安装到本机", "Install locally")); err != nil {
		tst.Fatal(err)
	}
	waitFor(tst, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return a.biliHostReady("")
	}, "local bili install timed out")
	tt.Frame()
	if localInstalls != 1 || !tt.HasText(t("已安装", "Installed")) || !tt.HasText("Node v22.14.0 · billion-context 0.1.219") {
		tst.Fatalf("local bili install did not update UI: count=%d texts=%v", localInstalls, tt.Texts())
	}

	// Switch to remote machine "orb" and install via MethodBiliInstall RPC.
	a.openAgentSettingsFor("orb")
	waitFor(tst, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return !a.agentEditor.loading && a.biliHostStateFor("orb").loaded
	}, "remote bili status timed out")
	tt.Frame()
	if !tt.HasText(t("安装到远端机器", "Install on remote")) {
		tst.Fatalf("expected remote install button: %v", tt.Texts())
	}
	if err := tt.Click(t("国内镜像", "China (npmmirror)")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if doc, err := store.Load(); err != nil || bilicontext.MirrorConfigFromValues(doc.Values).Mode != bilicontext.MirrorCN {
		tst.Fatalf("remote packageMirror.mode=cn not saved: err=%v doc=%+v", err, doc.Values["packageMirror"])
	}
	if err := tt.Click(t("安装到远端机器", "Install on remote")); err != nil {
		tst.Fatal(err)
	}
	waitFor(tst, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return a.biliHostReady("orb")
	}, "remote bili install timed out")
	tt.Frame()
	if remoteInstalls != 1 || lastRemoteMirror.Mode != bilicontext.MirrorCN || !tt.HasText(t("已安装", "Installed")) || !tt.HasText("Node v22.14.0 · billion-context 0.1.219") {
		tst.Fatalf("remote bili install did not update UI or forward mirror: count=%d mirror=%+v texts=%v", remoteInstalls, lastRemoteMirror, tt.Texts())
	}
}

func TestLocalAgentInstallsUseDaemonRPC(t *testing.T) {
	a := &App{}
	var called bool
	a.SetLocalRPC(func(_ context.Context, method string, params, out any) error {
		if method != protocol.MethodAgentsList {
			t.Fatalf("method: %s", method)
		}
		called = true
		return json.Unmarshal([]byte(`{"installed":{"codex":"/test/bin/codex"}}`), out)
	})
	got, err := a.settingsAgentInstalls(nil)
	if err != nil || !called || got["codex"] != "/test/bin/codex" {
		t.Fatalf("installs = %v, called = %v, err = %v", got, called, err)
	}
}
