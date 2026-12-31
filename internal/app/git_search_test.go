package app

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// TestGitChangeSearchFiltersTheList types into the unified change-search well
// and proves the bound query actually narrows the workbench list below it.
func TestGitChangeSearchFiltersTheList(t *testing.T) {
	state := New()
	state.palette = Light()
	project := projects.Project{ID: "p1", Name: "P", Path: t.TempDir()}
	repo := &wbRepo{project: project, root: project.Path, branch: "main", loaded: true,
		changes: []protocol.GitFileChange{
			{Path: "main.go", Area: protocol.GitAreaUnstaged},
			{Path: "notes.txt", Area: protocol.GitAreaUnstaged},
		}}
	state.workbench = &workbench{repos: []*wbRepo{repo}}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(264)).Children(func() {
			state.railSearchWell("搜索变更文件…", &state.gitSearch, nil, nil)
			state.wbRepoSection(repo)
		})
	}, 264, 400)
	tt.Frame()
	if !tt.HasText("notes.txt") {
		t.Fatal("baseline list missing notes.txt")
	}
	tt.ClickAt(ui.Point{X: 132, Y: 16})
	tt.Type("main.go")
	tt.Frame()
	if state.gitSearch != "main.go" {
		t.Fatalf("bound gitSearch = %q, want the typed query", state.gitSearch)
	}
	if !tt.HasText("main.go") {
		t.Fatal("filtered list lost the matching file")
	}
	if tt.HasText("notes.txt") {
		t.Fatal("the change search did not drop the non-matching file")
	}
}
