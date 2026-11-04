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
)

// platform is the state that lives outside the window: the tray, the quit
// flag and the failed exits already reported. Main thread only.
var platform struct {
	win      *mygo.Window
	tray     *mygo.Tray
	quitting bool
	notified map[string]bool
	menuSig  string
}

// menuActions are the handlers a menu template wires to, so a template can
// be tested without a window.
type menuActions struct {
	newSession  func()
	closeTab    func()
	toggleLook  func()
	showWindow  func()
	showDataDir func()
	quit        func()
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

	mygo.App.SetMenu(mygo.NewMenu(a.menuBar()))
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		platform.quitting = true
		a.teardownFloating()
		a.runs.CloseAll()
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
	// TODO(macOS): the bundle registers "codebay" only when mygo.config.ts
	// lists it in urlSchemes, which this repo does not have yet.
	_ = mygo.App.RegisterURLScheme("codebay")
	a.setupFloating()
	a.installTray()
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

// toggleAppearance flips between the light and the dark palette.
func (a *App) toggleAppearance() {
	if a.palette.Dark {
		a.appearance = "light"
	} else {
		a.appearance = "dark"
	}
	a.palette = PaletteFor(a.appearance, false)
}

func (a *App) menuBar() []*mygo.MenuItem {
	return appMenuTemplate(menuActions{
		newSession: func() {
			if project, ok := a.project(a.activeProject); ok {
				a.newSession(project, "")
			} else {
				a.status = "先添加一个项目"
			}
		},
		closeTab:    func() { a.closeTab(a.activeTab) },
		toggleLook:  a.toggleAppearance,
		showWindow:  a.showWindow,
		showDataDir: func() { mygo.Shell.ShowItemInFolder(dataDir()) },
		quit:        a.Quit,
	})
}

// appMenuTemplate builds the menu bar; nil handlers leave items inert.
func appMenuTemplate(act menuActions) []*mygo.MenuItem {
	file := []*mygo.MenuItem{
		{Label: "新建会话", Accelerator: "CmdOrCtrl+N", Click: click(act.newSession)},
		{Label: "关闭标签", Accelerator: "CmdOrCtrl+W", Click: click(act.closeTab)},
	}
	if runtime.GOOS != "darwin" {
		file = append(file, mygo.Separator(), &mygo.MenuItem{Role: mygo.RoleQuit, Label: "退出 CodeBay"})
	}
	return []*mygo.MenuItem{
		{Label: "CodeBay", Role: mygo.RoleAppMenu, Submenu: appSubmenu(act)},
		{Label: "文件", Submenu: file},
		{Label: "编辑", Submenu: []*mygo.MenuItem{
			{Label: "撤销", Role: mygo.RoleUndo},
			{Label: "重做", Role: mygo.RoleRedo},
			mygo.Separator(),
			{Label: "剪切", Role: mygo.RoleCut},
			{Label: "复制", Role: mygo.RoleCopy},
			{Label: "粘贴", Role: mygo.RolePaste},
			{Label: "全选", Role: mygo.RoleSelectAll},
		}},
		{Label: "视图", Submenu: []*mygo.MenuItem{
			{Label: "切换外观", Accelerator: "Shift+Cmd+L", Click: click(act.toggleLook)},
			mygo.Separator(),
			{Label: "进入全屏", Role: mygo.RoleToggleFullScreen},
		}},
		{Label: "窗口", Submenu: []*mygo.MenuItem{
			{Label: "最小化", Role: mygo.RoleMinimize},
			{Label: "缩放", Role: mygo.RoleZoom},
			mygo.Separator(),
			{Label: "全部置于前台", Role: mygo.RoleFront},
		}},
		{Label: "帮助", Submenu: []*mygo.MenuItem{
			{Label: "显示数据目录", Click: click(act.showDataDir)},
			{Label: "显示主窗口", Click: click(act.showWindow)},
		}},
	}
}

// appSubmenu is the CodeBay menu. Its Quit item ends the sessions before the
// app leaves, as the tray's quit does.
func appSubmenu(act menuActions) []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{Label: "关于 CodeBay", Role: mygo.RoleAbout},
		mygo.Separator(),
		{Role: mygo.RoleServices},
		mygo.Separator(),
		{Label: "隐藏 CodeBay", Role: mygo.RoleHide},
		{Label: "隐藏其他", Role: mygo.RoleHideOthers},
		{Label: "全部显示", Role: mygo.RoleUnhide},
		mygo.Separator(),
		{Label: "退出 CodeBay", Accelerator: "Cmd+Q", Click: click(act.quit)},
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
		ID:             "codebay",
		Icon:           trayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        "CodeBay",
		Menu:           mygo.NewMenu(a.trayMenu(tabs)),
	})
	if err != nil {
		log.Println("托盘：", err)
		return
	}
	platform.tray = tray
	platform.menuSig = traySignature(tabs, a.activeTab) + "|" + a.floatingSignature()
	tray.OnClick(a.showWindow)
}

func (a *App) trayMenu(tabs []*Tab) []*mygo.MenuItem {
	label := "显示悬浮窗"
	if a.floatingOpen {
		label = "隐藏悬浮窗"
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
		quit:           a.Quit,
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
		{Label: "显示窗口", Click: click(act.showWindow)},
	}
	if act.toggleFloating != nil {
		label := act.floatingLabel
		if label == "" {
			label = "显示悬浮窗"
		}
		items = append(items, &mygo.MenuItem{Label: label, Click: click(act.toggleFloating)})
		if act.floatingNote != "" {
			items = append(items, &mygo.MenuItem{Label: act.floatingNote, Disabled: true})
		}
	}
	items = append(items, mygo.Separator())
	if len(tabs) == 0 {
		items = append(items, &mygo.MenuItem{Label: "没有打开的会话", Disabled: true})
	} else {
		items = append(items, &mygo.MenuItem{Label: fmt.Sprintf("会话列表 · %d", len(tabs)), Disabled: true})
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
		&mygo.MenuItem{Label: "全部结束并退出", Click: click(act.quit)})
}

// trayLabel is a tab's tray row: its title, or its agent, marked when it
// ended.
func trayLabel(tab *Tab) string {
	label := strings.TrimSpace(tab.Title)
	if label == "" {
		label = strings.TrimSpace(tab.AgentName)
	}
	if label == "" {
		label = "新会话"
	}
	label = truncateRunes(label, 32)
	if exited, _ := tab.Exited(); exited {
		label += "（已退出）"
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
	tabs := a.runs.List()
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
		go notify("会话异常退出", fmt.Sprintf("%s 退出码 %d", trayLabel(tab), code))
	}
	for _, tab := range tabs {
		if !tab.NeedsAttention() {
			tab.ClearAttentionNotified()
			continue
		}
		// The tab the user is looking at does not need a notification.
		if tab.AttentionNotified() || tab.ID == a.activeTab {
			continue
		}
		tab.MarkAttentionNotified()
		title := tab.Title
		if title == "" {
			title = trayLabel(tab)
		}
		go notify("需要你："+trayLabel(tab), title)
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

// notify shows a desktop notification whose click brings the window back.
func notify(title, body string) {
	if !mygo.NotificationsSupported() {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:    fmt.Sprintf("codebay-%d", time.Now().UnixNano()),
		Title: title,
		Body:  body,
		Group: "codebay",
	})
	n.OnClick(func() {
		if platform.win != nil {
			platform.win.Show()
			platform.win.Focus()
		}
	})
	if err := n.Show(); err != nil {
		log.Println("通知：", err)
	}
}

// parseSessionLink returns the session id of a codebay://session?id=… URL,
// and of the older codebay://session/<id> form.
func parseSessionLink(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "codebay") ||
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
		a.err = "没有找到会话 " + id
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
		a.post(func() { a.err = "没有找到会话 " + id })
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
