package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// TestFileTreeKeepsFoldersNested proves the project's files keep their folders
// as rows of their own: opening internal shows its folders, not its whole
// subtree flattened into files.
func TestFileTreeKeepsFoldersNested(t *testing.T) {
	paths := []string{
		"README.md",
		"internal/app/preview.go",
		"internal/app/dock.go",
		"internal/lsp/client.go",
		"internal/zed.go",
	}
	a := &App{palette: Light(), openDirs: map[string]bool{}}
	project := projects.Project{ID: "p", Name: "demo", Path: "/tmp/demo"}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			a.fileTreeRows(c, project, paths, "", 0)
		})
	}, 320, 400)

	if tester.HasText("preview.go") {
		t.Fatalf("a folded folder showed its files: %v", tester.Texts())
	}
	if err := tester.Click("internal"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, want := range []string{"app", "lsp", "zed.go"} {
		if !tester.HasText(want) {
			t.Fatalf("opening internal lost %q: %v", want, tester.Texts())
		}
	}
	if tester.HasText("preview.go") || tester.HasText("client.go") {
		t.Fatalf("a folded folder showed its files: %v", tester.Texts())
	}
	if err := tester.Click("app"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, want := range []string{"dock.go", "preview.go"} {
		if !tester.HasText(want) {
			t.Fatalf("opening app lost %q: %v", want, tester.Texts())
		}
	}
	if tester.HasText("client.go") {
		t.Fatalf("lsp is still folded, but its file shows: %v", tester.Texts())
	}
}

// TestFolderCardBrowsesAwayFromTheFilePath proves the footer's folder card
// stays open while it walks folders the open file's own path never reaches.
func TestFolderCardBrowsesAwayFromTheFilePath(t *testing.T) {
	settingsTestHome(t)
	root, project := dockTestRepo(t)
	// Notes, not Go: a Go file would start a language server in the temp
	// home, and its caches are still being written when the test ends.
	for name, body := range map[string]string{
		"internal/app/notes.txt":  "notes\n",
		"internal/lsp/client.txt": "notes\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	state := dockTestApp(t, project, root)
	tab := &readerTab{projectID: project.ID, path: "internal/app/notes.txt", loaded: true, text: files.Text{Text: "notes\n"}}
	state.readerTabs = []*readerTab{tab}
	state.activateReaderTab(tab)
	tester := ui.NewTester(state.View, 1280, 820)
	tester.Frame()

	state.openFolderPanel(filepath.Join(root, "internal"), root)
	tester.Frame()
	if !tester.HasText("app") {
		t.Fatalf("the card did not list internal: %v", tester.Texts())
	}

	// internal/lsp is not on the file's path, so no piece hangs there; the
	// card must stay open anyway, so browsing can go on.
	if err := tester.Click("lsp"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !state.folderOpen || state.folderDir != filepath.Join(root, "internal", "lsp") {
		t.Fatalf("after lsp: open:%v dir:%q", state.folderOpen, state.folderDir)
	}
	if !tester.HasText("client.txt") {
		t.Fatalf("the card vanished after opening lsp: %v", tester.Texts())
	}

	// The parent row goes back, then up to the project root.
	if err := tester.Click("↑ 上级"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !state.folderOpen || state.folderDir != filepath.Join(root, "internal") {
		t.Fatalf("going back up: open:%v dir:%q", state.folderOpen, state.folderDir)
	}
	if !tester.HasText("app") {
		t.Fatalf("the card vanished after going back to internal: %v", tester.Texts())
	}
	if err := tester.Click("↑ 上级"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !state.folderOpen || state.folderDir != root {
		t.Fatalf("after the parent row: open:%v dir:%q", state.folderOpen, state.folderDir)
	}
	if !tester.HasText("README.md") {
		t.Fatalf("the root listing is not shown: %v", tester.Texts())
	}
}
