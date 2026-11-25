package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestOpenFileShowsItsGitChanges proves the reader's baseline: the file as HEAD
// has it reaches the editor, which is what draws the change bars, and a commit
// makes the open file read its baseline again.
func TestOpenFileShowsItsGitChanges(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.settingsValues = map[string]any{"editor": map[string]any{"lsp": false}}
	// A Go file, so the reader opens its editor rather than a preview.
	const name = "notes.go"
	nl := string([]byte{10})
	committed := "package notes" + nl
	working := "package notes" + nl + nl + "var x = 1" + nl
	if err := os.WriteFile(filepath.Join(root, name), []byte(committed), 0o644); err != nil {
		tst.Fatal(err)
	}
	dockGit(tst, root, "add", "-A")
	dockGit(tst, root, "commit", "-m", "notes")
	// The working tree is ahead of the commit: the added line is the change the
	// bar should mark.
	if err := os.WriteFile(filepath.Join(root, name), []byte(working), 0o644); err != nil {
		tst.Fatal(err)
	}
	state.panels[project.ID].files = []string{"README.md", name}

	tt := ui.NewTester(state.View, 1100, 700)
	tt.Frame()
	state.openPreview(project.ID, name)
	dockWait(tst, "the reader tab", func() bool {
		tt.Frame()
		return state.readerActive != nil && state.readerActive.state != nil
	})
	tab := state.readerActive
	dockWait(tst, "the HEAD baseline", func() bool {
		tt.Frame()
		return tab.diffBase != nil
	})
	if got := tab.diffBase.String(); got != committed {
		tst.Fatalf("baseline = %q, want the committed text", got)
	}
	if tab.state.DiffBase != tab.diffBase {
		tst.Fatal("the editor never got the baseline, so it draws no change bars")
	}

	// A commit moves the other side of the comparison.
	dockGit(tst, root, "add", "-A")
	dockGit(tst, root, "commit", "-m", "second")
	state.forgetDiffBases()
	dockWait(tst, "the new baseline", func() bool {
		tt.Frame()
		return tab.diffBase != nil && tab.diffBase.String() == tab.state.Buffer.String()
	})
}
