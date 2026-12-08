package app

import (
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// TestRemoteEditRepointsProject proves the SSH settings dialog round-trips:
// it prefills from the project, committing writes host and path back, and the
// dialog state clears so the next open is a plain add again.
func TestRemoteEditRepointsProject(t *testing.T) {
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
	a.beginRemoteEdit(p)
	st := a.uiSt()
	if st.remoteEditID != "p1" || st.remoteHost != "oldhost" || st.remotePath != "/home/u/old" || !st.remoteOpen {
		t.Fatalf("dialog not prefilled: %+v", st)
	}
	st.remoteHost, st.remotePath = "newhost:2222", "/home/u/new"
	a.commitRemoteEdit()
	got, ok := a.project("p1")
	if !ok || got.Remote != "newhost:2222" || got.Path != "/home/u/new" {
		t.Fatalf("edit not saved: %+v", got)
	}
	if st.remoteEditID != "" || st.remoteOpen {
		t.Fatalf("dialog state left open: %+v", st)
	}
}
