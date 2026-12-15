package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// TestPrepareSharedMirrorValidation covers the Mac folder rules: the default
// folder is created on demand, tilde paths expand, and custom paths must
// already exist as folders so a typo never mounts an empty directory.
func TestPrepareSharedMirrorValidation(t *testing.T) {
	settingsTestHome(t)
	t.Setenv("CODEBAY_DATA_DIR", t.TempDir())
	a := &App{}

	got, err := a.prepareSharedMirror("", "demo", "")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(a.mirrorRoot(), "demo")
	if got != want {
		t.Fatalf("default mirror = %q, want %q", got, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("default mirror not created: %v", err)
	}

	custom := filepath.Join(homeDir(), "custom")
	if err := os.MkdirAll(custom, 0755); err != nil {
		t.Fatal(err)
	}
	got, err = a.prepareSharedMirror("~/custom", "demo", "")
	if err != nil || got != custom {
		t.Fatalf("tilde mirror = %q, %v; want %q", got, err, custom)
	}

	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := a.prepareSharedMirror(missing, "demo", ""); err == nil {
		t.Fatal("missing custom mirror accepted")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatal("custom mirror must not be auto-created")
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.prepareSharedMirror(file, "demo", ""); err == nil {
		t.Fatal("file mirror accepted")
	}
	if _, err := a.prepareSharedMirror("relative/mirror", "demo", ""); err == nil {
		t.Fatal("relative mirror accepted")
	}
}

// TestSharedMirrorAvoidsDuplicateDefaultsAndOwnership proves two projects with
// the same name get distinct default folders, an explicit folder owned by
// another project is rejected, and a project can keep its own folder.
func TestSharedMirrorAvoidsDuplicateDefaultsAndOwnership(t *testing.T) {
	settingsTestHome(t)
	t.Setenv("CODEBAY_DATA_DIR", t.TempDir())
	root := filepath.Join(homeDir(), "CodeBayMirrors")
	firstMirror := filepath.Join(root, "api")
	a := &App{projectList: []projects.Project{
		{ID: "p1", Name: "first", Path: "/srv/api", Remote: "host1", Shared: true, LocalMirror: firstMirror},
		{ID: "p2", Name: "api", Path: "/srv/api", Remote: "host2"},
	}}

	got, err := a.prepareSharedMirror("", "api", "p2")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "api-2")
	if got != want {
		t.Fatalf("duplicate-name default mirror = %q, want %q", got, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("suffixed default mirror not created: %v", err)
	}

	if _, err := a.prepareSharedMirror(firstMirror, "api", "p2"); err == nil || !strings.Contains(err.Error(), "first") {
		t.Fatalf("occupied mirror error = %v, want owner name", err)
	}
	if err := os.MkdirAll(firstMirror, 0755); err != nil {
		t.Fatal(err)
	}
	if got, err := a.prepareSharedMirror(firstMirror, "first", "p1"); err != nil || got != firstMirror {
		t.Fatalf("own mirror rejected: %q, %v", got, err)
	}
}

// TestMountProjectVFSMissingMirrorState proves a missing Mac folder fails
// before any ssh work, records a visible error state and clears it on unmount.
func TestMountProjectVFSMissingMirrorState(t *testing.T) {
	settingsTestHome(t)
	t.Setenv("CODEBAY_DATA_DIR", t.TempDir())
	a := &App{started: true}
	p := projects.Project{
		ID:          "p1",
		Name:        "demo",
		Path:        "/srv/demo",
		Remote:      "host.invalid",
		Shared:      true,
		LocalMirror: filepath.Join(t.TempDir(), "missing"),
	}
	a.mountProjectVFS(p)
	status, errMsg := a.projectVFSStatus("p1")
	if status != vfsStatusError || errMsg == "" || a.err == "" {
		t.Fatalf("missing mirror state = %q %q err=%q", status, errMsg, a.err)
	}
	if !strings.Contains(a.err, "共享目录") {
		t.Fatalf("error does not name the shared folder: %q", a.err)
	}
	a.unmountProjectVFS("p1")
	if status, _ := a.projectVFSStatus("p1"); status != "" {
		t.Fatalf("unmount left state %q", status)
	}
}

// TestCommitProjectSettingsRejectsMissingMirror proves invalid shared-folder
// input keeps the settings dialog open and leaves the saved project untouched.
func TestCommitProjectSettingsRejectsMissingMirror(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	settingsTestHome(t)
	a := &App{
		projectsStore: projects.Open(filepath.Join(dir, "projects.json")),
		settingsStore: settings.Open(filepath.Join(dir, "settings.json")),
		started:       true,
		activeProject: "p2",
	}
	p := projects.Project{ID: "p1", Name: "srv", Path: "/home/u/proj", Remote: "host.invalid"}
	if err := a.projectsStore.Add(p); err != nil {
		t.Fatal(err)
	}
	a.projectList = []projects.Project{p}
	a.beginProjectSettings(p)
	st := a.uiSt()
	st.setShared = true
	st.setMirror = filepath.Join(dir, "missing")
	if a.commitProjectSettings() {
		t.Fatal("settings accepted a missing mirror")
	}
	if st.settingsID != "p1" {
		t.Fatalf("dialog closed on invalid input: %+v", st)
	}
	if got, _ := a.project("p1"); got.Shared || got.LocalMirror != "" {
		t.Fatalf("project changed on invalid input: %+v", got)
	}
	if a.err == "" {
		t.Fatal("missing error message")
	}
}

// TestProjectVFSStatusTextMapsStates covers the user-visible labels for every
// shared-directory state.
func TestProjectVFSStatusTextMapsStates(t *testing.T) {
	a := &App{palette: PaletteFor("light", false)}
	a.vfsStates = map[string]vfsProjectState{
		"p1": {Status: vfsStatusMounted},
		"p2": {Status: vfsStatusMounting},
		"p3": {Status: vfsStatusError, Err: "boom"},
		"p4": {Status: vfsStatusDisconnected},
	}
	for id, want := range map[string]string{
		"p1": "已挂载",
		"p2": "挂载中",
		"p3": "挂载失败",
		"p4": "连接已断开",
		"p5": "未挂载",
	} {
		label, detail, _ := a.projectVFSStatusText(projects.Project{ID: id})
		if label != want || detail == "" {
			t.Fatalf("%s label = %q detail=%q, want %q", id, label, detail, want)
		}
	}
}
