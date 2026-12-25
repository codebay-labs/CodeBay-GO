package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/remotecache"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// TestProjectSettingsCommit proves the one settings dialog round-trips: it
// prefills from the project, committing writes name/host/path/sharing back,
// switching sharing off keeps the folder but clears the flag, and the dialog
// state clears so the next open starts fresh.
func TestProjectSettingsCommit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	a := &App{
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		started:       true,
		activeProject: "p2", // not the edited project: no rescan or ssh here
	}
	p := projects.Project{ID: "p1", Name: "srv", Path: "/home/u/old", Remote: "oldhost"}
	if err := a.projectsStore.Add(p); err != nil {
		t.Fatal(err)
	}
	a.projectList = []projects.Project{p}
	a.beginProjectSettings(p)
	st := a.uiSt()
	if st.settingsID != "p1" || st.setName != "srv" || st.setHost != "oldhost" || st.setPath != "/home/u/old" || st.setShared {
		t.Fatalf("dialog not prefilled: %+v", st)
	}
	// .invalid resolves nowhere, so the mount goroutine commit kicks off fails
	// fast; waiting for it here keeps its ssh calls out of later tests' PATH stub.
	st.setName, st.setHost, st.setPath = "srv2", "newhost.invalid:2222", "/home/u/new"
	mirrorDir := filepath.Join(dir, "mirror")
	if err := os.MkdirAll(mirrorDir, 0755); err != nil {
		t.Fatal(err)
	}
	st.setShared, st.setMirror = true, mirrorDir
	if !a.commitProjectSettings() {
		t.Fatalf("commitProjectSettings refused: %s", a.err)
	}
	got, ok := a.project("p1")
	if !ok || got.Name != "srv2" || got.Remote != "newhost.invalid:2222" || got.Path != "/home/u/new" || !got.Shared || got.LocalMirror != mirrorDir {
		t.Fatalf("edit not saved: %+v", got)
	}
	if st.settingsID != "" {
		t.Fatalf("dialog state left open: %+v", st)
	}
	a.beginProjectSettings(got)
	st.setShared = false
	if !a.commitProjectSettings() {
		t.Fatalf("switching sharing off refused: %s", a.err)
	}
	got, _ = a.project("p1")
	if got.Shared || got.LocalMirror != mirrorDir {
		t.Fatalf("switching off must unmount but keep the folder: %+v", got)
	}
}

// TestProjectSettingsDialogRenders frames the dialog with sharing off and on,
// so a layout panic in the switch row or the mirror field fails here.
func TestProjectSettingsDialogRenders(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	mirrorDir := filepath.Join(dir, "mirror")
	if err := os.MkdirAll(mirrorDir, 0755); err != nil {
		t.Fatal(err)
	}
	a := &App{
		projectList:   []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/proj", Remote: "host", Shared: true, LocalMirror: mirrorDir}},
		sessions:      map[string][]agentsession.AgentSession{},
		expanded:      map[string]bool{},
		loading:       map[string]bool{},
		panels:        map[string]*panelData{},
		appearance:    "system",
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		started:       true,
	}
	a.runs = NewSessions(a.post, a.terminalOptions)
	a.palette = PaletteFor(a.appearance, false)
	a.beginProjectSettings(a.projectList[0])
	tt := ui.NewTester(a.View, 1000, 800)
	tt.Frame()
	if joined := strings.Join(tt.Texts(), "\n"); !strings.Contains(joined, "重新挂载") || !strings.Contains(joined, "共享目录") {
		t.Fatalf("shared status not rendered: %s", joined)
	}
	a.uiSt().setShared = true
	tt.Frame()
	if !a.uiSt().setShared {
		t.Fatal("sharing switch did not stay on")
	}
}

// TestAddRemoteProjectUsesTheSettingsForm proves the add dialog commits the
// same field set as the settings dialog: name falls back to the server folder,
// sharing set at add time lands on the project, and a relative Mac folder is
// refused exactly as the settings dialog refuses it.
func TestAddRemoteProjectUsesTheSettingsForm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	settingsTestHome(t)
	a := New()
	// Own ssh stub: focusing the new remote project boots scan/history/mount
	// goroutines; they must finish inside this test, or their execs land in the
	// next test's PATH stub and pollute its log.
	logPath := filepath.Join(dir, "ssh.log")
	script := "#!/bin/sh\nprintf '%s\n' \"$*\" >> '" + logPath + "'\necho CODEBAY_SSH_DONE\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	st := a.uiSt()
	st.setHost, st.setPath = "addhost.invalid", "/home/u/proj"
	mirrorDir := filepath.Join(t.TempDir(), "mirror")
	if err := os.MkdirAll(mirrorDir, 0755); err != nil {
		t.Fatal(err)
	}
	st.setShared, st.setMirror = true, mirrorDir
	// post takes stateMu, serializing against the load goroutine's own post:
	// without a window the two would write the loading map concurrently.
	a.post(func() { a.commitRemoteProject() })
	// Retries sleep 300ms between execs; two silent seconds mean every boot
	// goroutine has finished and none can leak into the next test.
	last, stable := -1, 0
	for i := 0; i < 400 && stable < 100; i++ {
		raw, _ := os.ReadFile(logPath)
		n := 0
		if len(raw) > 0 {
			n = len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
		}
		if n == last {
			stable++
		} else {
			stable, last = 0, n
		}
		time.Sleep(20 * time.Millisecond)
	}
	if stable < 100 {
		t.Fatal("remote boot goroutines still running; they would leak ssh into later tests")
	}
	if len(a.projectList) != 1 {
		t.Fatalf("project not added: %+v", a.projectList)
	}
	got := a.projectList[0]
	if got.Name != "proj" || got.Remote != "addhost.invalid" || !got.Shared || got.LocalMirror != mirrorDir {
		t.Fatalf("add did not carry the form: %+v", got)
	}
	// sharing with a relative Mac folder must refuse, as the settings dialog does
	st.setHost, st.setPath = "addhost.invalid", "/home/u/other"
	st.setShared, st.setMirror = true, "relative/mirror"
	a.post(func() { a.commitRemoteProject() })
	if a.err == "" || len(a.projectList) != 1 {
		t.Fatalf("relative mirror accepted: err=%q n=%d", a.err, len(a.projectList))
	}
	// Adding the same remote location again refuses instead of silently
	// focusing the existing project and dropping what the form asked for.
	st.setHost, st.setPath, st.setShared, st.setMirror = "addhost.invalid", "/home/u/proj", false, ""
	a.post(func() { a.commitRemoteProject() })
	if len(a.projectList) != 1 || !strings.Contains(a.err, "已存在") {
		t.Fatalf("duplicate remote location accepted: err=%q n=%d", a.err, len(a.projectList))
	}
	// An explicitly typed duplicate name is refused too.
	st.setHost, st.setPath, st.setName = "addhost.invalid", "/home/u/third", "proj"
	a.post(func() { a.commitRemoteProject() })
	if len(a.projectList) != 1 || !strings.Contains(a.err, "同名") {
		t.Fatalf("duplicate remote name accepted: err=%q n=%d", a.err, len(a.projectList))
	}
}

// TestProjectNamesAndLocationsStayUnique covers default-name suffixing and
// rejecting a rename/location that collides with another project.
func TestProjectNamesAndLocationsStayUnique(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	settingsTestHome(t)
	a := &App{
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		started:       true,
		activeProject: "p3",
	}
	p1 := projects.Project{ID: "p2", Name: "api", Path: "/home/u/api", Remote: "host"}
	p2 := projects.Project{ID: "p3", Name: "api-2", Path: "/home/u/other", Remote: "host"}
	p3 := projects.Project{ID: "p4", Name: "web", Path: "/home/u/web", Remote: "other"}
	for _, p := range []projects.Project{p1, p2, p3} {
		if err := a.projectsStore.Add(p); err != nil {
			t.Fatal(err)
		}
	}
	a.projectList = []projects.Project{p1, p2, p3}

	if got := a.uniqueProjectName("api", ""); got != "api-3" {
		t.Fatalf("uniqueProjectName = %q, want api-3", got)
	}
	if got := a.uniqueProjectName("API", "p2"); got != "API" {
		t.Fatalf("uniqueProjectName excluding self = %q, want API", got)
	}

	a.beginProjectSettings(p1)
	st := a.uiSt()
	st.setName = "API-2"
	if a.commitProjectSettings() {
		t.Fatal("settings accepted a duplicate name")
	}
	if st.settingsID != "p2" || !strings.Contains(a.err, "同名") {
		t.Fatalf("duplicate name state: id=%q err=%q", st.settingsID, a.err)
	}
	st.setName = "api"
	st.setHost, st.setPath = "other", "/home/u/web"
	if a.commitProjectSettings() {
		t.Fatal("settings accepted a duplicate remote location")
	}
	if st.settingsID != "p2" || !strings.Contains(a.err, "已存在") {
		t.Fatalf("duplicate location state: id=%q err=%q", st.settingsID, a.err)
	}
}

// TestProjectSettingsPathChangeResetsSessionsAndCaches proves changing only a
// remote project's directory (same SSH host) clears cached sessions, scan
// state, panels, remote cache and schedules a replacement scan for the new path.
func TestProjectSettingsPathChangeResetsSessionsAndCaches(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	cache, err := remotecache.Open(filepath.Join(dir, "remote-cache.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })
	cache.Put("sessions", "p1", `[{"id":"old-sess"}]`)
	cache.Put("panels", "p1", `{"root":"/home/u/old"}`)
	cache.Put("file", "p1:README.md", "old readme")
	cache.Put("sessions", "p10", `[{"id":"other-project"}]`)

	a := &App{
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		remoteCache:   cache,
		sessions: map[string][]agentsession.AgentSession{
			"p1": {{ID: "old-sess", ProjectID: "p1", Title: "old"}},
		},
		scanned:       map[string]bool{"p1": true},
		panels:        map[string]*panelData{"p1": {loaded: true, root: "/home/u/old"}},
		coverStartKey: "p1|claudeCode",
		started:       true,
		activeProject: "p2", // keep ssh/mount out of this unit test
	}
	p := projects.Project{ID: "p1", Name: "srv", Path: "/home/u/old", Remote: "host.invalid"}
	if err := a.projectsStore.Add(p); err != nil {
		t.Fatal(err)
	}
	a.projectList = []projects.Project{p}

	a.beginProjectSettings(p)
	a.uiSt().setPath = "/home/u/new"
	a.commitProjectSettings()

	got, ok := a.project("p1")
	if !ok || got.Path != "/home/u/new" {
		t.Fatalf("path not updated: %+v", got)
	}
	if _, exists := a.sessions["p1"]; exists {
		t.Fatalf("old sessions were not cleared: %+v", a.sessions["p1"])
	}
	if a.scanned["p1"] {
		t.Fatal("scanned flag was not cleared on path change")
	}
	if !a.replaceScan["p1"] {
		t.Fatal("replaceScan flag was not set on path change")
	}
	if _, exists := a.panels["p1"]; exists {
		t.Fatal("cached panels were not cleared on path change")
	}
	if a.coverStartKey != "" {
		t.Fatalf("coverStartKey = %q, want cleared", a.coverStartKey)
	}
	if _, ok := cache.Get("sessions", "p1"); ok {
		t.Fatal("remoteCache sessions for p1 not cleared")
	}
	if _, ok := cache.Get("panels", "p1"); ok {
		t.Fatal("remoteCache panels for p1 not cleared")
	}
	if _, ok := cache.Get("file", "p1:README.md"); ok {
		t.Fatal("remoteCache file for p1 not cleared")
	}
	// Exact-key Delete must not clobber another project with a shared prefix.
	if _, ok := cache.Get("sessions", "p10"); !ok {
		t.Fatal("remoteCache sessions for unrelated project p10 was clobbered")
	}
}

func TestLocalProjectSettingsSavesGitRepos(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	a := &App{
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		started:       true,
		activeProject: "other",
		panels:        map[string]*panelData{"loc": {loaded: true}},
	}
	p := projects.Project{ID: "loc", Name: "ws", Path: dir}
	if err := a.projectsStore.Add(p); err != nil {
		t.Fatal(err)
	}
	a.projectList = []projects.Project{p}

	a.beginProjectSettings(p)
	a.uiSt().setGitRepos = "backend/reminder\nfrontend/app\n"
	if !a.commitProjectSettings() {
		t.Fatalf("commitProjectSettings failed for local project: %s", a.err)
	}
	got, ok := a.project("loc")
	if !ok || len(got.GitRepos) != 2 || got.GitRepos[0] != "backend/reminder" || got.GitRepos[1] != "frontend/app" {
		t.Fatalf("local gitRepos not saved: %+v", got)
	}
	if _, exists := a.panels["loc"]; exists {
		t.Fatal("expected cached panel cleared after gitRepos update")
	}
}

func TestProjectSettingsHostInputKeepsFocusWhileTyping(tst *testing.T) {
	dir := tst.TempDir()
	tst.Setenv("CODEBAY_DATA_DIR", dir)
	a := &App{
		projectList:   []projects.Project{{ID: "p1", Name: "srv", Path: "/home/u/proj", Remote: "host"}},
		sessions:      map[string][]agentsession.AgentSession{},
		expanded:      map[string]bool{},
		loading:       map[string]bool{},
		panels:        map[string]*panelData{},
		appearance:    "system",
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		started:       true,
	}
	a.runs = NewSessions(a.post, a.terminalOptions)
	a.palette = PaletteFor(a.appearance, false)
	a.beginProjectSettings(a.projectList[0])
	tt := ui.NewTester(a.View, 1000, 800)
	tt.Frame()

	origName := a.uiSt().setName
	if err := tt.Click(t("SSH 目标", "SSH destination")); err != nil {
		tst.Fatalf("click SSH host field: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	for _, r := range "prod" {
		tt.Type(string(r))
		tt.Frame()
	}
	if !strings.HasSuffix(a.uiSt().setHost, "prod") {
		tst.Fatalf("SSH host input lost focus while typing: got %q", a.uiSt().setHost)
	}
	if a.uiSt().setName != origName {
		tst.Fatalf("typing SSH host jumped to Name: got %q, want %q", a.uiSt().setName, origName)
	}
}

func TestMachineSidebarSearchKeepsFocusWhileTyping(tst *testing.T) {
	dir := tst.TempDir()
	tst.Setenv("CODEBAY_DATA_DIR", dir)
	a := &App{
		projectList: []projects.Project{
			{ID: "p1", Name: "local", Path: dir},
			{ID: "p2", Name: "remote", Path: "/home/u/app", Remote: "vm121"},
		},
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		palette:       Light(),
	}
	tt := ui.NewTester(a.machineSidebar, 280, 640)
	tt.Frame()

	if err := tt.Click(t("搜索机器…", "Search machines…")); err != nil {
		tst.Fatalf("click machine search: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	for _, r := range "vm" {
		tt.Type(string(r))
		tt.Frame()
	}
	if a.uiSt().machineSearch != "vm" {
		tst.Fatalf("machine search lost focus while typing: got %q, want %q", a.uiSt().machineSearch, "vm")
	}
}
