package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestReaderContextMenuOffersTheLanguageService pins where the fixes live: a
// right click inside the editor offers formatting and import tidying, the two
// actions that have no button in the reader's chrome.
func TestReaderContextMenuOffersTheLanguageService(tst *testing.T) {
	root, project := dockTestRepo(tst)
	state := dockTestApp(tst, project, root)
	state.settingsValues = map[string]any{"editor": map[string]any{"lsp": true}}
	// The install prompt is a dialog over the editor on a machine without
	// gopls, as CI: this test pins the menu, not the prompt.
	state.lspInstallPrompted = map[string]bool{"gopls": true}
	const name = "notes.go"
	nl := string([]byte{10})
	if err := os.WriteFile(filepath.Join(root, name), []byte("package notes"+nl), 0o644); err != nil {
		tst.Fatal(err)
	}
	dockGit(tst, root, "add", "-A")
	dockGit(tst, root, "commit", "-m", "notes")
	state.panels[project.ID].files = []string{name}

	tt := ui.NewTester(state.View, 1100, 700)
	tt.Frame()
	state.openPreview(project.ID, name)
	dockWait(tst, "the reader tab", func() bool {
		tt.Frame()
		return state.readerActive != nil && state.readerActive.state != nil
	})
	// Inside the editor's text area, right of the line numbers. The x stays
	// left of the dock, which took more of the window than it used to.
	tt.RightClickAt(ui.Point{X: 620, Y: 320})
	labels := tt.Menu()
	want := []string{t("格式化文件", "Format File"), t("整理导入", "Organize Imports")}
	for _, label := range want {
		found := false
		for _, have := range labels {
			if have == label {
				found = true
			}
		}
		if !found {
			tst.Fatalf("the editor menu lacks %q; labels = %v", label, labels)
		}
	}
	if err := tt.ChooseMenuItem(t("整理导入", "Organize Imports")); err != nil {
		tst.Fatalf("choosing organize imports: %v", err)
	}
	tt.Frame()
}
