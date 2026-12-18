package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestProjectMenuListsLetterMarks opens the switcher's project popover and
// proves each project wears its initial avatar beside its name.
func TestProjectMenuListsLetterMarks(t *testing.T) {
	state := New()
	state.palette = Light()
	state.railWidth = railWidth
	state.projectList = []projects.Project{
		{ID: "a", Name: "Alpha", Path: t.TempDir()},
		{ID: "b", Name: "beta", Path: t.TempDir()},
	}
	state.activeProject = "a"
	state.projectMenuOpen = true
	tt := ui.NewTester(state.projectSwitchRow, 264, 220)
	tt.Frame()
	for _, want := range []string{"Alpha", "beta", "A", "B"} {
		if !tt.HasText(want) {
			t.Fatalf("project popover missing %q; texts = %v", want, tt.Texts())
		}
	}
}

// TestLocalProjectCanBeRenamed pins that renaming is not a remote-only feature:
// a local project wears the same visible pencil, and it opens the rename field.
func TestLocalProjectCanBeRenamed(tst *testing.T) {
	state := New()
	state.palette = Light()
	state.projectList = []projects.Project{{ID: "a", Name: "Alpha", Path: tst.TempDir()}}
	state.activeProject = "b" // not the selected row: the pencil must show on any row
	state.projectMenuOpen = true
	tt := ui.NewTester(func() {
		state.projectMenuRow(state.projectList[0], false)
	}, 240, 32)
	tt.Frame()
	row, ok := tt.Find("Alpha")
	if !ok {
		tst.Fatalf("project row missing: %v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Frame()
	if err := tt.Click(t("重命名", "Rename")); err != nil {
		tst.Fatalf("a local project has no rename affordance: %v; texts = %v", err, tt.Texts())
	}
	if got := state.uiSt().renameID; got != "a" {
		tst.Fatalf("rename target = %q, want a", got)
	}
	if state.activeProject != "b" {
		tst.Fatal("the pencil must rename, not switch project")
	}
}
