package app

import (
	"fmt"
	"math"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// A native main-window shortcut should open the dedicated Settings window,
// not recreate the old background-task overlay. Mount that exact destination.
func settingsTaskDestination(tst *testing.T, a *App, tab string) *ui.Tester {
	tst.Helper()
	if !a.settingsOpen || a.settingsPage != settingsPageIndex("tasks") || a.bgTaskState().open ||
		*settingsLocal(a, "workspace-task-tab", func() string { return "tasks" }) != tab {
		tst.Fatalf("wrong settings destination: open=%v page=%d overlay=%v", a.settingsOpen, a.settingsPage, a.bgTaskState().open)
	}
	if a.settingsValues == nil {
		a.setSettingsValues(map[string]any{})
	}
	tt := ui.NewTester(a.settingsWindowView, 1000, 700)
	tt.Frame()
	tt.Frame()
	return tt
}

func TestBgTaskManagerLifecycleAndCancel(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	a := &App{palette: Light()}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.workspaceFooterBar()
		a.bgTasksOverlay()
	}, 1000, 700)
	frame := func() {
		tt.Frame()
		tt.Frame()
	}
	frame()

	var canceled atomic.Bool
	cancel := func() { canceled.Store(true) }
	taskID := a.startBgTask("更新项目", "backend/api", 3, cancel)
	frame()
	a.updateBgTask(taskID, "backend/api", 1, 3, "pulling api-service")
	frame()

	if !tt.HasText("更新项目") || !tt.HasText("1/3") {
		tst.Fatalf("bottom-right pill missing title or progress; texts = %v", tt.Texts())
	}
	if tt.HasText("pulling api-service") {
		tst.Fatalf("task log should be collapsed before expanding; texts = %v", tt.Texts())
	}

	if err := tt.Click("更新项目"); err != nil {
		tst.Fatalf("click pill: %v", err)
	}
	frame()
	mainTT := tt
	tt = settingsTaskDestination(tst, a, "tasks")
	if !tt.HasText("后台任务") {
		tst.Fatalf("background tasks panel did not open; texts = %v", tt.Texts())
	}
	if err := tt.Click("日志"); err != nil {
		tst.Fatalf("click log toggle: %v", err)
	}
	frame()
	if !tt.HasText("pulling api-service") {
		tst.Fatalf("expanded log line missing; texts = %v", tt.Texts())
	}

	if err := tt.Click("停止"); err != nil {
		tst.Fatalf("click stop: %v", err)
	}
	frame()
	if !canceled.Load() {
		tst.Fatal("stop button did not cancel the running task")
	}

	a.finishBgTask(taskID, bgTaskCanceled, "", "")
	// Background updates post to the main window context; the separate
	// settings-window tester must also drive that originating context.
	mainTT.Frame()
	mainTT.Frame()
	frame()
	if a.bgTaskState().tasks[0].Status != bgTaskCanceled {
		tst.Fatal("cancel result not applied")
	}
	if err := tt.Click("清空已完成"); err != nil {
		tst.Fatalf("click clear finished: %v", err)
	}
	frame()
	if got := len(a.bgTaskState().tasks); got != 0 {
		tst.Fatalf("tasks after clear = %d, want 0", got)
	}
	if !tt.HasText("暂无后台任务") || tt.HasText("更新项目") || !a.settingsOpen {
		tst.Fatalf("settings page did not show empty state after clearing; texts = %v", tt.Texts())
	}
}

func TestUpdateDialogBackgroundToTaskManager(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	root := filepath.Join(tst.TempDir(), "app-a")
	repo := &wbRepo{
		project:  projects.Project{ID: "app-a", Name: "app-a", Path: root},
		root:     root,
		branch:   "main",
		upstream: "origin/main",
		loaded:   true,
	}
	dlg := &wbUpdateDialog{
		open:  true,
		busy:  true,
		total: 1,
		entries: []*wbUpdateEntry{
			{repo: repo, checked: true},
		},
	}
	st := &workbench{loaded: true, update: dlg}
	a := &App{palette: Light(), workbench: st}

	var canceled atomic.Bool
	cancel := func() { canceled.Store(true) }
	taskID := a.startBgTask(t("更新项目", "Update Project"), repo.displayName(), 1, cancel, withBgTaskOpen(func() {
		dlg.open = true
		st.update = dlg
		a.refreshModel()
	}))
	dlg.bgTaskID = taskID

	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.workspaceFooterBar()
		a.bgTasksOverlay()
		a.wbAllModals()
	}, 1200, 800)
	frame := func() {
		tt.Frame()
		tt.Frame()
	}
	frame()

	if err := tt.Click("后台运行"); err != nil {
		tst.Fatalf("click run in background: %v", err)
	}
	frame()
	if st.update != nil {
		tst.Fatal("dialog did not close after moving update to background")
	}
	if canceled.Load() {
		tst.Fatal("moving the update to background canceled the task")
	}
	if m := a.bgTaskState(); len(m.tasks) != 1 || m.tasks[0].Status != bgTaskRunning {
		tst.Fatalf("background task not running after backgrounding; tasks = %d", len(m.tasks))
	}

	if err := tt.Click(t("更新项目", "Update Project")); err != nil {
		tst.Fatalf("open background tasks panel: %v", err)
	}
	frame()
	mainTT := tt
	tt = settingsTaskDestination(tst, a, "tasks")
	if !tt.HasText("后台任务") {
		tst.Fatalf("background tasks panel did not open; texts = %v", tt.Texts())
	}
	if err := tt.Click("查看"); err != nil {
		tst.Fatalf("click view: %v", err)
	}
	frame()
	if a.settingsOpen {
		tst.Fatal("view action did not return to the main task")
	}
	tt = mainTT
	frame()
	if st.update != dlg || !dlg.open {
		tst.Fatal("view button did not reopen the update dialog")
	}

	if err := tt.Click("后台运行"); err != nil {
		tst.Fatalf("background reopened dialog: %v", err)
	}
	frame()
	if st.update != nil {
		tst.Fatal("update dialog stayed open after backgrounding again")
	}
	if err := tt.Click(t("更新项目", "Update Project")); err != nil {
		tst.Fatalf("reopen background tasks panel: %v", err)
	}
	frame()
	tt = settingsTaskDestination(tst, a, "tasks")
	if err := tt.Click("停止"); err != nil {
		tst.Fatalf("click stop in background manager: %v", err)
	}
	frame()
	if !canceled.Load() {
		tst.Fatal("stop button in background manager did not cancel the update")
	}
}

func TestUnifiedFloatingDockAndErrorLogs(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	a := &App{palette: Light()}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.workspaceFooterBar()
		a.bgTasksOverlay()
	}, 1000, 700)
	frame := func() {
		tt.Frame()
		tt.Frame()
	}
	frame()

	a.logBgEventNow(bgEventError, "Git", "更新项目", "23 成功，3 失败 (service-a, service-b, service-c): gitwrite: pull: merge conflict in main.go")
	frame()
	if got := a.bgTaskState().unreadErrors; got != 1 {
		tst.Fatalf("unreadErrors = %d, want 1", got)
	}
	if !tt.HasText("1") {
		tst.Fatalf("unread error badge missing; texts = %v", tt.Texts())
	}

	if err := tt.Click("日志中心"); err != nil {
		tst.Fatalf("click log center: %v", err)
	}
	frame()
	tt = settingsTaskDestination(tst, a, "logs")
	if got := a.bgTaskState().unreadErrors; got != 0 {
		tst.Fatalf("unreadErrors after opening logs = %d, want 0", got)
	}
	if !tt.HasText("日志与错误") {
		tst.Fatalf("logs panel missing; texts = %v", tt.Texts())
	}
	if tabRect, ok := tt.Find("日志与错误"); !ok {
		tst.Fatalf("active tab rect missing; texts = %v", tt.Texts())
	} else if got := homePixel(tt.Image(), int(tabRect.X+4), int(tabRect.Y+tabRect.H/2)); homeNear(got, a.settingsPalette().SettingsGround) {
		tst.Fatalf("active tab background %v blends into Settings ground %v in light mode", got, a.settingsPalette().SettingsGround)
	}
	if !tt.HasText("merge conflict in main.go") {
		tst.Fatalf("error detail missing; texts = %v", tt.Texts())
	}

	a.logBgEventNow(bgEventInfo, "Git", "抓取完成", "all remotes up to date")
	frame()
	if !tt.HasText("all remotes up to date") {
		tst.Fatalf("info event missing; texts = %v", tt.Texts())
	}

	if err := tt.Click("仅错误"); err != nil {
		tst.Fatalf("click errors only: %v", err)
	}
	frame()
	if tt.HasText("all remotes up to date") {
		tst.Fatalf("info event should be hidden with errors-only filter; texts = %v", tt.Texts())
	}
	if !tt.HasText("merge conflict in main.go") {
		tst.Fatalf("error detail hidden with errors-only filter; texts = %v", tt.Texts())
	}

	if err := tt.Click("清空日志"); err != nil {
		tst.Fatalf("click clear logs: %v", err)
	}
	frame()
	if got := len(a.bgTaskState().events); got != 0 {
		tst.Fatalf("events after clear = %d, want 0", got)
	}
}

func TestWorkspaceFooterBarScopedToMainCard(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	a := &App{
		palette:       Light(),
		activeMode:    workspace.Projects,
		railCollapsed: false,
		railWidth:     railWidth,
		projectList:   []projects.Project{{ID: "p1", Name: "my-app", Path: "/tmp/my-app"}},
	}
	tt := ui.NewTester(a.View, 1280, 820)
	tt.Frame()
	tt.Frame()

	tasks, ok := tt.Find("任务进度")
	if !ok {
		tst.Fatalf("footer task progress button missing; texts = %v", tt.Texts())
	}
	logs, ok := tt.Find("日志中心")
	if !ok {
		tst.Fatalf("footer log center button missing; texts = %v", tt.Texts())
	}
	minX := railWidth
	for _, tc := range []struct {
		name string
		rect ui.Rect
	}{
		{name: "任务进度", rect: tasks},
		{name: "日志中心", rect: logs},
	} {
		if tc.rect.X < minX {
			tst.Fatalf("%s X = %v, want >= %v (inside main card)", tc.name, tc.rect.X, minX)
		}
		if tc.rect.Y <= 750 {
			tst.Fatalf("%s Y = %v, want near bottom of window (> 750)", tc.name, tc.rect.Y)
		}
	}

	if err := tt.Click("日志中心"); err != nil {
		tst.Fatalf("click log center: %v", err)
	}
	tt.Frame()
	tt = settingsTaskDestination(tst, a, "logs")
	if !tt.HasText("日志与错误") {
		tst.Fatalf("logs panel missing; texts = %v", tt.Texts())
	}
}

func TestGitWorkbenchErrorsRouteToUnifiedLogs(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	a := &App{palette: Light()}
	taskID := a.startBgTask("拉取 service-a", "service-a", 1, func() {})
	a.finishBgTask(taskID, bgTaskFailed, "", "gitwrite: pull: network timeout")
	m := a.bgTaskState()
	if len(m.events) != 1 {
		tst.Fatalf("events after failed task = %d, want 1", len(m.events))
	}
	if ev := m.events[0]; ev.Level != bgEventError || ev.Source != "Git" || ev.Detail != "gitwrite: pull: network timeout" {
		tst.Fatalf("failed task event = %+v", ev)
	}
	if m.unreadErrors != 1 {
		tst.Fatalf("unreadErrors after failed task = %d, want 1", m.unreadErrors)
	}

	a.notifyToast(ui.Toast{Title: "连接失败", Description: "ssh handshake error", Type: "error"})
	m = a.bgTaskState()
	if len(m.events) != 2 {
		tst.Fatalf("events after error toast = %d, want 2", len(m.events))
	}
	if ev := m.events[0]; ev.Level != bgEventError || ev.Title != "连接失败" || ev.Detail != "ssh handshake error" {
		tst.Fatalf("toast event = %+v", ev)
	}

	root := filepath.Join(tst.TempDir(), "app-a")
	project := projects.Project{ID: "app-a", Name: "app-a", Path: root}
	repo := &wbRepo{project: project, root: root, branch: "main", loaded: true}
	a.projectList = []projects.Project{project}
	a.activeProject = project.ID
	a.workbench = &workbench{
		loaded:     true,
		allRepos:   []*wbRepo{repo},
		repos:      []*wbRepo{repo},
		stashFiles: map[string][]string{},
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.palette.Theme())
		a.bindUIContext()
		a.wbCommitForm()
	}, 420, 520)
	tt.Frame()
	tt.Frame()
	if tt.HasText("network timeout") || tt.HasText("gitwrite: pull") {
		tst.Fatalf("routed pull error leaked into commit form; texts = %v", tt.Texts())
	}
}

func TestSingleUnifiedFooterAcrossModes(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })
	settingsTestHome(tst)

	tst.Run("git workbench log", func(t *testing.T) {
		state := New()
		state.palette = Light()
		root := filepath.Join(t.TempDir(), "my-app")
		project := projects.Project{ID: "ws", Name: "my-app", Path: root}
		repo := &wbRepo{project: project, root: root, branch: "main", loaded: true}
		state.projectList = []projects.Project{project}
		state.activeProject = project.ID
		entries := make([]wbLogEntry, 80)
		for i := range entries {
			entries[i] = wbLogEntry{
				repo: repo,
				commit: protocol.GitCommit{
					Hash:       fmt.Sprintf("%040x", i),
					Subject:    fmt.Sprintf("commit-item-%02d", i),
					AuthorName: "tester",
				},
			}
		}
		state.workbench = &workbench{
			loaded: true,
			repos:  []*wbRepo{repo},
			log: &wbLog{
				repo:    root,
				repoKey: repo.key(),
				loaded:  true,
				entries: entries,
			},
		}
		// Seed the workbench before switching modes or opening its tab so no
		// real scan replaces the fixture.
		state.switchMode(workspace.Git)
		state.openWorkbenchTab()
		tt := ui.NewTester(state.View, 1280, 720)
		tt.Frame()
		tt.Frame()
		commits, ok := tt.Find("已加载 80 条提交")
		if !ok {
			t.Fatalf("commit summary missing; texts = %v", tt.Texts())
		}
		logs, ok := tt.Find("日志中心")
		if !ok {
			t.Fatalf("log center button missing; texts = %v", tt.Texts())
		}
		if delta := math.Abs(float64((commits.Y + commits.H/2) - (logs.Y + logs.H/2))); delta >= 8 {
			t.Fatalf("commit summary and log center are not in the same footer bar: delta=%.1f commits=%+v logs=%+v", delta, commits, logs)
		}
	})

	tst.Run("code reader", func(t *testing.T) {
		state := New()
		state.palette = Light()
		root := filepath.Join(t.TempDir(), "my-app")
		project := projects.Project{ID: "ws", Name: "my-app", Path: root}
		state.projectList = []projects.Project{project}
		state.activeProject = project.ID
		tab := &readerTab{projectID: project.ID, path: "docs/guide.md"}
		state.readerTabs = []*readerTab{tab}
		state.readerActive = tab
		state.previewPath = tab.path
		state.front = "reader"
		state.activeMode = workspace.Code
		tt := ui.NewTester(state.View, 1280, 720)
		tt.Frame()
		tt.Frame()
		crumb, ok := tt.Find("docs")
		if !ok {
			t.Fatalf("reader breadcrumb segment missing; texts = %v", tt.Texts())
		}
		logs, ok := tt.Find("日志中心")
		if !ok {
			t.Fatalf("log center button missing; texts = %v", tt.Texts())
		}
		if delta := math.Abs(float64((crumb.Y + crumb.H/2) - (logs.Y + logs.H/2))); delta >= 8 {
			t.Fatalf("reader breadcrumb and log center are not in the same footer bar: delta=%.1f crumb=%+v logs=%+v", delta, crumb, logs)
		}
	})
}
