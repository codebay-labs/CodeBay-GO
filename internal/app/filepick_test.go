package app

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestFilePickAddsRemoteAbsolutePaths proves the picker confirms the checked
// rows as paths on the remote host, sorted, and closes itself.
func TestFilePickAddsRemoteAbsolutePaths(t *testing.T) {
	project := projects.Project{ID: "p1", Name: "K", Path: "/srv/keban", Remote: "cc"}
	// A loaded panel keeps ensurePanels from bootstrapping the remote host in a
	// goroutine that would outlive the test and pollute the next one's fake ssh.
	a := &App{
		projectList: []projects.Project{project},
		panels:      map[string]*panelData{"p1": {loaded: true}},
	}
	var got []string
	a.openFilePick(project, func(paths []string) { got = paths })
	st := a.pickSt()
	st.chosen["docs/b.go"] = true
	st.chosen["a.go"] = true
	st.chosen["docs/skip.go"] = false
	a.filePickAdd()
	want := []string{"/srv/keban/a.go", "/srv/keban/docs/b.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("added = %q, want %q", got, want)
	}
	if st.open {
		t.Fatal("the picker stayed open after confirming")
	}
}

// TestFilePickDialogChecksAndConfirms walks the dialog the way the user does:
// a file row checks instead of opening, and the confirm sends the checked set.
func TestFilePickDialogChecksAndConfirms(t *testing.T) {
	project := projects.Project{ID: "p1", Name: "K", Path: "/srv/keban", Remote: "cc"}
	state := &App{
		palette:       Light(),
		projectList:   []projects.Project{project},
		sessions:      map[string][]agentsession.AgentSession{},
		expanded:      map[string]bool{},
		loading:       map[string]bool{},
		panels:        map[string]*panelData{"p1": {files: []string{"a.go", "docs/b.go"}, loaded: true}},
		appearance:    "system",
		projectsStore: projects.Open(filepath.Join(t.TempDir(), "projects.json")),
	}
	state.runs = NewSessions(state.post, state.terminalOptions)
	var got []string
	state.openFilePick(project, func(paths []string) { got = paths })
	// Draw only the dialog: the full View would auto-bootstrap the remote host
	// in a goroutine that outlives the test and pollutes the next one's fake ssh.
	tt := ui.NewTester(func(c *ui.Context) { state.filePickDialog(c) }, 1280, 820)
	tt.Frame()
	if err := tt.Click("docs"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("b.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !state.pickSt().chosen["docs/b.go"] {
		t.Fatal("clicking a file row did not check it")
	}
	if state.previewPath != "" {
		t.Fatal("a pick click opened the reader instead of checking")
	}
	if err := tt.Click("附加 1 个文件"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"/srv/keban/docs/b.go"}) {
		t.Fatalf("added = %q, want the checked remote path", got)
	}
	if state.pickSt().open {
		t.Fatal("the confirm left the dialog open")
	}
}
