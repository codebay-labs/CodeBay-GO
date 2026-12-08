package app

import (
	"path/filepath"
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
