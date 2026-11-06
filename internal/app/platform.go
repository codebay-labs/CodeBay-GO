package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// platform is the state that lives outside the window: the tray, the quit
// flag and the failed exits already reported. Main thread only.
var platform struct {
	win      *mygo.Window
	tray     *mygo.Tray
	quitting bool
	notified map[string]bool
	menuSig  string
	// notifyOK is whether this build may post at all; asking mygo before the app
	// is running panics, so the answer is taken once, at setup.
	notifyOK bool
	// lastProject is the project last written to settings.json, so the one
	// the next launch restores is not rewritten every second.
	lastProject string
}

// menuActions are the handlers a menu template wires to, so a template can
// be tested without a window.
type menuActions struct {
	newSession   func()
	addProject   func()
	closeTab     func()
	closeWindow  func()
	palette      func()
	toggleRail   func()
	toggleDock   func()
	gitFace      func()
	terminalFace func()
	toggleLook   func()
	restartTab   func()
	stopTab      func()
	clearTab     func()
	openSettings func()
	showWindow   func()
	showDataDir  func()
	quit         func()
}

// trayActions are the handlers of the tray menu.
type trayActions struct {
	showWindow     func()
	selectTab      func(id string)
	toggleFloating func()
	floatingLabel  string
	floatingNote   string
	quit           func()
}

// SetupPlatform installs the menu bar, the tray and close-to-tray. Call it
// once the window exists; it is meant to be called once.
func (a *App) SetupPlatform() {
	if a.platformReady || a.win == nil {
		return
	}
	a.platformReady = true
	platform.win = a.win
	platform.notified = map[string]bool{}
	platform.notifyOK = mygo.NotificationsSupported()

	mygo.App.SetMenu(mygo.NewMenu(a.menuBar()))
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !a.readyToQuit {
			e.PreventDefault()
			a.requestQuit()
			return
		}
		platform.quitting = true
		a.teardownFloating()
		if a.keepSessions {
			a.runs.DetachAll()
			if a.daemon != nil {
				a.daemon.closeAll()
			}
		} else {
			a.runs.CloseAll()
		}
	})
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if platform.quitting {
			return
		}
		e.PreventDefault()
		a.win.Hide()
	})
	mygo.App.OnActivate(func(hasVisible bool) {
		if !hasVisible {
			a.showWindow()
		}
	})
	mygo.App.OnOpenURL(func(raw string) { a.openLink(raw) })
	// The scheme is also listed in mygo.json, which is what the built bundle
	// registers; this call covers the run-from-source case.
	_ = mygo.App.RegisterURLScheme("codebay-go")
	a.initDaemon()
	a.setupFloating()
	a.setupSettings()
	a.installTray()
	go a.restoreTabs()
	go a.watchSessions()
}

// showWindow brings the window back from the tray.
func (a *App) showWindow() {
	if a.win == nil {
		return
	}
	a.win.Show()
	a.win.Focus()
	mygo.App.Focus()
}

// toggleAppearance flips between the light and the dark palette, and writes
// the choice: a switch that a restart undoes is not a setting.
func (a *App) toggleAppearance() {
	if a.palette.Dark {
		a.appearance = "light"
	} else {
		a.appearance = "dark"
	}
	a.palette = PaletteFor(a.appearance, false)
	if err := a.saveSetting([]string{"appearance"}, a.appearance); err != nil {
		a.err = t("保存外观失败：", "Could not save appearance: ") + err.Error()
	}
}

func (a *App) menuBar() []*mygo.MenuItem {
	return appMenuTemplate(menuActions{
		newSession: func() {
			if project, ok := a.project(a.activeProject); ok {
				a.newSession(project, "")
			} else {
				a.status = t("先添加一个项目", "Add a project first")
			}
		},
		addProject: a.pickProject,
		closeTab:   func() { a.closeTab(a.activeTab) },
		closeWindow: func() {
			if a.win != nil {
				a.win.Close()
			}
		},
		palette: func() { a.paletteOpen = !a.paletteOpen },

		toggleRail:   a.toggleRail,
		toggleDock:   func() { a.dockCollapsed = !a.dockCollapsed },
		gitFace:      func() { a.dockCollapsed = false; a.dockFace = 2 },
		terminalFace: func() { a.dockCollapsed = false; a.dockFace = 3 },
		toggleLook:   a.toggleAppearance,
		restartTab:   a.restartActive,
		stopTab:      a.stopActive,
		clearTab:     a.clearActive,
		openSettings: func() { a.settingsOpen = true },
		showWindow:   a.showWindow,
		showDataDir:  func() { mygo.Shell.ShowItemInFolder(dataDir()) },
		quit:         a.Quit,
	})
}

// appMenuTemplate builds the menu bar; nil handlers leave items inert.
func appMenuTemplate(act menuActions) []*mygo.MenuItem {
	file := []*mygo.MenuItem{
		{Label: t("新建会话", "New Session"), Accelerator: "Shift+Cmd+N", Click: click(act.newSession)},
		{Label: t("添加项目…", "Add Project…"), Accelerator: "Cmd+O", Click: click(act.addProject)},
		mygo.Separator(),
		{Label: t("关闭标签", "Close Tab"), Accelerator: "Cmd+W", Click: click(act.closeTab)},
		{Label: t("关闭窗口", "Close Window"), Accelerator: "Shift+Cmd+W", Click: click(act.closeWindow)},
	}
	if runtime.GOOS != "darwin" {
		file = append(file, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit, Label: t("退出 CodeBay", "Quit CodeBay")})
	}
	return []*mygo.MenuItem{
		{Label: Name, Role: mygo.RoleAppMenu, Submenu: appSubmenu(act)},
		{Label: t("文件", "File"), Submenu: file},
		{Label: t("编辑", "Edit"), Submenu: []*mygo.MenuItem{
			{Label: t("撤销", "Undo"), Role: mygo.RoleUndo},
			{Label: t("重做", "Redo"), Role: mygo.RoleRedo},
			mygo.Separator(),
			{Label: t("剪切", "Cut"), Role: mygo.RoleCut},
			{Label: t("复制", "Copy"), Role: mygo.RoleCopy},
			{Label: t("粘贴", "Paste"), Role: mygo.RolePaste},
			{Label: t("全选", "Select All"), Role: mygo.RoleSelectAll},
		}},
		{Label: t("视图", "View"), Submenu: []*mygo.MenuItem{
			{Label: t("显示/隐藏左栏", "Show/Hide Sidebar"), Accelerator: "Cmd+\\", Click: click(act.toggleRail)},
			{Label: t("会话与文件", "Sessions and Files"), Accelerator: "Cmd+K", Click: click(act.palette)},
			{Label: t("显示/隐藏右栏", "Show/Hide Dock"), Accelerator: "Alt+Cmd+R", Click: click(act.toggleDock)},
			mygo.Separator(),
			{Label: t("Git 变更面", "Git Changes"), Accelerator: "Alt+Cmd+G", Click: click(act.gitFace)},
			{Label: t("终端面", "Terminal"), Accelerator: "Alt+Cmd+T", Click: click(act.terminalFace)},
			mygo.Separator(),
			{Label: t("切换外观", "Toggle Appearance"), Accelerator: "Shift+Cmd+D", Click: click(act.toggleLook)},
			{Label: t("进入全屏", "Enter Full Screen"), Role: mygo.RoleToggleFullScreen},
		}},
		{Label: t("终端", "Terminal"), Submenu: []*mygo.MenuItem{
			{Label: t("重启会话", "Restart Session"), Accelerator: "Cmd+R", Click: click(act.restartTab)},
			{Label: t("停止会话", "Stop Session"), Accelerator: "Cmd+.", Click: click(act.stopTab)},
			{Label: t("清空回滚", "Clear Scrollback"), Accelerator: "Shift+Cmd+K", Click: click(act.clearTab)},
		}},
		{Label: t("窗口", "Window"), Submenu: []*mygo.MenuItem{
			{Label: t("最小化", "Minimize"), Role: mygo.RoleMinimize},
			{Label: t("缩放", "Zoom"), Role: mygo.RoleZoom},
			mygo.Separator(),
			{Label: t("全部置于前台", "Bring All to Front"), Role: mygo.RoleFront},
		}},
		{Label: t("帮助", "Help"), Submenu: []*mygo.MenuItem{
			{Label: t("显示数据目录", "Show Data Folder"), Click: click(act.showDataDir)},
			{Label: t("显示主窗口", "Show Main Window"), Click: click(act.showWindow)},
		}},
	}
}

// appSubmenu is the CodeBay menu. Its Quit item ends the sessions before the
// app leaves, as the tray's quit does.
func appSubmenu(act menuActions) []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{Label: t("关于 CodeBay", "About CodeBay"), Role: mygo.RoleAbout},
		{Label: t("设置…", "Settings…"), Accelerator: "Cmd+,", Click: click(act.openSettings)},
		mygo.Separator(),
		{Role: mygo.RoleServices},
		mygo.Separator(),
		{Label: t("隐藏 CodeBay", "Hide CodeBay"), Role: mygo.RoleHide},
		{Label: t("隐藏其他", "Hide Others"), Role: mygo.RoleHideOthers},
		{Label: t("全部显示", "Show All"), Role: mygo.RoleUnhide},
		mygo.Separator(),
		{Label: t("退出 CodeBay", "Quit CodeBay"), Accelerator: "Cmd+Q", Click: click(act.quit)},
	}
}

func click(fn func()) func(*mygo.MenuItem, *mygo.Window) {
	if fn == nil {
		return nil
	}
	return func(*mygo.MenuItem, *mygo.Window) { fn() }
}

// trayTab is one row of the tray's session list.
type trayTab struct {
	id     string
	label  string
	active bool
}

func (a *App) installTray() {
	tabs := a.runs.List()
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             "codebay-go",
		Icon:           trayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        Name,
		Menu:           mygo.NewMenu(a.trayMenu(tabs)),
	})
	if err != nil {
		log.Println(t("托盘：", "Tray: "), err)
		return
	}
	platform.tray = tray
	platform.menuSig = traySignature(tabs, a.activeTab) + "|" + a.floatingSignature()
	tray.OnClick(a.showWindow)
}

func (a *App) trayMenu(tabs []*Tab) []*mygo.MenuItem {
	label := t("显示悬浮窗", "Show Panel")
	if a.floatingOpen {
		label = t("隐藏悬浮窗", "Hide Panel")
	}
	return trayMenuTemplate(trayTabs(tabs, a.activeTab), trayActions{
		showWindow: a.showWindow,
		selectTab: func(id string) {
			a.activeTab = id
			a.showWindow()
		},
		toggleFloating: a.toggleFloating,
		floatingLabel:  label,
		floatingNote:   a.floatingTrayNote(),
		quit:           a.QuitEnding,
	})
}

// trayTabs maps the open tabs to tray rows, in tab-strip order.
func trayTabs(tabs []*Tab, activeID string) []trayTab {
	rows := make([]trayTab, 0, len(tabs))
	for _, tab := range tabs {
		rows = append(rows, trayTab{id: tab.ID, label: trayLabel(tab), active: tab.ID == activeID})
	}
	return rows
}

// trayMenuTemplate builds the tray menu; nil handlers leave items inert.
func trayMenuTemplate(tabs []trayTab, act trayActions) []*mygo.MenuItem {
	items := []*mygo.MenuItem{
		{Label: t("显示窗口", "Show Window"), Click: click(act.showWindow)},
	}
	if act.toggleFloating != nil {
		label := act.floatingLabel
		if label == "" {
			label = t("显示悬浮窗", "Show Panel")
		}
		items = append(items, &mygo.MenuItem{Label: label, Click: click(act.toggleFloating)})
		if act.floatingNote != "" {
			items = append(items, &mygo.MenuItem{Label: act.floatingNote, Disabled: true})
		}
	}
	items = append(items, mygo.Separator())
	if len(tabs) == 0 {
		items = append(items, &mygo.MenuItem{Label: t("没有打开的会话", "No open sessions"), Disabled: true})
	} else {
		items = append(items, &mygo.MenuItem{Label: fmt.Sprintf(t("会话列表 · %d", "Sessions · %d"), len(tabs)), Disabled: true})
		for _, tab := range tabs {
			id := tab.id
			items = append(items, &mygo.MenuItem{
				ID:      id,
				Label:   tab.label,
				Type:    mygo.MenuItemRadio,
				Checked: tab.active,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if act.selectTab != nil {
						act.selectTab(id)
					}
				},
			})
		}
	}
	return append(items, mygo.Separator(),
		&mygo.MenuItem{Label: t("全部结束并退出", "End Everything and Quit"), Click: click(act.quit)})
}

// trayLabel is a tab's tray row: its title, or its agent, marked when it
// ended.
func trayLabel(tab *Tab) string {
	label := strings.TrimSpace(tab.Title)
	if label == "" {
		label = strings.TrimSpace(tab.AgentName)
	}
	if label == "" {
		label = t("新会话", "New Session")
	}
	label = truncateRunes(label, 32)
	if exited, _ := tab.Exited(); exited {
		label += t("（已退出）", " (exited)")
	}
	return label
}

func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n-1]) + "…"
}

func traySignature(tabs []*Tab, activeID string) string {
	var b strings.Builder
	b.WriteString(activeID)
	for _, tab := range tabs {
		exited, code := tab.Exited()
		fmt.Fprintf(&b, "|%s:%s:%v:%d", tab.ID, trayLabel(tab), exited, code)
	}
	return b.String()
}

// watchSessions refreshes the tray and reports failed exits, once a second:
// Sessions exposes no change hook to subscribe to.
// ponytail: polled; add a Sessions.OnChange hook if the tray must feel live.
func (a *App) watchSessions() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if a.win == nil {
			continue
		}
		// RunOnMain, not App.post: a tray refresh alone needs no redraw.
		mygo.RunOnMain(a.syncPlatform)
	}
}

// syncPlatform runs on the main thread: it reads the tab titles.
func (a *App) syncPlatform() {
	if platform.quitting {
		return
	}
	// The panel follows the active tab; this poll is when it hears a switch.
	a.applyFloatingPlan(followPlan(floating.plan, a.activeTab))
	// The tick is where a session that stopped is noticed; it runs once a
	// second because the terminal reports titles, not output.
	a.tickAttention()
	a.persistActiveProject()
	a.persistTabsIfChanged()
	tabs := a.runs.List()
	enabled, _, _ := a.notifications()
	for _, tab := range tabs {
		exited, code := tab.Exited()
		if !exited || code == 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", tab.ID, code)
		if platform.notified[key] {
			continue
		}
		platform.notified[key] = true
		if enabled {
			go a.notify(t("会话异常退出", "Session exited unexpectedly"),
				fmt.Sprintf(t("%s 退出码 %d", "%s exited with code %d"), trayLabel(tab), code), tab.ID)
		}
	}
	sig := traySignature(tabs, a.activeTab) + "|" + a.floatingSignature()
	if sig == platform.menuSig {
		return
	}
	platform.menuSig = sig
	if platform.tray != nil {
		platform.tray.SetMenu(mygo.NewMenu(a.trayMenu(tabs)))
	}
}

// notify shows a desktop notification whose click brings the window back and
// puts the session that asked for the user on screen.
func (a *App) notify(title, body, tabID string) {
	if _, systemNotification := a.notificationChannels(); !systemNotification {
		return
	}
	if !platform.notifyOK {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:    fmt.Sprintf("codebay-go-%d", time.Now().UnixNano()),
		Title: title,
		Body:  body,
		Group: "codebay-go",
	})
	n.OnClick(func() {
		mygo.RunOnMain(func() {
			if tabID != "" && a.runs.Get(tabID) != nil {
				a.activeTab = tabID
			}
			a.showWindow()
		})
	})
	if err := n.Show(); err != nil {
		log.Println(t("通知：", "Notification: "), err)
	}
}

// notifyAttention is the notice for a session that stopped: a finished turn
// and a declared block read differently, because they ask different things.
func (a *App) notifyAttention(tab *Tab, reason attention.Reason) {
	title := t("需要你：", "Needs you: ") + trayLabel(tab)
	if reason == attention.ReasonFinished {
		title = t("跑完了：", "Finished: ") + trayLabel(tab)
	}
	body := strings.TrimSpace(tab.Title)
	if body == "" {
		body = trayLabel(tab)
	}
	if sound, _ := a.notificationChannels(); sound {
		mygo.Shell.Beep()
	}
	a.notify(title, body, tab.ID)
}

// persistActiveProject writes the project the next launch restores, when the
// selection moved since the last write.
func (a *App) persistActiveProject() {
	if a.activeProject == "" || a.activeProject == platform.lastProject {
		return
	}
	platform.lastProject = a.activeProject
	if err := a.saveSetting([]string{"lastProjectID"}, a.activeProject); err != nil {
		a.err = t("保存当前项目失败：", "Could not save the current project: ") + err.Error()
	}
}

// parseSessionLink returns the session id of a codebay-go://session?id=… URL,
// and of the codebay-go://session/<id> form.
func parseSessionLink(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "codebay-go") ||
		!strings.EqualFold(strings.Trim(u.Host, "/"), "session") {
		return "", false
	}
	id := strings.TrimSpace(u.Query().Get("id"))
	if id == "" {
		id = strings.Trim(strings.TrimSpace(u.Path), "/")
	}
	return id, id != ""
}

// openLink routes a URL to the tab already running the session, or to the
// indexed session when there is none.
func (a *App) openLink(raw string) {
	id, ok := parseSessionLink(raw)
	if !ok {
		return
	}
	a.showWindow()
	for _, tab := range a.runs.List() {
		if tab.SessionID == id {
			a.activeTab = tab.ID
			return
		}
	}
	index := a.index
	projects := a.projectList
	if index == nil || len(projects) == 0 {
		a.err = t("没有找到会话 ", "Session not found: ") + id
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// ponytail: newest 400 sessions per project; add an id lookup if
		// links must reach older ones.
		for _, project := range projects {
			list, err := index.Load(ctx, project.ID, nil, 400)
			if err != nil {
				continue
			}
			for _, session := range list {
				if session.ID != id {
					continue
				}
				a.post(func() { a.openSession(project, session) })
				return
			}
		}
		a.post(func() { a.err = t("没有找到会话 ", "Session not found: ") + id })
	}()
}

// trayIconPNG draws the menu bar glyph, a ring with a center dot, as a black
// template image macOS tints for light and dark bars.
func trayIconPNG() []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	ink := color.NRGBA{A: 0xFF}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)+0.5-size/2, float64(y)+0.5-size/2
			d2 := dx*dx + dy*dy
			if d2 <= 9 || (d2 >= 49 && d2 <= 169) {
				img.SetNRGBA(x, y, ink)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}
