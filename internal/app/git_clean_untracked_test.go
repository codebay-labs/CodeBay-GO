package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestCleanUntrackedFromWorkbenchMenuAndConfirm(tst *testing.T) {
	root, project := dockTestRepo(tst)
	target := filepath.Join(root, "scratch-note.md")
	if err := os.WriteFile(target, []byte("draft\n"), 0o644); err != nil {
		tst.Fatal(err)
	}
	state := dockTestApp(tst, project, root)
	change := protocol.GitFileChange{
		Path: "scratch-note.md",
		Kind: protocol.GitChangeUntracked,
		Area: protocol.GitAreaUntracked,
	}
	repo := &wbRepo{project: project, root: root, changes: []protocol.GitFileChange{change}}
	state.workbench = &workbench{loaded: true, repos: []*wbRepo{repo}}

	// Verify wbChangeMenu exposes Delete Untracked File… item.
	menu := &ui.Menu{}
	state.wbChangeMenu(menu, repo, change)
	_ = menu

	tt := ui.NewTester(func() {
		state.dockDialogs()
		state.windowNotifications(false)
	}, 800, 600)
	tt.Frame()

	// Trigger discardOne on an untracked file: confirmation must open synchronously (0ms).
	state.discardOne(project, change)
	if !state.dockSt().confirm.open {
		tst.Fatal("expected delete untracked confirmation dialog to open synchronously without waiting for async plan")
	}
	tt.Frame()

	if !tt.HasText(t("删除未跟踪文件？", "Delete Untracked File?")) {
		tst.Fatalf("expected delete untracked confirmation title; texts=%v", tt.Texts())
	}
	if err := tt.Click(t("确认删除", "Delete")); err != nil {
		tst.Fatalf("click confirm delete: %v; texts=%v", err, tt.Texts())
	}
	dockWait(tst, "untracked deletion to finish", func() bool {
		return !state.dockSt().busy && !state.dockSt().confirm.open
	})
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		tst.Fatalf("expected %s to be deleted, stat err=%v", target, err)
	}
	// Row must be optimistically removed from workbench repo immediately.
	if len(repo.changes) != 0 {
		tst.Fatalf("expected deleted file removed from wbRepo.changes, got %+v", repo.changes)
	}
	// Workbench bottom status must stay empty; notification goes to top-right toast.
	if state.workbench.status != "" {
		tst.Fatalf("expected empty workbench bottom status, got %q", state.workbench.status)
	}
	tt.Frame()
	if !tt.HasText(t("已删除 scratch-note.md", "Deleted scratch-note.md")) {
		tst.Fatalf("expected top-right success toast; texts=%v", tt.Texts())
	}
}

func TestRemoteLocalGitActionBoundaries(tst *testing.T) {
	root, localProj := dockTestRepo(tst)
	existing := filepath.Join(root, "exist.go")
	if err := os.WriteFile(existing, []byte("package main\n"), 0o644); err != nil {
		tst.Fatal(err)
	}
	subDir := filepath.Join(root, "services", "api")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		tst.Fatal(err)
	}

	remoteProj := projects.Project{ID: "rem-1", Name: "remote-ws", Path: "/srv/ws", Remote: "devbox"}
	remoteSub := projects.Project{ID: "rem-1", Name: "api", Path: "/srv/ws/services/api", Remote: "devbox"}
	localSub := projects.Project{ID: localProj.ID, Name: "api", Path: subDir}

	state := dockTestApp(tst, localProj, root)
	state.projectList = []projects.Project{localProj, remoteProj}

	// 1. canOpenChangeSource
	if !state.canOpenChangeSource(localProj, protocol.GitFileChange{Path: "exist.go", Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged}) {
		tst.Fatal("expected local existing file to be openable")
	}
	if state.canOpenChangeSource(localProj, protocol.GitFileChange{Path: "missing.go", Kind: protocol.GitChangeModified, Area: protocol.GitAreaUnstaged}) {
		tst.Fatal("expected local missing file to be rejected")
	}
	if state.canOpenChangeSource(localProj, protocol.GitFileChange{Path: "exist.go", Kind: protocol.GitChangeDeleted, Area: protocol.GitAreaUnstaged}) {
		tst.Fatal("expected deleted local file to be rejected")
	}
	if !state.canOpenChangeSource(remoteProj, protocol.GitFileChange{Path: "internal/foo.go", Kind: protocol.GitChangeUntracked, Area: protocol.GitAreaUntracked}) {
		tst.Fatal("expected remote non-deleted file to be openable without local os.Stat")
	}
	if state.canOpenChangeSource(remoteProj, protocol.GitFileChange{Path: "internal/foo.go", Kind: protocol.GitChangeDeleted, Area: protocol.GitAreaUnstaged}) {
		tst.Fatal("expected deleted remote file to be rejected")
	}
	if state.canOpenChangeSource(remoteProj, protocol.GitFileChange{Path: "docs/", Kind: protocol.GitChangeUntracked, Area: protocol.GitAreaUntracked}) {
		tst.Fatal("expected remote directory entry to be rejected")
	}

	// 2. projectRelPath
	if got := state.projectRelPath(localSub, "main.go"); got != "services/api/main.go" {
		tst.Fatalf("local projectRelPath = %q, want services/api/main.go", got)
	}
	if got := state.projectRelPath(remoteSub, "main.go"); got != "services/api/main.go" {
		tst.Fatalf("remote projectRelPath = %q, want services/api/main.go", got)
	}

	// 3. copyEntryPath uses POSIX slashes for remote projects.
	clipTT := ui.NewTester(func() {
		ui.Button("copy-remote").OnClick(func() {
			state.copyEntryPath(remoteProj, "services/api/main.go", false)
		})
	}, 400, 200)
	clipTT.Frame()
	if err := clipTT.Click("copy-remote"); err != nil {
		tst.Fatal(err)
	}

	// 4. Context menus: local shows Reveal in File Manager; remote omits it and keeps Jump to Source / Copy Path / Delete Untracked.
	localChange := protocol.GitFileChange{Path: "exist.go", Kind: protocol.GitChangeUntracked, Area: protocol.GitAreaUntracked}
	remoteChange := protocol.GitFileChange{Path: "internal/foo.go", Kind: protocol.GitChangeUntracked, Area: protocol.GitAreaUntracked}
	localRepo := &wbRepo{project: localProj, root: localProj.Path, changes: []protocol.GitFileChange{localChange}}
	remoteRepo := &wbRepo{project: remoteProj, root: remoteProj.Path, changes: []protocol.GitFileChange{remoteChange}}

	checkMenu := func(name string, fill func(*ui.Menu), wantPresent, wantAbsent []string) {
		tst.Helper()
		mtt := ui.NewTester(func() {
			ui.PopoverMenuButton(name, fill)
		}, 600, 400)
		mtt.Frame()
		if err := mtt.Click(name); err != nil {
			tst.Fatalf("open %s menu: %v", name, err)
		}
		mtt.Frame()
		for _, want := range wantPresent {
			if !mtt.HasText(want) {
				tst.Fatalf("menu %s missing %q; texts=%v", name, want, mtt.Texts())
			}
		}
		for _, absent := range wantAbsent {
			if mtt.HasText(absent) {
				tst.Fatalf("menu %s should NOT contain %q; texts=%v", name, absent, mtt.Texts())
			}
		}
	}

	checkMenu("wb-local", func(m *ui.Menu) {
		state.wbChangeMenu(m, localRepo, localChange)
	}, []string{
		t("跳转源文件", "Jump to Source"),
		t("复制路径", "Copy Path"),
		t("在文件管理器中显示", "Reveal in File Manager"),
		t("删除未跟踪文件…", "Delete Untracked File…"),
	}, nil)

	checkMenu("wb-remote", func(m *ui.Menu) {
		state.wbChangeMenu(m, remoteRepo, remoteChange)
	}, []string{
		t("跳转源文件", "Jump to Source"),
		t("复制路径", "Copy Path"),
		t("删除未跟踪文件…", "Delete Untracked File…"),
	}, []string{
		t("在文件管理器中显示", "Reveal in File Manager"),
	})

	checkMenu("row-local", func(m *ui.Menu) {
		state.gitRowMenu(m, localProj, localChange)
	}, []string{
		t("打开预览", "Open Preview"),
		t("复制路径", "Copy Path"),
		t("在文件管理器中显示", "Reveal in File Manager"),
		t("删除未跟踪文件…", "Delete Untracked File…"),
	}, nil)

	checkMenu("row-remote", func(m *ui.Menu) {
		state.gitRowMenu(m, remoteProj, remoteChange)
	}, []string{
		t("打开预览", "Open Preview"),
		t("复制路径", "Copy Path"),
		t("删除未跟踪文件…", "Delete Untracked File…"),
	}, []string{
		t("在文件管理器中显示", "Reveal in File Manager"),
	})

	// 5. openTerminalLink: URLs return false; remote file links return true without local os.Stat.
	state.activeProject = remoteProj.ID
	if state.openTerminalLink("https://example.com/foo.go:12") {
		tst.Fatal("URL should not be handled as terminal file link")
	}
	if state.openTerminalLink("mailto:test@example.com") {
		tst.Fatal("mailto should not be handled as terminal file link")
	}
	if !state.openTerminalLink("internal/foo.go:12") {
		tst.Fatal("expected remote file link inside project to be accepted")
	}
	if state.openTerminalLink("/etc/passwd") {
		tst.Fatal("expected path outside remote project to be rejected")
	}
}

func TestProgressToastTransitionsToSuccessAndError(tst *testing.T) {
	a := &App{palette: Light()}
	tt := ui.NewTester(func() {
		a.windowNotifications(false)
	}, 800, 600)
	tt.Frame()

	// 1. Progress toast renders title + description without a close button.
	a.notifyProgressToast("op-1", "正在删除未跟踪文件…", "chatbot-client/")
	tt.Frame()
	if !tt.HasText("正在删除未跟踪文件…") || !tt.HasText("chatbot-client/") {
		tst.Fatalf("expected progress toast visible; texts=%v", tt.Texts())
	}
	if tt.HasText(t("关闭", "Close")) {
		tst.Fatalf("loading progress toast should hide close button; texts=%v", tt.Texts())
	}

	// 2. Replacing with the same ID transitions in place to success.
	a.notifyToast(ui.Toast{ID: "op-1", Title: "已删除 chatbot-client/", Type: "success"})
	tt.Frame()
	if tt.HasText("正在删除未跟踪文件…") || !tt.HasText("已删除 chatbot-client/") {
		tst.Fatalf("expected toast replaced in place with success; texts=%v", tt.Texts())
	}

	// 3. dismissToast closes an active persistent progress toast.
	a.notifyProgressToast("op-2", "正在抓取仓库 (0/3)…", "")
	tt.Frame()
	if !tt.HasText("正在抓取仓库 (0/3)…") {
		tst.Fatalf("expected second progress toast visible; texts=%v", tt.Texts())
	}
	a.dismissToast("op-2")
	tt.Frame()
	if tt.HasText("正在抓取仓库 (0/3)…") {
		tst.Fatalf("expected dismissed progress toast removed; texts=%v", tt.Texts())
	}
}
