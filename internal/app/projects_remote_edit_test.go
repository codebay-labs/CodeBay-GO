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
	st.setShared, st.setMirror = true, "/Users/u/mirror"
	a.commitProjectSettings()
	for i := 0; i < 250 && a.err == ""; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if a.err == "" {
		t.Fatal("mount goroutine still running; it would leak ssh into later tests")
	}
	a.err = ""
	got, ok := a.project("p1")
	if !ok || got.Name != "srv2" || got.Remote != "newhost.invalid:2222" || got.Path != "/home/u/new" || !got.Shared || got.LocalMirror != "/Users/u/mirror" {
		t.Fatalf("edit not saved: %+v", got)
	}
	if st.settingsID != "" {
		t.Fatalf("dialog state left open: %+v", st)
	}
	a.beginProjectSettings(got)
	st.setShared = false
	a.commitProjectSettings()
	got, _ = a.project("p1")
	if got.Shared || got.LocalMirror != "/Users/u/mirror" {
		t.Fatalf("switching off must unmount but keep the folder: %+v", got)
	}
}

// TestProjectSettingsDialogRenders frames the dialog with sharing off and on,
// so a layout panic in the switch row or the mirror field fails here.
func TestProjectSettingsDialogRenders(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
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
	st.setShared, st.setMirror = true, "/Users/u/mirror"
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
	if got.Name != "proj" || got.Remote != "addhost.invalid" || !got.Shared || got.LocalMirror != "/Users/u/mirror" {
		t.Fatalf("add did not carry the form: %+v", got)
	}
	// sharing with a relative Mac folder must refuse, as the settings dialog does
	st.setHost, st.setPath = "addhost.invalid", "/home/u/other"
	st.setShared, st.setMirror = true, "relative/mirror"
	a.post(func() { a.commitRemoteProject() })
	if a.err == "" || len(a.projectList) != 1 {
		t.Fatalf("relative mirror accepted: err=%q n=%d", a.err, len(a.projectList))
	}
}
