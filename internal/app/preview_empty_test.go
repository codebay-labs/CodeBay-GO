package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestNewFileOpensInTheEditor pins a just created file's first look: zero bytes
// is not a read failure and not a binary file, so the reader shows the editor
// its first line is typed in, rather than a red error or a spinner.
func TestNewFileOpensInTheEditor(tst *testing.T) {
	root, project := dockTestRepo(tst)
	if err := os.WriteFile(filepath.Join(root, "test.go"), nil, 0o644); err != nil {
		tst.Fatal(err)
	}
	state := dockTestApp(tst, project, root)
	// The dock's Git pane reads the workbench in Code mode; a settled empty one
	// keeps its own loading label out of this test's window-wide check.
	state.workbench = &workbench{loaded: true}
	// No language server: this test is about the file's text, not its server.
	state.settingsValues = map[string]any{"editor": map[string]any{"lsp": false}}
	state.panels[project.ID].files = []string{"README.md", "test.go"}
	tester := ui.NewTester(state.View, 1100, 700)
	tester.Frame()
	state.openPreview(project.ID, "test.go")
	dockWait(tst, "the empty file to open in the editor", func() bool {
		tester.Frame()
		return state.readerActive != nil && state.readerActive.state != nil
	})
	tab := state.readerActive
	if state.previewErr != "" {
		tst.Fatalf("the empty file opened with the error %q", state.previewErr)
	}
	if state.preview.Binary {
		tst.Fatal("the empty file opened as binary")
	}
	if tester.HasText(t("读取中…", "Loading…")) {
		tst.Fatal("the reader still says it is loading")
	}
	if tab.state.Buffer.String() != "" {
		tst.Fatalf("the editor holds %q, want nothing", tab.state.Buffer.String())
	}
}
