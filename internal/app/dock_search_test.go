package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestFileSearchMatchesContent proves the file list's search covers content as
// well as names: "twice" appears only in README.md's body, never in a path.
func TestFileSearchMatchesContent(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"),
		[]byte("# Title\n\nRun the thing twice.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "other.txt"), []byte("nothing here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project := projects.Project{ID: "11111111-1111-1111-1111-111111111111", Name: "demo", Path: root}
	state := &App{activeProject: project.ID, projectList: []projects.Project{project}}
	state.fileQuery = "twice"
	state.panels = map[string]*panelData{project.ID: {files: []string{"README.md", "other.txt"}}}

	state.runFileSearch(project, state.panelsFor(project.ID), "twice")
	dockWait(t, "the content search", func() bool { return len(state.fileHits) > 0 })

	if len(state.fileHits) != 1 || state.fileHits[0] != "README.md" {
		t.Fatalf("hits = %v, want just README.md", state.fileHits)
	}
	if !state.fileHitBody["README.md"] {
		t.Fatalf("README.md should be marked as a content match; body = %v", state.fileHitBody)
	}
}
