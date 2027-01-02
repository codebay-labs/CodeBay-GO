package app

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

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
	api *settingsapi.Service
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
		result = map[string]any{"installed": map[string]string{"codex": "/remote/bin/codex"}}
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
	if !hasMachine || !hasHint || machine.X <= hint.X || machine.Y > hint.Y+hint.H {
		t.Fatalf("expected hint beside selector: %v %v", machine, hint)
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

func TestSettingsMachinePackageMirrorLocalAndRemote(tst *testing.T) {
	settingsTestHome(tst)
	dir, err := os.MkdirTemp("", "cbmirror")
	if err != nil {
		tst.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store := settings.Open(dir + "/settings.json")
	socket := dir + "/d.sock"
	srv, err := ipc.Listen(socket, agentScopeServer{
		api: settingsapi.New(store),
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
	a.openAgentSettingsFor("")
	tt := ui.NewTester(a.SettingsViewForRender(), 1060, 720)
	tt.Frame()
	if !tt.HasText(t("npm 镜像源", "npm Mirror")) {
		tst.Fatal("local package mirror control missing")
	}
	a.openAgentSettingsFor("orb")
	waitFor(tst, func() bool {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
		return !a.agentEditor.loading
	}, "remote settings timed out")
	tt.Frame()
	if err := tt.Click(t("选择 npm 镜像源", "Choose npm mirror")); err != nil {
		tst.Fatal(err)
	}
	tt.Advance(300 * time.Millisecond)
	if err := tt.Click(t("国内镜像", "China (npmmirror)")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if doc, err := store.Load(); err != nil || settingsString(doc.Values, "packageMirror", "mode") != "cn" {
		tst.Fatalf("remote packageMirror.mode=cn not saved: err=%v doc=%+v", err, doc.Values["packageMirror"])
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

func TestSettingsDefaultAgentSingleMachineControl(tst *testing.T) {
	settingsTestHome(tst)
	dir, err := os.MkdirTemp("", "cbagentdefault")
	if err != nil {
		tst.Fatal(err)
	}
	defer os.RemoveAll(dir)
	store := settings.Open(dir + "/settings.json")
	initial := map[string]any{"defaultSessionAgent": "claudeCode", "agents": []any{
		"codex", map[string]any{"isEnabled": true},
		"claudeCode", map[string]any{"isEnabled": true},
	}}
	if _, err := store.Patch(initial); err != nil {
		tst.Fatal(err)
	}
	socket := dir + "/d.sock"
	srv, err := ipc.Listen(socket, agentScopeServer{api: settingsapi.New(store)})
	if err != nil {
		tst.Fatal(err)
	}
	defer srv.Close()
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) { return dialDaemon(ctx, socket) })
	defer transport.closeAll()
	backend := &remoteBackend{host: "orb", transport: transport}
	backend.lastAlive.Store(time.Now().UnixNano())
	a := New()
	a.settingsLoadOnce()
	a.remotes = map[string]*remoteBackend{"orb": backend}
	a.projectList = []projects.Project{{ID: "local", Name: "Local"}, {ID: "r", Remote: "orb", Name: "Remote"}}
	a.activeProject = "local"
	tt := ui.NewTester(a.SettingsViewForRender(), 1060, 820)
	tt.Frame()
	label := t("默认 Agent", "Default Agent")
	if tt.HasText(label) {
		tst.Fatal("default Agent duplicated in General")
	}
	a.openAgentSettingsFor("orb")
	waitFor(tst, func() bool { a.stateMu.Lock(); defer a.stateMu.Unlock(); return !a.agentEditor.loading }, "remote detection")
	tt.Frame()
	if !tt.HasText(label) {
		tst.Fatal(tt.Texts())
	}
	tt.SetSystemMenus(true)
	clickChoice := func(current, target string) {
		tst.Helper()
		r, ok := tt.Find(current)
		if !ok {
			tst.Fatalf("missing default selection %s: %v", current, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		if err := tt.ChooseMenuItem(target); err != nil {
			tst.Fatalf("default selector menu %v: %v", tt.Menu(), err)
		}
		tt.Frame()
	}

	clickChoice("Claude Code", "Codex")
	doc, err := store.Load()
	if err != nil || settingsString(doc.Values, "defaultSessionAgent") != "codex" || settingsString(a.settingsValues, "defaultSessionAgent") == "codex" {
		tst.Fatalf("remote default did not stay remote: %v %v local=%v", err, doc.Values["defaultSessionAgent"], a.settingsValues["defaultSessionAgent"])
	}
	a.agentDetail = "codex"
	tt.Frame()
	if tt.HasText(t("设为默认", "Set as default")) || tt.HasText(label) {
		tst.Fatal("duplicated default control within Agent detail")
	}
	a.agentDetail = ""
	a.openAgentSettingsFor("")
	tt.Frame()
	// Enable Codex in the isolated local Settings fixture before choosing it.
	a.settingsWrite(initial, new(string))
	tt.Frame()
	clickChoice("Claude Code", "Codex")
	if settingsString(a.settingsValues, "defaultSessionAgent") != "codex" {
		tst.Fatal("local default not updated")
	}
}
