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
