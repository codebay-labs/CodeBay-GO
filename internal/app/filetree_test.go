package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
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
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			a.fileTreeRows(project, paths, "", 0)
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
	// The folder card hangs off the reader's breadcrumb: this test is about
	// the code workspace's reading layout.
	state.activeMode = workspace.Code
	tab := &readerTab{projectID: project.ID, path: "internal/app/notes.txt", loaded: true, text: files.Text{Text: "notes\n"}}
	state.readerTabs = []*readerTab{tab}
	state.activateReaderTab(tab)
	tester := ui.NewTester(state.View, 1280, 820)
	tester.Frame()
	waitEntries := func(want ...string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			// Listing crosses the daemon boundary, so its reply lands in a
			// posted callback that only runs when the tester draws a frame.
			tester.Frame()
			state.stateMu.Lock()
			errText := state.folderErr
			entries := append([]folderEntry(nil), state.folderEntries...)
			state.stateMu.Unlock()
			if errText != "" {
				t.Fatalf("the folder card reported %q", errText)
			}
			foundAll := len(want) > 0
			for _, name := range want {
				found := false
				for _, entry := range entries {
					if entry.name == name {
						found = true
						break
					}
				}
				if !found {
					foundAll = false
					break
				}
			}
			if foundAll {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the folder card did not list %s: %+v", strings.Join(want, ","), entries)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	state.openFolderPanel(filepath.Join(root, "internal"), root)
	waitEntries("app")
	if !tester.HasText("app") {
		t.Fatalf("the card did not list internal: %v", tester.Texts())
	}

	// internal/lsp is not on the file's path, so no piece hangs there; the
	// card must stay open anyway, so browsing can go on.
	if err := tester.Click("lsp"); err != nil {
		t.Fatal(err)
	}
	waitEntries("client.txt")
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
	waitEntries("app")
	if !state.folderOpen || state.folderDir != filepath.Join(root, "internal") {
		t.Fatalf("going back up: open:%v dir:%q", state.folderOpen, state.folderDir)
	}
	if !tester.HasText("app") {
		t.Fatalf("the card vanished after going back to internal: %v", tester.Texts())
	}
	if err := tester.Click("↑ 上级"); err != nil {
		t.Fatal(err)
	}
	waitEntries("README.md")
	if !state.folderOpen || state.folderDir != root {
		t.Fatalf("after the parent row: open:%v dir:%q", state.folderOpen, state.folderDir)
	}
	if !tester.HasText("README.md") {
		t.Fatalf("the root listing is not shown: %v", tester.Texts())
	}
}

// TestFileTreeMakesFilesAndFolders proves the tree's own menu makes an empty
// file and a folder inside the row it opened on. t is the translator, so the
// test's own handle is called tst.
func TestFileTreeMakesFilesAndFolders(tst *testing.T) {
	root, project := dockTestRepo(tst)
	if err := os.MkdirAll(filepath.Join(root, "internal", "app"), 0o755); err != nil {
		tst.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "app", "notes.txt"), []byte("notes"+string([]byte{10})), 0o644); err != nil {
		tst.Fatal(err)
	}
	state := dockTestApp(tst, project, root)
	paths := []string{"README.md", "internal/app/notes.txt"}
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			state.fileRows(project, &panelData{loaded: true, files: paths, root: root})
		})
		state.dockDialogs()
	}, 560, 500)
	tester.Frame()

	newFile, newFolder, create := t("新建文件…", "New File…"), t("新建文件夹…", "New Folder…"), t("创建", "Create")
	if err := tester.RightClick("internal"); err != nil {
		tst.Fatal(err)
	}
	if menu := tester.Menu(); len(menu) < 2 || menu[0] != newFile || menu[1] != newFolder {
		tst.Fatalf("the folder's menu shows %q", menu)
	}
	if err := tester.ChooseMenuItem(newFile); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if !state.dockSt().createOpen || state.dockSt().createIn != "internal" {
		tst.Fatalf("the name dialog: open %v in %q", state.dockSt().createOpen, state.dockSt().createIn)
	}
	tester.Type("draft.txt")
	tester.Frame()
	if err := tester.Click(create); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	dockWaitOp(tst, state)
	body, err := os.ReadFile(filepath.Join(root, "internal", "draft.txt"))
	if err != nil || len(body) != 0 {
		tst.Fatalf("the file the tree made: %q err %v", body, err)
	}
	if state.dockSt().status != t("已新建 ", "Created ")+"internal/draft.txt" {
		tst.Fatalf("the dock said %q", state.dockSt().status)
	}

	// A name that would walk out of the folder is refused, not made elsewhere.
	if err := tester.RightClick("internal"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(newFolder); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	tester.Type("../escape")
	tester.Frame()
	if err := tester.Click(create); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if _, err := os.Stat(filepath.Join(root, "escape")); err == nil {
		tst.Fatal("a name with a path made a folder outside the one clicked")
	}

	// And a folder of its own.
	if err := tester.RightClick("internal"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(newFolder); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	tester.Type("drafts")
	tester.Frame()
	if err := tester.Click(create); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	dockWaitOp(tst, state)
	if info, err := os.Stat(filepath.Join(root, "internal", "drafts")); err != nil || !info.IsDir() {
		tst.Fatalf("the folder the tree made: %v", err)
	}
}

// TestFileTreeMakesFilesInTheReadingLayout proves the tree's forms show where
// the tree itself does: the reading layout draws its own list, beside a file,
// and a dialog drawn only by the dock's body never reached it.
func TestFileTreeMakesFilesInTheReadingLayout(tst *testing.T) {
	root, project := dockTestRepo(tst)
	if err := os.MkdirAll(filepath.Join(root, "internal", "app"), 0o755); err != nil {
		tst.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "app", "notes.txt"), []byte("notes"), 0o644); err != nil {
		tst.Fatal(err)
	}
	state := dockTestApp(tst, project, root)
	state.panels[project.ID].files = []string{"README.md", "internal/app/notes.txt"}
	state.activeMode = workspace.Code
	tab := &readerTab{projectID: project.ID, path: "internal/app/notes.txt", loaded: true, text: files.Text{Text: "notes"}}
	state.readerTabs = []*readerTab{tab}
	state.activateReaderTab(tab)
	tester := ui.NewTester(state.View, 1280, 820)
	tester.Frame()

	if err := tester.Click(t("资源管理器", "Explorer")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()

	newFile := t("新建文件…", "New File…")
	if err := tester.RightClick("internal"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(newFile); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(t("新建文件", "New File")) {
		tst.Fatalf("the reading layout showed no form: %v", tester.Texts())
	}
	tester.Type("draft.txt")
	tester.Frame()
	if err := tester.Click(t("创建", "Create")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	// The reading layout's View owns a Tester context: posted completions run
	// at the next Frame, so pump frames while the async file op settles.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if !state.dockSt().busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state.dockSt().busy {
		tst.Fatal("timed out waiting for the file op to finish")
	}
	if body, err := os.ReadFile(filepath.Join(root, "internal", "draft.txt")); err != nil || len(body) != 0 {
		tst.Fatalf("the file the reading layout made: %q err %v", body, err)
	}
}

// TestFileTreeRenamesDuplicatesAndDeletes drives the tree's entry menu: the
// paths it copies, the form it opens and the files it moves on disk. A rename
// also carries the open tab, so its buffer saves to the new file. t is the
// translator, so the test is called tst.
func TestFileTreeRenamesDuplicatesAndDeletes(tst *testing.T) {
	root, project := dockTestRepo(tst)
	notes := filepath.Join(root, "internal", "app", "notes.txt")
	if err := os.MkdirAll(filepath.Dir(notes), 0o755); err != nil {
		tst.Fatal(err)
	}
	if err := os.WriteFile(notes, []byte("notes"+string([]byte{10})), 0o644); err != nil {
		tst.Fatal(err)
	}
	state := dockTestApp(tst, project, root)
	tab := &readerTab{projectID: project.ID, path: "internal/app/notes.txt", loaded: true, text: files.Text{Text: "notes"}}
	state.readerTabs = []*readerTab{tab}
	state.activateReaderTab(tab)
	paths := []string{"README.md", "internal/app/notes.txt"}
	pathsRev := ui.NewSignal(0)
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.DynamicOn(pathsRev.Get, func(int) {
				state.fileRows(project, &panelData{loaded: true, files: paths, root: root})
			})
		})
		state.dockDialogs()
	}, 560, 500)
	tester.Frame()
	for _, folder := range []string{"internal", "app"} {
		if err := tester.Click(folder); err != nil {
			tst.Fatal(err)
		}
		tester.Frame()
	}
	if !tester.HasText("notes.txt") {
		tst.Fatalf("the file row never showed: %v", tester.Texts())
	}

	// The menu offers the entry actions beside the create ones.
	if err := tester.RightClick("notes.txt"); err != nil {
		tst.Fatal(err)
	}
	menu := tester.Menu()
	for _, want := range []string{
		t("新建文件…", "New File…"), t("重命名…", "Rename…"), t("移动…", "Move…"),
		t("复制一份", "Duplicate"), t("复制路径", "Copy Path"), t("删除…", "Delete…"),
	} {
		found := false
		for _, label := range menu {
			if label == want {
				found = true
			}
		}
		if !found {
			tst.Fatalf("the file menu has no %q: %q", want, menu)
		}
	}

	// Both the absolute and the project relative path go to the clipboard.
	if err := tester.ChooseMenuItem(t("复制路径", "Copy Path")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if got, want := tester.Clipboard(), notes; got != want {
		tst.Fatalf("copy path put %q on the clipboard, want %q", got, want)
	}
	if err := tester.RightClick("notes.txt"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(t("复制相对路径", "Copy Relative Path")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if got, want := tester.Clipboard(), "internal/app/notes.txt"; got != want {
		tst.Fatalf("copy relative path put %q on the clipboard, want %q", got, want)
	}

	// Rename opens the form with the name to change already in it.
	if err := tester.RightClick("notes.txt"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(t("重命名…", "Rename…")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if st := state.dockSt(); !st.fileOpen || st.fileDraft != "notes.txt" || st.filePath != "internal/app/notes.txt" {
		tst.Fatalf("the rename form: open %v draft %q path %q", st.fileOpen, st.fileDraft, st.filePath)
	}
	if !tester.HasText(t("重命名文件", "Rename File")) {
		tst.Fatalf("the form never drew: %v", tester.Texts())
	}
	state.dockSt().fileDraft = "renamed.txt"
	tester.Frame()
	if err := tester.Click(t("重命名", "Rename")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	dockWaitOp(tst, state)
	renamed := filepath.Join(root, "internal", "app", "renamed.txt")
	if body, err := os.ReadFile(renamed); err != nil || string(body) != "notes"+string([]byte{10}) {
		tst.Fatalf("the renamed file: %q err %v", body, err)
	}
	if _, err := os.Stat(notes); err == nil {
		tst.Fatal("the old name still exists")
	}
	// The open tab followed the file instead of pointing at nothing.
	dockWait(tst, "the tab to follow the rename", func() bool {
		for _, candidate := range state.readerTabs {
			if candidate.path == "internal/app/renamed.txt" {
				return true
			}
		}
		return false
	})

	// The tree reads the panels again after a move on disk; the test's list
	// is its own, so it takes the new path too.
	paths = []string{"README.md", "internal/app/renamed.txt"}
	pathsRev.Set(pathsRev.Peek() + 1)
	tester.Frame()

	// Move asks for a folder, makes it, and takes the file there.
	if err := tester.RightClick("renamed.txt"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(t("移动…", "Move…")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if st := state.dockSt(); !st.fileOpen || st.fileForm != fileFormMove {
		tst.Fatalf("the move form: open %v form %d", st.fileOpen, st.fileForm)
	}
	if !tester.HasText(t("移动文件", "Move File")) {
		tst.Fatalf("the move form never drew: %v", tester.Texts())
	}
	tester.Type("internal")
	tester.Frame()
	if err := tester.Click(t("移动", "Move")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	dockWaitOp(tst, state)
	moved := filepath.Join(root, "internal", "renamed.txt")
	if _, err := os.Stat(moved); err != nil {
		tst.Fatalf("the file did not move: %v", err)
	}
	if _, err := os.Stat(renamed); err == nil {
		tst.Fatal("the file is in both folders after a move")
	}
	dockWait(tst, "the tab to follow the move", func() bool {
		for _, candidate := range state.readerTabs {
			if candidate.path == "internal/renamed.txt" {
				return true
			}
		}
		return false
	})

	// A duplicate lands beside the file under a numbered name.
	paths = []string{"README.md", "internal/renamed.txt"}
	pathsRev.Set(pathsRev.Peek() + 1)
	tester.Frame()
	if err := tester.RightClick("renamed.txt"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(t("复制一份", "Duplicate")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	dockWaitOp(tst, state)
	if body, err := os.ReadFile(filepath.Join(root, "internal", "renamed copy.txt")); err != nil || len(body) == 0 {
		tst.Fatalf("the copy: %q err %v", body, err)
	}

	// Delete asks first, then removes the entry for good.
	if err := tester.RightClick("renamed.txt"); err != nil {
		tst.Fatal(err)
	}
	if err := tester.ChooseMenuItem(t("删除…", "Delete…")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(t("删除文件", "Delete File")) {
		tst.Fatalf("delete asked nothing: %v", tester.Texts())
	}
	if err := tester.Click(t("删除", "Delete")); err != nil {
		tst.Fatal(err)
	}
	tester.Frame()
	dockWaitOp(tst, state)
	if _, err := os.Stat(moved); err == nil {
		st := state.dockSt()
		tst.Fatalf("the deleted file is still there: open %v path %q status %q failed %v", st.fileOpen, st.filePath, st.status, st.failed)
	}
}

// TestFileTreeMovesIntoAFolder proves a move makes its destination, refuses to
// leave the project or to tuck a folder into itself, and that the copies are
// numbered without losing the extension.
func TestFileTreeMovesIntoAFolder(tst *testing.T) {
	root, project := dockTestRepo(tst)
	if err := os.MkdirAll(filepath.Join(root, "internal", "app"), 0o755); err != nil {
		tst.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "app", "notes.txt"), []byte("notes"), 0o644); err != nil {
		tst.Fatal(err)
	}
	state := dockTestApp(tst, project, root)

	state.moveEntry(project, "internal/app/notes.txt", false, "internal/docs")
	dockWaitOp(tst, state)
	moved := filepath.Join(root, "internal", "docs", "notes.txt")
	if _, err := os.Stat(moved); err != nil {
		tst.Fatalf("the file did not move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "app", "notes.txt")); err == nil {
		tst.Fatal("the file is in both places")
	}

	state.moveEntry(project, "internal/docs/notes.txt", false, "../outside")
	if _, err := os.Stat(moved); err != nil {
		tst.Fatalf("a move out of the project took the file: %v", err)
	}
	if st := state.dockSt(); !st.failed {
		tst.Fatalf("the refusal said %q", st.status)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "outside")); err == nil {
		tst.Fatal("a move out of the project made that folder")
	}

	if err := os.MkdirAll(filepath.Join(root, "internal", "app"), 0o755); err != nil {
		tst.Fatal(err)
	}
	state.moveEntry(project, "internal", true, "internal/app")
	if _, err := os.Stat(filepath.Join(root, "internal", "app", "internal")); err == nil {
		tst.Fatal("a folder moved into itself")
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "docs")); err != nil {
		tst.Fatalf("the refused move took the folder: %v", err)
	}

	// A second duplicate takes the next number, before the extension.
	if err := os.WriteFile(filepath.Join(root, "internal", "docs", "one.txt"), []byte("x"), 0o644); err != nil {
		tst.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "docs", "one copy.txt"), []byte("x"), 0o644); err != nil {
		tst.Fatal(err)
	}
	state.duplicateEntry(project, "internal/docs/one.txt", false)
	dockWaitOp(tst, state)
	if _, err := os.Stat(filepath.Join(root, "internal", "docs", "one copy 2.txt")); err != nil {
		tst.Fatalf("the second copy: %v", err)
	}
}

// dockWaitOp waits for an async file op to settle: the tree's writes run off
// the main thread, so a disk assertion must wait for the dock to finish.
func dockWaitOp(tst *testing.T, state *App) {
	tst.Helper()
	dockWait(tst, "the file op to finish", func() bool { return !state.dockSt().busy })
}

func TestRemoteExplorerClicks(tst *testing.T) {
	a := &App{palette: Light()}
	project := projects.Project{ID: "p", Path: "/remote", Remote: "fixture"}
	data := a.panelsFor(project.ID)
	data.loaded = true
	data.lazy = map[string][]files.Entry{"": {{Name: "zhike", Dir: true}}, "zhike": {{Name: "cmd", Dir: true}}}
	data.lazyBusy = map[string]bool{"zhike/cmd": true}
	tt := ui.NewTester(func() { ui.Column().Style(s.Width(s.Fill)).Children(func() { a.fileRows(project, data) }) }, 320, 400)
	click := func(name string) {
		tst.Helper()
		if err := tt.Click(name); err != nil {
			tst.Fatal(err)
		}
		tt.Frame()
	}
	click("zhike")
	click("cmd")
	if !tt.HasText(t("读取中…", "Loading…")) {
		tst.Fatalf("missing loading row: %v", tt.Texts())
	}
	data.lazy["zhike/cmd"] = []files.Entry{{Name: "main.go"}}
	data.lazyBusy["zhike/cmd"] = false
	tt.Frame()
	if !tt.HasText("main.go") {
		tst.Fatal(tt.Texts())
	}
	click("cmd")
	if tt.HasText("main.go") {
		tst.Fatal("nested folder did not collapse")
	}
	a.openDirs = map[string]bool{}
	tt.Frame()
	if tt.HasText("cmd") {
		tst.Fatal("collapse all left nested rows")
	}
}
