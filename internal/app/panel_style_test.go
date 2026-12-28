package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/gitread"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func testerTextField(tt *ui.Tester, placeholder string) (ui.AccessInfo, bool) {
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Placeholder == placeholder {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func clickTesterTextField(t *testing.T, tt *ui.Tester, placeholder string) {
	t.Helper()
	info, ok := testerTextField(tt, placeholder)
	if !ok {
		t.Fatalf("text field %q missing; texts = %v", placeholder, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	tt.Frame()
	if active, _ := tt.TextInputActive(); !active {
		t.Fatalf("text field %q did not take focus", placeholder)
	}
}

func TestSharedPanelAppearance(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a := &App{palette: PaletteFor("", dark)}
		dock, settings, home := a.channelDockPalette(), a.settingsPalette(), homeTokensFor(dark)
		if settings.Surface != dock.Surface || settings.Ink != dock.Ink || settings.Hairline != dock.Hairline || settings.Brand != dock.Brand || settings.Selection != a.palette.SelectedRow || settings.Selection == settings.Hover {
			t.Errorf("inconsistent panel or selection colors (dark=%v)", dark)
		}
		if home.Card != dock.Surface || home.CardBorder != dock.Hairline || home.SendFill != dock.Brand || home.SendFill == home.SendGlyph {
			t.Errorf("inconsistent composer colors (dark=%v)", dark)
		}
	}
}

func TestPrimaryButtonDistinctAndChannelSearchScope(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		p := PaletteFor("", dark)
		fill, ink := p.primaryFill(), p.primaryInk()
		if fill == p.SelectedRow || fill == ink {
			tst.Errorf("primary fill must differ from selection row and ink (dark=%v): fill=%v row=%v ink=%v", dark, fill, p.SelectedRow, ink)
		}
		if got := contrastRatio(fill, ink); got < 4.5 {
			tst.Errorf("primary contrast %.2f, want at least 4.5 (dark=%v)", got, dark)
		}
	}

	a, ch, _, _ := policyTestApp(tst, nil)
	a.selectTopic(ch.ID, ch.Topics[0].ID)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.globalTabStrip, 640, 200)
	frame := func() { tt.Frame(); tt.Frame() }
	frame()

	label := tr("搜索当前话题 (⌘F)", "Search in topic (⌘F)")
	if _, ok := tt.Find(label); !ok {
		tst.Fatalf("search button missing in channel conversation; texts = %v", tt.Texts())
	}

	a.openProfilesDMModal()
	frame()
	if _, ok := tt.Find(label); ok {
		tst.Fatal("search button should not show in bot directory")
	}

	a.openCronDashboard("")
	frame()
	if _, ok := tt.Find(label); ok {
		tst.Fatal("search button should not show in scheduled tasks")
	}

	a.selectTopic(ch.ID, ch.Topics[0].ID)
	frame()
	if _, ok := tt.Find(label); !ok {
		tst.Fatalf("search button missing after returning to channel conversation; texts = %v", tt.Texts())
	}
}

func TestSettingsJSONDialogReopens(t *testing.T) {
	settingsTestHome(t)
	a := New()
	a.settingsOpen = true
	tt := ui.NewTester(a.settingsWindowView, 720, 640)
	tt.Frame()
	for i := 0; i < 2; i++ {
		if err := tt.Click("JSON"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText("settings.json") {
			t.Fatal("configuration did not open")
		}
		if i == 0 {
			tt.Key(0, ui.KeyEscape)
		} else {
			tt.ClickAt(ui.Point{X: 3, Y: 3})
		}
		tt.Frame()
		if a.settingsJSONOpen || tt.HasText("settings.json") || !a.settingsOpen {
			t.Fatal("dismissal should close only the configuration")
		}
	}
}

func TestQuitDialogReopensInMainView(t *testing.T) {
	settingsTestHome(t)
	a := New()
	tt := ui.NewTester(a.View, 1000, 720)
	tt.Frame()
	for n := 1; n <= 2; n++ {
		a.quitAsking = true
		a.showQuitDialog(n, true)
		tt.Frame()
		if !tt.HasText(quitDialogTitle(n)) {
			t.Fatal("main view did not show the current quit request")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if a.quitAsking || a.quit.open || a.readyToQuit || tt.HasText(quitDialogTitle(n)) {
			t.Fatal("cancel left a pending quit")
		}
	}
}

func assertDialogControlVisible(tst *testing.T, tt *ui.Tester, label string, w, h float32) {
	tst.Helper()
	r, ok := tt.Find(label)
	if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.Y < 0 || r.X+r.W > w || r.Y+r.H > h {
		tst.Errorf("%q outside %.0fx%.0f: %+v", label, w, h, r)
	}
}

func TestPushDialogResizesWithWindow(tst *testing.T) {
	a := &App{palette: Light(), workbench: &workbench{loaded: true, push: &wbPushDialog{open: true}}}
	tt := ui.NewTester(a.wbPushModal, 1200, 800)
	tt.Frame()
	tt.Resize(720, 480)
	tt.Frame()
	assertDialogControlVisible(tst, tt, t("推送提交", "Push Commits"), 720, 480)
	assertDialogControlVisible(tst, tt, t("取消", "Cancel"), 720, 480)
	assertDialogControlVisible(tst, tt, t("推送 0 仓库 (0 提交)", "Push 0 Repos (0)"), 720, 480)
}

func TestCronDialogResizeKeepsDraft(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	a.openCreateCronModal(ch.ID)
	tt := ui.NewTester(a.cronJobModal, 1200, 900)
	tt.Frame()
	tt.Type("日报")
	tt.Resize(540, 460)
	tt.Frame()
	tt.Type("巡检")
	tt.Frame()
	if a.channels.cron.modalName != "日报巡检" {
		tst.Fatal("resize interrupted the name input")
	}
	assertDialogControlVisible(tst, tt, t("新建定时任务", "New Scheduled Task"), 540, 460)
	assertDialogControlVisible(tst, tt, t("创建任务", "Create Task"), 540, 460)
}

func TestWorktreeGroupDialogActionsVisible(tst *testing.T) {
	oldForm, oldRemoval := groupForm, groupRemoval
	tst.Cleanup(func() { groupForm, groupRemoval = oldForm, oldRemoval })
	root := projects.Project{ID: "group", Name: "Group", Path: tst.TempDir()}
	a := &App{palette: Light(), projectList: []projects.Project{root}}
	groupForm = worktreeGroupForm{open: true, projectID: root.ID}
	groupRemoval = worktreeGroupRemoval{open: true, project: root}
	for i := 0; i < 30; i++ {
		name := "repo-" + strconv.Itoa(i)
		groupForm.members = append(groupForm.members, worktreeGroupMember{project: projects.Project{Name: name}, chosen: true})
		groupRemoval.details = append(groupRemoval.details, name)
	}
	tt := ui.NewTester(a.newWorktreeGroupDialog, 720, 520)
	tt.Frame()
	tt.Type("feature")
	tt.Frame()
	assertDialogControlVisible(tst, tt, t("创建工作树组", "Create Group"), 720, 520)
	if groupForm.name != "feature" {
		tst.Fatal("name field lost focus")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if groupForm.open {
		tst.Fatal("create dialog did not dismiss")
	}
	tt = ui.NewTester(a.removeWorktreeGroupDialog, 720, 520)
	tt.Frame()
	assertDialogControlVisible(tst, tt, t("确认移除", "Remove"), 720, 520)
	if err := tt.Click(t("取消", "Cancel")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if groupRemoval.open {
		tst.Fatal("remove dialog did not dismiss")
	}
}

func TestSharedUpdateStrategyControl(tst *testing.T) {
	for _, dark := range []bool{false, true} {
		p := PaletteFor("", dark)
		dlg := &wbUpdateDialog{open: true}
		a := &App{palette: p, workbench: &workbench{loaded: true, update: dlg}}
		tt := ui.NewTester(func() { ui.Current().SetTheme(p.Theme()); a.wbUpdateModal() }, 800, 600)
		tt.Frame()
		for _, label := range []string{t("变基", "Rebase"), t("合并", "Merge")} {
			previous := dlg.rebase
			if err := tt.Click(label); err != nil {
				tst.Fatal(err)
			}
			tt.Frame()
			if previous == dlg.rebase {
				tst.Fatalf("strategy did not change on %q", label)
			}
			r, ok := tt.Find(label)
			if !ok || !homeNear(homePixel(tt.Image(), int(r.X+5), int(r.Y+r.H/2)), p.SelectedRow) {
				tst.Errorf("missing selected background on %q (dark=%v)", label, dark)
			}
		}
	}
}

func TestUpdateDialogProgressAndLogRendering(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	p := Light()
	makeRepo := func(name string) *wbRepo {
		root := filepath.Join(tst.TempDir(), name)
		return &wbRepo{
			project:  projects.Project{ID: name, Name: name, Path: root},
			root:     root,
			branch:   "main",
			upstream: "origin/main",
			loaded:   true,
		}
	}
	doneRepo := makeRepo("backend-api")
	runningRepo := makeRepo("frontend-web")
	failedRepo := makeRepo("shared-lib")
	dlg := &wbUpdateDialog{
		open:        true,
		busy:        true,
		done:        1,
		total:       3,
		progressRev: 1,
		entries: []*wbUpdateEntry{
			{repo: doneRepo, checked: true, state: wbUpdateDone, detail: "Already up to date."},
			{repo: runningRepo, checked: true, state: wbUpdateRunning},
			{repo: failedRepo, checked: true, state: wbUpdateFailed, detail: "network unreachable"},
		},
		logs: []string{
			"[10:00:01] [backend-api] ✓ Already up to date.",
			"[10:00:02] [frontend-web] 开始拉取…",
			"[10:00:03] [shared-lib] ✗ 网络不可达，稍后重试。",
		},
	}
	a := &App{palette: p, workbench: &workbench{loaded: true, update: dlg}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(p.Theme())
		a.bindUIContext()
		a.wbUpdateModal()
	}, 800, 600)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("更新项目") {
		tst.Fatalf("update dialog title missing; texts = %v", tt.Texts())
	}
	if tt.HasText("(Update Project)") {
		tst.Fatalf("update dialog title still has mixed parenthetical English; texts = %v", tt.Texts())
	}
	for _, want := range []string{
		"拉取进度 1/3",
		"拉取中…",
		"已完成",
		"失败",
		"[backend-api] ✓ Already up to date.",
		"[shared-lib] ✗ 网络不可达，稍后重试。",
	} {
		if !tt.HasText(want) {
			tst.Fatalf("update dialog missing %q; texts = %v", want, tt.Texts())
		}
	}
}

func TestProjectAndPasswordDialogsDismissAndReopen(t *testing.T) {
	settingsTestHome(t)
	a := New()
	project := projects.Project{ID: "p1", Name: "demo", Path: "/tmp/demo", Remote: "box"}
	a.projectList = []projects.Project{project}
	tt := ui.NewTester(func() {
		a.bindUIContext()
		a.projectDialogs()
		a.remotePasswordModal()
	}, 900, 700)
	frame := func() {
		tt.Frame()
		tt.Frame()
	}
	frame()
	st := a.uiSt()

	checkVisible := func(label string, want bool) {
		t.Helper()
		frame()
		if got := tt.HasText(label); got != want {
			t.Fatalf("dialog %q visible=%v, want %v; texts = %v", label, got, want, tt.Texts())
		}
	}
	dismiss := func(method string) {
		t.Helper()
		if method == "escape" {
			tt.Key(0, ui.KeyEscape)
		} else {
			tt.ClickAt(ui.Point{X: 3, Y: 3})
		}
		frame()
	}

	renameTitle := tr("重命名项目", "Rename project")
	for i := 0; i < 2; i++ {
		a.beginRename(project)
		checkVisible(renameTitle, true)
		method := "escape"
		if i == 1 {
			method = "backdrop"
		}
		dismiss(method)
		if st.renameID != "" {
			t.Fatalf("rename dialog left state after %s: %q", method, st.renameID)
		}
		checkVisible(renameTitle, false)
	}

	addChoiceTitle := tr("添加项目", "Add project")
	for i := 0; i < 2; i++ {
		st.addChoiceOpen = true
		checkVisible(addChoiceTitle, true)
		method := "backdrop"
		if i == 1 {
			method = "escape"
		}
		dismiss(method)
		if st.addChoiceOpen {
			t.Fatalf("add-choice dialog left state after %s", method)
		}
		checkVisible(addChoiceTitle, false)
	}

	settingsTitle := tr("项目设置", "Project Settings")
	for i := 0; i < 2; i++ {
		a.beginProjectSettings(project)
		checkVisible(settingsTitle, true)
		method := "escape"
		if i == 1 {
			method = "backdrop"
		}
		dismiss(method)
		if st.settingsID != "" {
			t.Fatalf("project settings dialog left state after %s: %q", method, st.settingsID)
		}
		checkVisible(settingsTitle, false)
	}

	removeTitle := tr("移除项目", "Remove project")
	for i := 0; i < 2; i++ {
		st.removeID, st.removeName = project.ID, project.Name
		checkVisible(removeTitle, true)
		method := "backdrop"
		if i == 1 {
			method = "escape"
		}
		dismiss(method)
		if st.removeID != "" {
			t.Fatalf("remove dialog left state after %s: %q", method, st.removeID)
		}
		checkVisible(removeTitle, false)
	}

	const host = "password-host.invalid"
	passwordTitle := tr("SSH 密码", "SSH password")
	for i := 0; i < 2; i++ {
		a.pwModalHost = host
		checkVisible(passwordTitle, true)
		if !tt.HasText(host) {
			t.Fatalf("password dialog lost host %q; texts = %v", host, tt.Texts())
		}
		method := "escape"
		if i == 1 {
			method = "backdrop"
		}
		dismiss(method)
		if a.pwModalHost != "" {
			t.Fatalf("password dialog left state after %s: %q", method, a.pwModalHost)
		}
		checkVisible(passwordTitle, false)
	}
}

func TestNoPrivateNamesInUIPlaceholders(t *testing.T) {
	forbidden := []string{
		"keban", "客伴", "xiaoduo", "晓多", "zhike", "xqc", "fishpond",
		"ecrobot", "/Users/", "/home/wu", "wujianhua", "VibeCodeProjects",
		"galaxy-tx",
	}
	var files []string
	for _, pattern := range []string{"*.go", filepath.Join("..", "channels", "*.go")} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matches...)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content := strings.ToLower(string(data))
		for _, token := range forbidden {
			if strings.Contains(content, strings.ToLower(token)) {
				t.Errorf("%s: forbidden private token %q", path, token)
			}
		}
		for _, pathToken := range []string{"/reminder", "backend/reminder"} {
			if strings.Contains(content, pathToken) {
				t.Errorf("%s: forbidden project path token %q", path, pathToken)
			}
		}
	}

	settingsTestHome(t)
	a := New()
	st := a.uiSt()
	st.remoteOpen = true
	st.machineProject = true
	st.setHost = "dev-server"
	tt := ui.NewTester(func() {
		a.bindUIContext()
		a.projectDialogs()
	}, 900, 700)
	tt.Frame()
	tt.Frame()
	got := map[string]bool{}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && strings.TrimSpace(info.Placeholder) != "" {
			got[info.Placeholder] = true
		}
	}
	for _, want := range []string{
		tr("例如：api-server（留空使用目录名）", "e.g. api-server (optional)"),
		tr("例如：/home/dev/my-app", "e.g. /home/dev/my-app"),
	} {
		if !got[want] {
			t.Fatalf("add remote dialog missing placeholder %q; placeholders = %v", want, got)
		}
	}
}

func TestThreadComposerCmdEnterSends(t *testing.T) {
	a, ch, _, _ := policyTestApp(t, nil)
	st := a.channels
	drv := &stubChannelDriver{}
	st.hub = channels.NewHub(st.store, drv, nil)
	threadTop, err := st.store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "线程回复", Kind: channels.TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := st.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	curTopic, ok := fresh.TopicByID(threadTop.ID)
	if !ok {
		t.Fatalf("thread topic %s missing from channel", threadTop.ID)
	}
	latest := func() (channels.Channel, channels.Topic) {
		c, err := st.store.GetChannel(ch.ID)
		if err != nil {
			return fresh, curTopic
		}
		if tp, ok := c.TopicByID(threadTop.ID); ok {
			return c, tp
		}
		return c, curTopic
	}
	draft := st.draftPtr(threadTop.ID)
	*draft = "话题里的回复"
	tt := ui.NewTester(func() {
		a.bindUIContext()
		a.channelThreadComposer(fresh, curTopic, latest)
	}, 800, 360)
	tt.Frame()

	placeholder := tr("在话题中回复…", "Reply in thread…")
	assertSent := func(want string) {
		t.Helper()
		tt.Frame()
		if *draft != "" {
			t.Fatalf("draft not cleared after %q: %q", want, *draft)
		}
		msgs, err := st.store.ListTopicMessages(threadTop.ID, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range msgs {
			if msg.Text == want {
				return
			}
		}
		t.Fatalf("thread reply %q not stored; msgs = %+v", want, msgs)
	}

	clickTesterTextField(t, tt, placeholder)
	tt.Key(ui.Cmd, ui.KeyEnter)
	assertSent("话题里的回复")

	*draft = "第二条话题回复"
	tt.Frame()
	clickTesterTextField(t, tt, placeholder)
	tt.Key(ui.Ctrl, ui.KeyEnter)
	assertSent("第二条话题回复")
}

func TestTerminalFindBarEscapeCloses(t *testing.T) {
	a := &App{palette: Light(), findOpen: true, findQuery: "needle"}
	tab := &Tab{}
	tt := ui.NewTester(func() {
		a.bindUIContext()
		a.findBarView(tab)
	}, 1000, 120)
	tt.Frame()

	placeholder := tr("在终端里搜索", "Search the terminal")
	field, ok := testerTextField(tt, placeholder)
	if !ok {
		t.Fatalf("terminal find input missing; texts = %v", tt.Texts())
	}
	if active, _ := tt.TextInputActive(); !active {
		clickTesterTextField(t, tt, placeholder)
	}
	centerY := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	fieldY := centerY(field.Bounds)
	for _, label := range []string{
		tr("下一个", "Next"),
		tr("上一个", "Previous"),
		tr("关闭", "Close"),
	} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("find bar button %q missing; texts = %v", label, tt.Texts())
		}
		if diff := centerY(r) - fieldY; diff > 2 || diff < -2 {
			t.Fatalf("find bar button %q not on input row: buttonY=%.1f inputY=%.1f", label, centerY(r), fieldY)
		}
	}

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	// The terminal find bar state lives on App even when mounted for one tab.
	if a.findOpen || a.findQuery != "" || a.findStatus != "" {
		t.Fatalf("Escape did not close terminal find bar: open=%v query=%q status=%q", a.findOpen, a.findQuery, a.findStatus)
	}
}

func TestSymbolsDialogArrowKeysFromInput(t *testing.T) {
	items := []lsp.Symbol{
		{Name: "alpha", Kind: 12, URI: "file:///tmp/a.go", Range: lsp.Range{Start: lsp.Position{Line: 0}, End: lsp.Position{Line: 0, Character: 5}}},
		{Name: "beta", Kind: 13, URI: "file:///tmp/a.go", Range: lsp.Range{Start: lsp.Position{Line: 2}, End: lsp.Position{Line: 2, Character: 4}}},
		{Name: "gamma", Kind: 23, URI: "file:///tmp/b.go", Range: lsp.Range{Start: lsp.Position{Line: 4}, End: lsp.Position{Line: 4, Character: 5}}},
		{Name: "delta", Kind: 6, URI: "file:///tmp/b.go", Range: lsp.Range{Start: lsp.Position{Line: 6}, End: lsp.Position{Line: 6, Character: 5}}},
	}
	a := &App{palette: Light(), symbolsOpen: true, symbolsItems: items}
	tt := ui.NewTester(func() {
		a.bindUIContext()
		a.symbolsDialogView()
	}, 720, 520)
	tt.Frame()

	clickTesterTextField(t, tt, tr("筛选符号名称…", "Filter symbols…"))
	steps := []struct {
		key  ui.Key
		want int
	}{
		{ui.KeyDown, 1},
		{ui.KeyDown, 2},
		{ui.KeyUp, 1},
		{ui.KeyUp, 0},
		{ui.KeyUp, len(items) - 1},
		{ui.KeyDown, 0},
	}
	for _, step := range steps {
		tt.Key(0, step.key)
		if a.symbolsIndex != step.want {
			t.Fatalf("arrow key %v left symbolsIndex=%d, want %d", step.key, a.symbolsIndex, step.want)
		}
		if active, _ := tt.TextInputActive(); !active {
			t.Fatalf("symbol search input lost focus after %v", step.key)
		}
	}
	if !a.symbolsOpen {
		t.Fatal("symbols dialog should stay open while navigating")
	}
}

func TestFeishuTopicModalStaysOpenOnRefresh(t *testing.T) {
	a, cur, _ := newFakeFeishuApp(t, feishuViewState{
		App:        "cli_demo",
		Enabled:    true,
		Connection: "online",
		Bindings:   map[string]feishuBinding{},
	}, nil)
	ch, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: "CodeBay", Name: "研发"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	f := a.feishuState()
	cur.Bindings[ch.ID] = feishuBinding{
		Chat:  "oc_123",
		Owner: "ou_owner",
		feishuOptions: feishuOptions{
			Enabled: true, Notify: true, Reply: true,
		},
	}
	channelsWithLink := func(paused bool) []feishuChannelInfo {
		return []feishuChannelInfo{{
			ID: ch.ID, Name: ch.Name, Project: ch.ProjectKey,
			Topics: []feishuTopicInfo{{
				ID: top.ID, Title: top.Title,
				Link: &feishuLink{Root: "om_root", Paused: paused},
			}},
		}}
	}
	cur.Channels = channelsWithLink(false)
	f.view.Bindings = map[string]feishuBinding{ch.ID: cur.Bindings[ch.ID]}
	f.view.Channels = channelsWithLink(false)
	f.loaded = true
	a.selectTopic(ch.ID, top.ID)
	a.openFeishuTopicModal(ch.ID, top.ID)

	tt := ui.NewTester(bindTestView(a, func() { a.feishuTopicModal() }), 900, 720)
	waitForCondition(t, tt, func() bool {
		return tt.HasText(tr("暂停同步", "Pause")) && !f.loading
	}, "topic modal open")
	if !f.topicModalOpen || !tt.HasText(tr("飞书同步", "Feishu sync")) {
		t.Fatalf("topic modal not open; open=%v texts=%v", f.topicModalOpen, tt.Texts())
	}

	cur.Channels = channelsWithLink(true)
	a.feishuRefresh()
	waitForCondition(t, tt, func() bool {
		return !f.loading && tt.HasText(tr("恢复同步", "Resume"))
	}, "refreshed modal stays open")
	if !f.topicModalOpen || !tt.HasText(tr("飞书同步", "Feishu sync")) {
		t.Fatalf("refresh dismissed topic modal; open=%v texts=%v", f.topicModalOpen, tt.Texts())
	}
	for i := 0; i < 3; i++ {
		f.notice = "后台刷新"
		a.notifyFeishuUI()
		tt.Frame()
		if !f.topicModalOpen || !tt.HasText(tr("飞书同步", "Feishu sync")) || !tt.HasText(tr("恢复同步", "Resume")) {
			t.Fatalf("signal bump %d dismissed or rebuilt away topic modal; open=%v texts=%v", i, f.topicModalOpen, tt.Texts())
		}
	}
}

func TestGitWorkbenchChevronAndRebaseArrowClicks(t *testing.T) {
	a := &App{palette: Light()}
	repoProject := projects.Project{ID: "repo-a", Name: "alpha", Path: "/tmp/codebay-alpha"}
	repo := &wbRepo{
		project: repoProject,
		// Leave root empty so selecting the repo does not start a log scan.
		root:   "",
		branch: "main",
		loaded: true,
		changes: []gitread.FileChange{{
			Path: "main.go", Kind: gitread.Modified, Area: gitread.Unstaged,
		}},
	}
	a.activeProject = "some-other-project"
	a.workbench = &workbench{loaded: true, active: "/tmp/codebay-other", repos: []*wbRepo{repo}}
	a.wbInitMaps()
	tt := ui.NewTester(func() {
		a.bindUIContext()
		a.wbStagingGroup("unstaged", tr("未暂存 / 未跟踪", "Unstaged / Untracked"), false, true, "")
	}, 560, 320)
	tt.Frame()

	repoName := repo.displayName()
	repoKey := "unstaged:" + repo.key()
	branchLabel := "⎇ main"
	if _, ok := tt.Find(branchLabel); !ok {
		t.Fatalf("repo header row missing; texts = %v", tt.Texts())
	}
	if err := tt.Click(repoName); err != nil {
		t.Fatalf("repo chevron missing: %v", err)
	}
	tt.Frame()
	if !a.workbench.collapsedRepos[repoKey] {
		t.Fatal("repo chevron click did not collapse the repo")
	}
	if err := tt.Click(branchLabel); err != nil {
		t.Fatalf("repo header row missing after chevron click: %v", err)
	}
	tt.Frame()
	if a.workbench.active != repoProject.Path {
		t.Fatalf("repo row click after chevron did not select repo: active=%q", a.workbench.active)
	}
	a.workbench.active = "/tmp/codebay-other"
	a.workbench.busy = true // keep the checkbox from starting a real git write
	branchRect, ok := tt.Find(branchLabel)
	if !ok {
		t.Fatalf("repo header row missing before checkbox click; texts = %v", tt.Texts())
	}
	clickedCheckbox := false
	for _, info := range tt.AccessAll() {
		if info.Role != ui.RoleCheckBox {
			continue
		}
		cy := info.Bounds.Y + info.Bounds.H/2
		if cy < branchRect.Y-2 || cy > branchRect.Y+branchRect.H+2 {
			continue
		}
		tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: cy})
		tt.Frame()
		checked := false
		for _, after := range tt.AccessAll() {
			if after.Role == ui.RoleCheckBox && after.Checked {
				checked = true
				break
			}
		}
		if !checked {
			t.Fatal("repo checkbox click did not toggle its checked state")
		}
		clickedCheckbox = true
		break
	}
	if !clickedCheckbox {
		t.Fatal("repo header checkbox missing")
	}
	if err := tt.Click(branchLabel); err != nil {
		t.Fatalf("repo header row missing after checkbox click: %v", err)
	}
	tt.Frame()
	if a.workbench.active != repoProject.Path {
		t.Fatalf("repo row click after checkbox did not select repo: active=%q", a.workbench.active)
	}

	// Rebase rows: moving with the chevron buttons must win over the row click.
	ra := &App{palette: Light()}
	upPlan := &wbRebasePlan{
		selected: 1,
		entries: []wbRebaseEntry{
			{Hash: "1111111111111111111111111111111111111111", Subject: "one", Action: "pick"},
			{Hash: "2222222222222222222222222222222222222222", Subject: "two", Action: "pick"},
		},
	}
	up := ui.NewTester(func() {
		ra.bindUIContext()
		ra.wbRebaseRow(upPlan, 1)
	}, 620, 120)
	up.Frame()
	if err := up.Click(tr("上移", "Move up")); err != nil {
		t.Fatalf("move up chevron missing: %v; texts = %v", err, up.Texts())
	}
	up.Frame()
	if upPlan.selected != 0 || upPlan.entries[0].Subject != "two" || upPlan.entries[1].Subject != "one" {
		t.Fatalf("move up overwritten: selected=%d entries=%+v", upPlan.selected, upPlan.entries)
	}

	downPlan := &wbRebasePlan{
		selected: 0,
		entries: []wbRebaseEntry{
			{Hash: "3333333333333333333333333333333333333333", Subject: "one", Action: "pick"},
			{Hash: "4444444444444444444444444444444444444444", Subject: "two", Action: "pick"},
		},
	}
	down := ui.NewTester(func() {
		ra.bindUIContext()
		ra.wbRebaseRow(downPlan, 0)
	}, 620, 120)
	down.Frame()
	if err := down.Click(tr("下移", "Move down")); err != nil {
		t.Fatalf("move down chevron missing: %v; texts = %v", err, down.Texts())
	}
	down.Frame()
	if downPlan.selected != 1 || downPlan.entries[0].Subject != "two" || downPlan.entries[1].Subject != "one" {
		t.Fatalf("move down overwritten: selected=%d entries=%+v", downPlan.selected, downPlan.entries)
	}
}

func TestGitWorkbenchCheckboxImmediateOptimisticUpdate(t *testing.T) {
	// Pure optimistic transitions: stage unstaged, stage untracked, keep
	// conflicts/non-matching rows, and deduplicate both directions.
	input := []gitread.FileChange{
		{Path: "a.go", Kind: gitread.Modified, Area: gitread.Unstaged},
		{Path: "new.txt", Kind: gitread.Untracked, Area: gitread.UntrackedArea},
		{Path: "conflict.go", Kind: gitread.Unmerged, Area: gitread.Conflicted},
		{Path: "b.go", Kind: gitread.Modified, Area: gitread.Unstaged},
	}
	staged := wbApplyOptimisticStage(input, []string{"a.go", "new.txt", "conflict.go"}, true)
	byPath := map[string]gitread.FileChange{}
	for _, ch := range staged {
		byPath[ch.Path] = ch
	}
	if got := byPath["a.go"]; got.Area != gitread.Staged || got.Kind != gitread.Modified {
		t.Fatalf("staged a.go = %+v, want Staged Modified", got)
	}
	if got := byPath["new.txt"]; got.Area != gitread.Staged || got.Kind != gitread.Added {
		t.Fatalf("staged new.txt = %+v, want Staged Added", got)
	}
	if got := byPath["conflict.go"]; got.Area != gitread.Conflicted {
		t.Fatalf("conflict.go = %+v, want untouched Conflicted", got)
	}
	if got := byPath["b.go"]; got.Area != gitread.Unstaged {
		t.Fatalf("b.go = %+v, want untouched Unstaged", got)
	}
	if input[0].Area != gitread.Unstaged {
		t.Fatal("wbApplyOptimisticStage mutated its input slice")
	}

	dedupStage := wbApplyOptimisticStage([]gitread.FileChange{
		{Path: "a.go", Kind: gitread.Modified, Area: gitread.Staged},
		{Path: "a.go", Kind: gitread.Modified, Area: gitread.Unstaged},
	}, []string{"a.go"}, true)
	if len(dedupStage) != 1 || dedupStage[0].Area != gitread.Staged {
		t.Fatalf("staged dedup = %+v, want one Staged row", dedupStage)
	}

	unstaged := wbApplyOptimisticStage([]gitread.FileChange{
		{Path: "a.go", Kind: gitread.Added, Area: gitread.Staged},
		{Path: "b.go", Kind: gitread.Modified, Area: gitread.Staged},
	}, []string{"a.go"}, false)
	byPath = map[string]gitread.FileChange{}
	for _, ch := range unstaged {
		byPath[ch.Path] = ch
	}
	if got := byPath["a.go"]; got.Area != gitread.Unstaged {
		t.Fatalf("unstaged a.go = %+v, want Unstaged", got)
	}
	if got := byPath["b.go"]; got.Area != gitread.Staged {
		t.Fatalf("b.go = %+v, want untouched Staged", got)
	}

	dedupUnstage := wbApplyOptimisticStage([]gitread.FileChange{
		{Path: "a.go", Kind: gitread.Modified, Area: gitread.Staged},
		{Path: "a.go", Kind: gitread.Modified, Area: gitread.Unstaged},
	}, []string{"a.go"}, false)
	if len(dedupUnstage) != 1 || dedupUnstage[0].Area != gitread.Unstaged {
		t.Fatalf("unstaged dedup = %+v, want one Unstaged row", dedupUnstage)
	}

	// UI: hold stageMu so both background workers stay queued while we assert
	// that each checkbox click is applied optimistically and immediately.
	a := &App{palette: Light()}
	project := projects.Project{
		ID:   "repo-opt",
		Name: "opt",
		Path: filepath.Join(t.TempDir(), "not-a-repo"),
	}
	repo := &wbRepo{
		project: project,
		branch:  "main",
		loaded:  true,
		changes: []gitread.FileChange{
			{Path: "a.go", Kind: gitread.Modified, Area: gitread.Unstaged},
			{Path: "b.go", Kind: gitread.Modified, Area: gitread.Unstaged},
		},
	}
	a.activeProject = "some-other-project"
	wb := &workbench{loaded: true, active: "/tmp/codebay-other", repos: []*wbRepo{repo}}
	a.workbench = wb
	a.wbInitMaps()
	tt := ui.NewTester(func() {
		a.bindUIContext()
		watchModel(a, func() int { return a.workbench.treeRevision }, func(int) { a.wbCommitTree() })
	}, 560, 380)
	tt.Frame()

	rowCheckbox := func(name string) ui.AccessInfo {
		t.Helper()
		r, ok := tt.Find(name)
		if !ok {
			t.Fatalf("file row %q missing; texts = %v", name, tt.Texts())
		}
		for _, info := range tt.AccessAll() {
			if info.Role != ui.RoleCheckBox {
				continue
			}
			cy := info.Bounds.Y + info.Bounds.H/2
			if cy < r.Y-2 || cy > r.Y+r.H+2 || info.Bounds.X >= r.X {
				continue
			}
			return info
		}
		t.Fatalf("checkbox for row %q missing; row = %+v", name, r)
		return ui.AccessInfo{}
	}
	clickRowCheckbox := func(name string) {
		t.Helper()
		box := rowCheckbox(name)
		tt.ClickAt(ui.Point{X: box.Bounds.X + box.Bounds.W/2, Y: box.Bounds.Y + box.Bounds.H/2})
		tt.Frame()
		tt.Frame()
	}
	if wb.treeScroll.Y() != 0 {
		t.Fatalf("fresh workbench tree scroll = %v, want 0", wb.treeScroll.Y())
	}

	wb.stageMu.Lock()
	locked := true
	defer func() {
		if locked {
			wb.stageMu.Unlock()
		}
	}()

	clickRowCheckbox("a.go")
	if wb.busy {
		t.Fatal("staging set st.busy, which remounts the sidebar and drops rapid clicks")
	}
	if got := repo.changes[0]; got.Path != "a.go" || got.Area != gitread.Staged {
		t.Fatalf("a.go not immediately staged: %+v", repo.changes)
	}
	if got := repo.changes[1]; got.Path != "b.go" || got.Area != gitread.Unstaged {
		t.Fatalf("b.go changed prematurely: %+v", repo.changes)
	}
	if !rowCheckbox("a.go").Checked {
		t.Fatal("a.go checkbox did not render checked after click")
	}

	// Clicking b.go immediately after must not be dropped or lose a.go.
	clickRowCheckbox("b.go")
	if len(repo.changes) != 2 {
		t.Fatalf("changes = %+v, want two staged rows", repo.changes)
	}
	for _, ch := range repo.changes {
		if ch.Area != gitread.Staged {
			t.Fatalf("%s = %+v, want Staged", ch.Path, ch)
		}
	}
	for _, name := range []string{"a.go", "b.go"} {
		if !rowCheckbox(name).Checked {
			t.Fatalf("%s checkbox not checked while background ops are queued", name)
		}
	}
	if wb.treeRevision != 2 {
		t.Fatalf("treeRevision = %d, want 2 optimistic bumps before workers run", wb.treeRevision)
	}

	wb.stageMu.Unlock()
	locked = false
	// Both queued workers fail fast (the path is not a repository) and post
	// their errors; each post bumps treeRevision once more.
	dockWait(t, "optimistic stage workers to settle", func() bool {
		tt.Frame()
		return wb.treeRevision >= 4
	})
	wb.stageMu.Lock()
	wb.stageMu.Unlock()
	tt.Frame()
	if wb.statusErr || wb.status != "" {
		t.Fatal("failed background stage should route to unified logs instead of inline status")
	}
	if m := a.bgTaskState(); len(m.events) == 0 || m.events[0].Level != bgEventError || m.events[0].Source != "Git" {
		t.Fatalf("failed background stage did not record unified error event: %+v", m.events)
	}
}

func TestGitWorkbenchFolderGroupFilterAndTooltips(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	ws := filepath.Join(tst.TempDir(), "ws")
	cases := []struct {
		name string
		repo string
		want string
	}{
		{"second-level folder", filepath.Join(ws, "keban", "keban-admin"), "keban"},
		{"deep nested", filepath.Join(ws, "reminder", "sub", "api"), "reminder"},
		{"direct child repo", filepath.Join(ws, "solo-repo"), ""},
		{"workspace root", ws, ""},
		{"outside workspace", filepath.Join(filepath.Dir(ws), "other", "repo"), ""},
	}
	for _, tc := range cases {
		if got := wbRepoFolderGroup(ws, tc.repo); got != tc.want {
			tst.Errorf("%s: wbRepoFolderGroup(%q, %q) = %q, want %q", tc.name, ws, tc.repo, got, tc.want)
		}
	}

	workspaceProject := projects.Project{ID: "ws", Name: "WS", Path: ws}
	makeRepo := func(rel string) *wbRepo {
		path := filepath.Join(ws, filepath.FromSlash(rel))
		return &wbRepo{
			project: projects.Project{ID: "r-" + rel, Name: filepath.Base(path), Path: path},
			branch:  "main",
			loaded:  true,
			changes: []gitread.FileChange{{Path: "a.go", Kind: gitread.Modified, Area: gitread.Unstaged}},
		}
	}
	kebanAdmin := makeRepo("keban/keban-admin")
	kebanSvc := makeRepo("keban/svc/api")
	reminderAPI := makeRepo("reminder/api")
	solo := makeRepo("solo")
	allRepos := []*wbRepo{kebanAdmin, kebanSvc, reminderAPI, solo}

	a := &App{palette: Light(), projectList: []projects.Project{workspaceProject}, activeProject: workspaceProject.ID}
	a.workbench = &workbench{
		loaded:          true,
		allRepos:        allRepos,
		repos:           allRepos,
		active:          reminderAPI.project.Path,
		stashFiles:      map[string][]string{},
		collapsedGroups: map[string]bool{},
		collapsedRepos:  map[string]bool{},
		collapsedDirs:   map[string]bool{},
	}

	a.wbSetFolderGroup("keban")
	if a.workbench.folderGroup != "keban" {
		tst.Fatalf("folderGroup = %q, want keban", a.workbench.folderGroup)
	}
	if len(a.workbench.repos) != 2 {
		tst.Fatalf("keban repos = %d, want 2", len(a.workbench.repos))
	}
	for _, repo := range a.workbench.repos {
		if got := wbRepoFolderGroup(ws, repo.project.Path); got != "keban" {
			tst.Fatalf("filtered repo %q belongs to %q, want keban", repo.project.Path, got)
		}
	}
	activeInGroup := false
	for _, repo := range a.workbench.repos {
		if filepath.Clean(repo.project.Path) == a.workbench.active {
			activeInGroup = true
		}
	}
	if !activeInGroup {
		tst.Fatalf("active repo %q is not in the filtered folder group", a.workbench.active)
	}

	a.wbSetFolderGroup("")
	if len(a.workbench.repos) != len(allRepos) || a.workbench.folderGroup != "" {
		tst.Fatalf("resetting folder group: folderGroup=%q repos=%d, want %d", a.workbench.folderGroup, len(a.workbench.repos), len(allRepos))
	}

	a.wbSetFolderGroup("missing-group")
	if a.workbench.folderGroup != "" || len(a.workbench.repos) != len(allRepos) {
		tst.Fatalf("missing folder group should reset to all repos: folderGroup=%q repos=%d", a.workbench.folderGroup, len(a.workbench.repos))
	}

	// Commit form under Chinese locale must translate the inline amend checkbox.
	formApp := &App{palette: Light(), projectList: []projects.Project{workspaceProject}, activeProject: workspaceProject.ID}
	formRepo := &wbRepo{project: workspaceProject, branch: "main", loaded: true}
	formApp.workbench = &workbench{
		loaded:     true,
		allRepos:   []*wbRepo{formRepo},
		repos:      []*wbRepo{formRepo},
		stashFiles: map[string][]string{},
	}
	formTT := ui.NewTester(func() {
		formApp.bindUIContext()
		formApp.wbCommitForm()
	}, 420, 520)
	formTT.Frame()
	formTT.Frame()
	if !formTT.HasText("修补提交") {
		tst.Fatalf("commit form missing Chinese amend label; texts = %v", formTT.Texts())
	}
	if _, ok := formTT.Find("Amend"); ok {
		tst.Fatalf("commit form still renders bare English Amend; texts = %v", formTT.Texts())
	}

	// Scope header toolbar buttons expose labels and tooltips.
	scopeApp := &App{palette: Light(), projectList: []projects.Project{workspaceProject}, activeProject: workspaceProject.ID}
	scopeApp.workbench = &workbench{
		loaded:          true,
		treeMode:        true,
		treeScroll:      *ui.NewScrollState(),
		allRepos:        allRepos,
		repos:           allRepos,
		active:          kebanAdmin.project.Path,
		stashFiles:      map[string][]string{},
		collapsedGroups: map[string]bool{},
		collapsedRepos:  map[string]bool{},
		collapsedDirs:   map[string]bool{},
	}
	scopeTT := ui.NewTester(func() {
		scopeApp.bindUIContext()
		scopeApp.wbScopeHeader()
	}, 340, 420)
	scopeTT.Frame()
	scopeTT.Frame()
	if !scopeTT.HasText("全部仓库 (4)") {
		tst.Fatalf("scope header missing all-repos capsule; texts = %v", scopeTT.Texts())
	}
	wantTips := []string{
		t("切换为扁平列表", "Switch to flat list"),
		t("全部折叠 / 展开", "Collapse / Expand all"),
		t("回滚改动…", "Rollback changes…"),
		t("贮藏改动…", "Stash changes…"),
		t("刷新全部仓库 (⌘R)", "Refresh all repositories (⌘R)"),
	}
	// mygo beta.17 no longer duplicates a tooltip into the accessible
	// description when it repeats the element's label, so verify the labels
	// here and check one tooltip through an actual hover.
	tipsFound := map[string]bool{}
	for _, info := range scopeTT.AccessAll() {
		for _, tip := range wantTips {
			if info.Name == tip {
				tipsFound[tip] = true
			}
		}
	}
	for _, tip := range wantTips {
		if !tipsFound[tip] {
			tst.Errorf("header button %q missing accessible label; access = %+v", tip, scopeTT.AccessAll())
		}
	}
	if err := scopeTT.Hover(wantTips[0]); err != nil {
		tst.Fatal(err)
	}
	scopeTT.Advance(600 * time.Millisecond)
	if !scopeTT.HasText(wantTips[0]) {
		tst.Fatalf("header button tooltip did not show on hover; texts = %v", scopeTT.Texts())
	}
}

func TestMultiSelectAllAndInvertInDialogs(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	p := Light()
	makeRepo := func(name string) *wbRepo {
		path := filepath.Join(tst.TempDir(), name)
		return &wbRepo{
			project: projects.Project{ID: name, Name: name, Path: path},
			root:    path,
			branch:  "main",
			loaded:  true,
		}
	}
	entries := []*wbUpdateEntry{
		{repo: makeRepo("api-service"), checked: true},
		{repo: makeRepo("web-client"), checked: true},
		{repo: makeRepo("worker-svc"), checked: false},
	}
	dlg := &wbUpdateDialog{open: true, entries: entries}
	a := &App{palette: p, workbench: &workbench{loaded: true, update: dlg}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(p.Theme())
		a.bindUIContext()
		a.wbUpdateModal()
	}, 800, 600)
	tt.Frame()
	tt.Frame()

	checkedUpdates := func() int {
		n := 0
		for _, e := range dlg.entries {
			if e.checked {
				n++
			}
		}
		return n
	}
	if checkedUpdates() != 2 {
		tst.Fatalf("initial checked updates = %d, want 2", checkedUpdates())
	}
	if !tt.HasText(tr("更新 2 仓库", "Update 2 Repos")) {
		tst.Fatalf("footer count missing before invert; texts = %v", tt.Texts())
	}
	if err := tt.Click(tr("反选", "Invert")); err != nil {
		tst.Fatalf("invert button: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if checkedUpdates() != 1 || dlg.entries[0].checked || dlg.entries[1].checked || !dlg.entries[2].checked {
		tst.Fatalf("after invert: checked=%d entries=%v/%v/%v, want 1 (only third)",
			checkedUpdates(), dlg.entries[0].checked, dlg.entries[1].checked, dlg.entries[2].checked)
	}
	if !tt.HasText(tr("更新 1 仓库", "Update 1 Repos")) {
		tst.Fatalf("footer count did not update after invert; texts = %v", tt.Texts())
	}
	if err := tt.Click(tr("全选", "Select All")); err != nil {
		tst.Fatalf("select all button: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if checkedUpdates() != 3 {
		tst.Fatalf("after select all checked updates = %d, want 3", checkedUpdates())
	}
	if !tt.HasText(tr("更新 3 仓库", "Update 3 Repos")) {
		tst.Fatalf("footer count did not update after select all; texts = %v", tt.Texts())
	}

	oldForm := groupForm
	tst.Cleanup(func() { groupForm = oldForm })
	root := projects.Project{ID: "group-test", Name: "Group", Path: tst.TempDir()}
	a2 := &App{palette: p, projectList: []projects.Project{root}}
	groupForm = worktreeGroupForm{
		open:      true,
		projectID: root.ID,
		members: []worktreeGroupMember{
			{project: projects.Project{Name: "api-service"}, chosen: true},
			{project: projects.Project{Name: "web-client"}, chosen: false},
			{project: projects.Project{Name: "worker-svc"}, chosen: false},
		},
	}
	tt2 := ui.NewTester(func() {
		a2.bindUIContext()
		a2.newWorktreeGroupDialog()
	}, 720, 520)
	tt2.Frame()
	tt2.Frame()

	chosenMembers := func() int {
		n := 0
		for _, member := range groupForm.members {
			if member.chosen {
				n++
			}
		}
		return n
	}
	if chosenMembers() != 1 {
		tst.Fatalf("initial chosen members = %d, want 1", chosenMembers())
	}
	if err := tt2.Click(tr("反选", "Invert")); err != nil {
		tst.Fatalf("worktree invert button: %v; texts = %v", err, tt2.Texts())
	}
	tt2.Frame()
	if chosenMembers() != 2 || groupForm.members[0].chosen || !groupForm.members[1].chosen || !groupForm.members[2].chosen {
		tst.Fatalf("after worktree invert: chosen=%d states=%v/%v/%v, want 2 (first unchecked)",
			chosenMembers(), groupForm.members[0].chosen, groupForm.members[1].chosen, groupForm.members[2].chosen)
	}
	if err := tt2.Click(tr("全选", "Select All")); err != nil {
		tst.Fatalf("worktree select all button: %v; texts = %v", err, tt2.Texts())
	}
	tt2.Frame()
	if chosenMembers() != 3 {
		tst.Fatalf("after worktree select all chosen members = %d, want 3", chosenMembers())
	}
}

func TestBranchesPopoverRepoFilter(tst *testing.T) {
	prevLang := uiLanguage()
	setUILanguage("zh-Hans")
	tst.Cleanup(func() { setUILanguage(prevLang) })

	p := Light()
	ws := tst.TempDir()
	makeRepo := func(name, branch string) *wbRepo {
		root := filepath.Join(ws, name)
		return &wbRepo{
			project: projects.Project{ID: name, Name: name, Path: root},
			root:    root,
			branch:  branch,
			loaded:  true,
		}
	}
	api := makeRepo("api-service", "main")
	web := makeRepo("web-client", "main")
	worker := makeRepo("worker-svc", "main")
	st := &workbench{loaded: true, repos: []*wbRepo{api, web, worker}}
	a := &App{palette: p, workbench: st}
	dock := a.dockSt()
	dock.branches = map[string]*branchPanel{}
	for _, repo := range st.repos {
		name := repo.displayName()
		dock.branches[branchCacheKey(repo.project.ID, repo.root)] = &branchPanel{
			loaded: true,
			branches: []gitread.Branch{
				{Name: "main"},
				{Name: "feat/" + name},
			},
		}
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(p.Theme())
		a.bindUIContext()
		a.wbBranchesPopoverBody()
	}, 420, 760)
	tt.Frame()
	tt.Frame()

	allWants := []string{
		"api-service", "web-client", "worker-svc",
		"feat/api-service", "feat/web-client", "feat/worker-svc",
	}
	for _, want := range allWants {
		if !tt.HasText(want) {
			tst.Fatalf("unfiltered branches view missing %q; texts = %v", want, tt.Texts())
		}
	}
	allLabel := tr("全部项目 (3)", "All projects (3)")
	if err := tt.Click(allLabel); err != nil {
		tst.Fatalf("project filter trigger: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if _, ok := testerTextField(tt, tr("搜索项目…", "Filter projects…")); !ok {
		tst.Fatalf("project search field missing; texts = %v", tt.Texts())
	}
	branchSearch := tr("搜索本地 / 远程分支…", "Search local / remote branches…")
	for _, hidden := range []string{"feat/api-service", "feat/web-client"} {
		if tt.HasText(hidden) {
			tst.Fatalf("branch list still shows %q while project picker is open; texts = %v", hidden, tt.Texts())
		}
	}
	if _, ok := testerTextField(tt, branchSearch); ok {
		tst.Fatalf("branch search field still visible while project picker is open; access = %+v", tt.AccessAll())
	}
	if err := tt.Click("web-client"); err != nil {
		tst.Fatalf("select web-client: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if _, ok := testerTextField(tt, tr("搜索项目…", "Filter projects…")); ok {
		tst.Fatalf("project picker stayed open after selecting web-client; texts = %v", tt.Texts())
	}
	if st.branchesRepoFilter != web.key() {
		tst.Fatalf("branchesRepoFilter = %q, want %q", st.branchesRepoFilter, web.key())
	}
	if !tt.HasText("feat/web-client") {
		tst.Fatalf("filtered branches view missing web-client branch; texts = %v", tt.Texts())
	}
	if _, ok := testerTextField(tt, branchSearch); !ok {
		tst.Fatalf("branch search field missing after closing project picker; access = %+v", tt.AccessAll())
	}
	for _, absent := range []string{"api-service", "worker-svc", "feat/api-service", "feat/worker-svc"} {
		if tt.HasText(absent) {
			tst.Fatalf("filtered branches view still shows %q; texts = %v", absent, tt.Texts())
		}
	}
	if err := tt.Click(tr("清除筛选", "Clear filter")); err != nil {
		tst.Fatalf("clear filter button: %v; texts = %v", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if st.branchesRepoFilter != "" {
		tst.Fatalf("branchesRepoFilter = %q after clearing, want empty", st.branchesRepoFilter)
	}
	for _, want := range allWants {
		if !tt.HasText(want) {
			tst.Fatalf("cleared branches view missing %q; texts = %v", want, tt.Texts())
		}
	}
}

func TestScrollPositionPreservedAcrossReactiveUpdates(tst *testing.T) {
	p := Light()
	dlg := &wbUpdateDialog{open: true, busy: true, total: 16}
	for i := 0; i < 16; i++ {
		name := fmt.Sprintf("service-%02d", i+1)
		root := filepath.Join(tst.TempDir(), name)
		dlg.entries = append(dlg.entries, &wbUpdateEntry{
			repo: &wbRepo{
				project:  projects.Project{ID: name, Name: name, Path: root},
				root:     root,
				branch:   "main",
				upstream: "origin/main",
				loaded:   true,
			},
			checked: true,
			state:   wbUpdateRunning,
		})
	}
	a := &App{palette: p, workbench: &workbench{loaded: true, update: dlg}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(p.Theme())
		a.bindUIContext()
		a.wbAllModals()
	}, 1200, 800)
	frames := func() {
		for i := 0; i < 3; i++ {
			tt.Frame()
		}
	}
	frames()
	scroll := a.scrollState("wb-update-repos")
	if scroll.MaxY() <= 0 {
		tst.Fatalf("update repository list does not scroll: MaxY=%.1f", scroll.MaxY())
	}
	scroll.ScrollTo(0, 120)
	frames()
	if scroll.Y() <= 0 {
		tst.Fatalf("scroll offset did not move after ScrollTo: Y=%.1f MaxY=%.1f", scroll.Y(), scroll.MaxY())
	}
	before := scroll.Y()

	// Simulate one repository finishing its pull; the progress-keyed reactive
	// subtree rebuilds while the outer dialog stays mounted.
	dlg.entries[0].state = wbUpdateDone
	dlg.done = 1
	dlg.progressRev++
	a.refreshModel()
	frames()
	if scroll.Y() <= 0 {
		tst.Fatalf("scroll offset reset to %.1f after reactive update (was %.1f, MaxY=%.1f)", scroll.Y(), before, scroll.MaxY())
	}
}

func TestNoUntrackedScrollViewsInApp(tst *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		tst.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			tst.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			at := strings.Index(line, "ui.ScrollView(")
			if at < 0 {
				continue
			}
			tracked := false
			for j := i; j < len(lines) && j < i+8; j++ {
				part := lines[j]
				if j == i {
					part = part[at:]
				}
				track := strings.Index(part, ".TrackScroll(")
				children := strings.Index(part, ".Children(")
				if children >= 0 && (track < 0 || children < track) {
					break
				}
				if track >= 0 {
					tracked = true
					break
				}
			}
			if !tracked {
				tst.Errorf("%s:%d: ui.ScrollView() must bind a persistent ScrollState with .TrackScroll(...) before .Children()", name, i+1)
			}
		}
	}
}
