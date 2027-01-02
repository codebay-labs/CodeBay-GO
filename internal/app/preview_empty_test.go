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

func TestPreviewActionsFollowPaneWidth(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	a.settingsValues = map[string]any{"editor": map[string]any{"lsp": false}}
	a.previewPath = "notice.go"
	a.preview.Text = "package example"
	a.preview.Lines, a.preview.Bytes = 539, 18312
	tt := ui.NewTester(a.previewView, 780, 480)
	for _, icon := range []string{"wrap", "search", "copy", "link", "refresh", "save"} {
		if Chrome(icon) == nil {
			tst.Fatalf("missing toolbar icon %q", icon)
		}
	}
	for _, width := range []int{780, 355, 280, 780} {
		tt.Resize(float32(width), 480)
		tt.Frame()
		tt.Frame()
		var prev ui.Rect
		for index, label := range []string{t("文件操作", "File actions"), "Diff", t("保存", "Save")} {
			box, ok := tt.Find(label)
			if !ok || box.X < 0 || box.X+box.W > float32(width) || box.W < 24 || box.H < 24 || index > 0 && (box.Y+box.H/2 != prev.Y+prev.H/2 || box.X < prev.X+prev.W) {
				tst.Fatalf("width %d: %s at %v after %v", width, label, box, prev)
			}
			prev = box
		}
		if err := tt.Click(t("文件操作", "File actions")); err != nil {
			tst.Fatal(err)
		}
		if !a.desktopActionsOpen {
			tst.Fatal("file actions remained inaccessible")
		}
		for _, want := range []string{t("换行", "Wrap"), t("在文件里搜索（⌘F）", "Find in file (⌘F)"), t("复制内容", "Copy content"), t("复制路径", "Copy Path"), t("刷新（重新读取磁盘）", "Reload from disk")} {
			found := false
			for _, action := range a.desktopActionsList {
				if action.label == want {
					found = true
				}
			}
			if !found {
				tst.Fatal("missing file action", want)
			}
		}
		a.desktopActionsOpen = false
		tt.Frame()
	}
	a.previewSaveErr = "save failed"
	tt.Frame()
	if !tt.HasText(a.previewSaveErr) || !tt.HasText(t("保存", "Save")) {
		tst.Fatal("save error displaced the controls")
	}
	a.previewSaveErr = ""
	a.preview.Lines, a.preview.Bytes = 12, 400
	tt.Frame()
	if !tt.HasText(t("保存", "Save")) {
		tst.Fatal("metadata refresh displaced save", tt.Texts())
	}
}
