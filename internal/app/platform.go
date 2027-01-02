package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/attention"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// platform is the state that lives outside the window: the tray, the quit
// flag and the failed exits already reported. Main thread only.
var platform struct {
	win          *mygo.Window
	tray         *mygo.Tray
	trayFlyout   *mygo.Window
	trayClosedAt time.Time
	trayTitle    string
	quitting     bool
	notified     map[string]bool
	menuSig      string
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
	gitMode      func()
	channelsMode func()
	terminalFace func()
	toggleLook   func()
	restartTab   func()
	stopTab      func()
	clearTab     func()
	openSettings func()
	showWindow   func()
	showDataDir  func()
	quit         func()
	// checkUpdates opens the update window as the user asked for it.
	checkUpdates func()
}

// trayActions are the handlers of the tray menu.
type trayActions struct {
	showWindow func()
	selectTab  func(id string)
	stopTab    func(id string)
	stopAll    func()
	quit       func()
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
	a.windowFocused = a.win.IsFocused() && a.win.IsVisible() && !a.win.IsMinimized()
	a.win.OnFocus(func() {
		a.windowFocused = true
		a.win.FlashFrame(false)
		if tab := a.runs.Get(a.activeTab); tab != nil && a.mode() == workspace.Agent {
			tab.agentUnreadDone = false
		}
		// Returning to the window is when an edit made elsewhere matters.
		a.checkReaderDisk(a.readerActive, false)
	})
	a.win.OnBlur(func() { a.windowFocused = false })
	a.win.OnMinimize(func() { a.windowFocused = false })
	a.win.OnHide(func() { a.windowFocused = false })

	mygo.App.SetMenu(mygo.NewMenu(a.menuBar()))
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !a.readyToQuit {
			e.PreventDefault()
			a.requestQuit()
			return
		}
		platform.quitting = true
		a.closeTrayFlyout()
		// What was in front is saved per project, as identifiers only: the
		// next launch reopens it without ever touching a buffer.
		a.captureWorkspace(a.activeProject)
		a.saveWorkspaces()
		a.workspaceWriter.wait(2 * time.Second)
		// Ending sessions talks to the daemon, two seconds a session at worst.
		// Quitting must not look like a hang when one of them does not answer:
		// the work gets a bounded time and the quit goes on either way.
		done := make(chan struct{})
		go func() {
			if a.keepSessions {
				a.runs.DetachAll()
				if a.daemon != nil {
					a.daemon.closeAll()
				}
			} else {
				a.closeAllAgentSessions()
				a.runs.CloseAll()
			}
			if a.agentRPC != nil {
				a.agentRPC.Close()
			}
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			// The daemon did not answer: leave the sessions to it, as the
			// keep-them path does, and quit. The goroutine above may still run;
			// it only talks to the daemon's socket, which quitting closes.
		}
	})
	// An installed update relaunches the app: the before-quit question above
	// would otherwise PreventDefault that relaunch into a plain quit, so the
	// app never restarts into the new version. Mark the quit ready and keep the
	// sessions in the daemon, so the restart neither nags nor ends the user's work.
	updater.OnInstalled(func() {
		a.readyToQuit = true
		a.keepSessions = true
	})
	closeToHide(a.win, a.win.Hide)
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
	a.setupSettings()
	a.installTray()
	go a.watchSessions()
	go a.watchAgentPulse()
	go a.watchRemotePulse()
}

// windowCloser is the part of a window that close-to-hide installs itself on,
// so its rule is tested without a native window.
type windowCloser interface {
	OnClose(fn func(e *mygo.CloseEvent)) (off func())
}

// closeToHide installs close-to-hide on a window: a close while the app runs
// only puts the window away, but a close during a quit goes through.
//
// The second half is not optional. mygo's quit asks every window to close and
// cancels itself when one vetoes the close, after it has closed the windows
// before it: the panel that always vetoed left the app alive with its main
// window gone, and every later quit was canceled the same way, so only Force
// Quit ended it.
func closeToHide(win windowCloser, hide func()) {
	win.OnClose(func(e *mygo.CloseEvent) {
		if platform.quitting {
			return
		}
		e.PreventDefault()
		hide()
	})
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
	a.palette = PaletteFor(a.appearance, false).onGround(a.terminalGround())
	a.applyTerminalTheme()
	a.applyWindowBackground()
	a.applySettingsBackground()
	a.applyTrayFlyoutBackground()
	a.refreshTrayFlyout()
	if a.settingsShown && a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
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
		closeTab: func() {
			if a.settingsWindowFocused() {
				a.closeSettings()
				return
			}
			a.closeFrontTab()
		},
		closeWindow: func() {
			if a.settingsWindowFocused() {
				a.closeSettings()
				return
			}
			if a.win != nil {
				a.win.Close()
			}
		},
		palette: a.openNavigationPalette,

		toggleRail:   a.toggleRail,
		toggleDock:   func() { a.dockCollapsed = !a.dockCollapsed },
		gitMode:      func() { a.switchMode(workspace.Git); a.dockCollapsed = false },
		channelsMode: func() { a.switchMode(workspace.Channels); a.railCollapsed = false },
		terminalFace: func() {
			a.dockCollapsed = false
			if p, ok := a.project(a.activeProject); ok {
				a.openShell(p.Path)
			}
		},
		toggleLook:   a.toggleAppearance,
		restartTab:   a.restartActive,
		stopTab:      a.stopActive,
		clearTab:     a.clearActive,
		openSettings: func() { a.openSettings() },
		showWindow:   a.showWindow,
		showDataDir:  func() { mygo.Shell.ShowItemInFolder(dataDir()) },
		quit:         a.Quit,
		checkUpdates: a.checkForUpdates,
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
			{Label: t("快速切换／搜索", "Quick switch / search"), Accelerator: "Cmd+K", Click: click(act.palette)},
			{Label: t("显示/隐藏抽屉", "Show/Hide Drawer"), Accelerator: "Cmd+\\", Click: click(act.toggleRail)},
			{Label: t("显示/隐藏右栏", "Show/Hide Dock"), Accelerator: "Alt+Cmd+R", Click: click(act.toggleDock)},
			mygo.Separator(),
			{Label: t("Git 模式", "Git Mode"), Accelerator: "Alt+Cmd+G", Click: click(act.gitMode)},
			{Label: t("群聊消息", "Messages"), Accelerator: "Alt+Cmd+C", Click: click(act.channelsMode)},
			{Label: t("终端面", "Terminal"), Accelerator: "Alt+Cmd+T", Click: click(act.terminalFace)},
			mygo.Separator(),
			{Label: t("切换外观", "Toggle Appearance"), Accelerator: "Shift+Cmd+D", Click: click(act.toggleLook)},
			mygo.Separator(),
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
		{Label: t("检查更新…", "Check for Updates…"), Click: click(act.checkUpdates)},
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
	id      string
	label   string
	active  bool
	agent   string
	tooltip string
}

func (a *App) installTray() {
	a.settingsLoadOnce()
	opts := mygo.TrayOptions{
		ID:             "codebay-go",
		Icon:           trayIconPNG(),
		IconIsTemplate: true,
		ToolTip:        Name,
	}
	if runtime.GOOS == "linux" {
		opts.Menu = mygo.NewMenu(a.trayLinuxMenu())
	}
	tray, err := mygo.NewTray(opts)
	if err != nil {
		log.Println(t("托盘：", "Tray: "), err)
		return
	}
	platform.tray = tray
	platform.trayTitle = ""
	platform.menuSig = a.trayFlyoutSignature()
	if runtime.GOOS != "linux" {
		tray.OnClick(a.toggleTrayFlyout)
		tray.OnRightClick(a.showTrayContextMenu)
	}
	a.syncTrayIndicators()
}

func (a *App) trayMenu(tabs []*Tab) []*mygo.MenuItem {
	return trayMenuTemplate(trayTabs(tabs, a.activeTab), trayActions{
		showWindow: a.showWindow,
		selectTab: func(id string) {
			a.jumpToAgentTab(id)
			a.showWindow()
		},
		stopTab: a.stopTab,
		stopAll: func() {
			a.confirmStopAll()
		},
		quit: a.QuitEnding,
	})
}

// trayTabs maps the open tabs to tray rows, in tab-strip order.
func trayTabs(tabs []*Tab, activeID string) []trayTab {
	rows := make([]trayTab, 0, len(tabs))
	for _, tab := range tabs {
		rows = append(rows, trayTab{
			id:      tab.ID,
			label:   trayLabel(tab),
			active:  tab.ID == activeID,
			agent:   tab.AgentKind,
			tooltip: trayTooltip(tab),
		})
	}
	return rows
}

// trayMenuTooMany is how many session rows the tray lists before offering the
// window instead, as the Swift tray's maxVisibleSessions does.
const trayMenuTooMany = 8

// trayMenuTemplate builds the tray menu in the Swift app's order: the sessions
// first, then the one action that ends them, then the window and quit.
func trayMenuTemplate(tabs []trayTab, act trayActions) []*mygo.MenuItem {
	var items []*mygo.MenuItem
	if len(tabs) == 0 {
		items = append(items, &mygo.MenuItem{Label: t("没有活动的会话", "No Active Sessions"), Disabled: true})
	} else {
		items = append(items, &mygo.MenuItem{
			Label: fmt.Sprintf(t("会话 · %d", "Sessions · %d"), len(tabs)), Disabled: true,
		})
		visible := tabs
		if len(visible) > trayMenuTooMany {
			visible = visible[:trayMenuTooMany]
		}
		for _, tab := range visible {
			items = append(items, traySessionItem(tab, act))
		}
		if len(tabs) > trayMenuTooMany {
			items = append(items, &mygo.MenuItem{
				Label: t("更多会话…", "More Sessions…"), Click: click(act.showWindow),
			})
		}
	}
	stopAll := &mygo.MenuItem{Label: t("结束全部会话…", "Stop All Sessions…"), Click: click(act.stopAll)}
	stopAll.Disabled = len(tabs) == 0
	items = append(items, stopAll, mygo.Separator())
	items = append(items,
		&mygo.MenuItem{
			Label: t("打开", "Open"), Accelerator: "CmdOrCtrl+O", Click: click(act.showWindow),
		},
		&mygo.MenuItem{
			Label: t("退出", "Quit"), Accelerator: "CmdOrCtrl+Q", Click: click(act.quit),
		})
	return items
}

// traySessionItem is one session's row: its mark, its title, its path in the
// tooltip, and the open/stop pair in its submenu.
func traySessionItem(tab trayTab, act trayActions) *mygo.MenuItem {
	id := tab.id
	item := &mygo.MenuItem{
		ID:      id,
		Label:   tab.label,
		ToolTip: tab.tooltip,
		Icon:    trayAgentIcon(tab.agent),
		Type:    mygo.MenuItemRadio,
		Checked: tab.active,
		Click: func(*mygo.MenuItem, *mygo.Window) {
			if act.selectTab != nil {
				act.selectTab(id)
			}
		},
		Submenu: []*mygo.MenuItem{
			{Label: t("打开", "Open"), Click: func(*mygo.MenuItem, *mygo.Window) {
				if act.selectTab != nil {
					act.selectTab(id)
				}
			}},
			mygo.Separator(),
			{Label: t("停止", "Stop"), Click: func(*mygo.MenuItem, *mygo.Window) {
				if act.stopTab != nil {
					act.stopTab(id)
				}
			}},
		},
	}
	return item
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
	if tab.NeedsAttention() {
		label = "● " + label
	}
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
		fmt.Fprintf(&b, "|%s:%s:%v:%d:%v:%d", tab.ID, trayLabel(tab), exited, code,
			tab.NeedsAttention(), tab.agentRequestPending+tab.agentElicitPending)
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

func (a *App) hasActiveAgentPulse() bool {
	if a.runs == nil {
		return false
	}
	for _, tab := range a.runs.List() {
		if tab.agentStatus == acpservice.StatusRunning || tab.agentStatus == acpservice.StatusStarting || agentActivityActive(tab) {
			return true
		}
	}
	return false
}

func (a *App) hasConnectingRemote() bool {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	for _, st := range a.remoteStates {
		if st.connecting {
			return true
		}
	}
	return false
}

func (a *App) wakeAgentPulse() {
	if a.agentPulseWake == nil {
		return
	}
	select {
	case a.agentPulseWake <- struct{}{}:
	default:
	}
}

func (a *App) refreshAgentPulseFlag() bool {
	active := a.hasActiveAgentPulse()
	prev := a.agentPulseActive.Swap(active)
	if active && !prev {
		a.wakeAgentPulse()
	}
	return active
}

// watchAgentPulse redraws four times a second while any turn runs or a remote
// connects, so spinners and elapsed seconds move even between stream updates.
// When idle, it parks completely on agentPulseWake with zero timer wakeups.
func (a *App) watchAgentPulse() {
	if a.agentPulseWake == nil {
		return
	}
	for {
		if a.win == nil || (!a.agentPulseActive.Load() && !a.hasConnectingRemote()) {
			<-a.agentPulseWake
			continue
		}
		ticker := time.NewTicker(250 * time.Millisecond)
		for a.agentPulseActive.Load() || a.hasConnectingRemote() {
			<-ticker.C
			if a.win == nil {
				break
			}
			mygo.RunOnMain(func() {
				if a.refreshAgentPulseFlag() || a.hasConnectingRemote() {
					a.win.Invalidate()
				}
			})
		}
		ticker.Stop()
	}
}

// syncPlatform runs on the main thread: it reads the tab titles.
func (a *App) syncPlatform() {
	if platform.quitting {
		return
	}
	a.refreshAgentPulseFlag()
	// The tick keeps each ACP tab's attention mark and Dock/tray badges fresh.
	a.tickAttention()
	a.syncAttentionIndicators()
	a.autosavePreview()
	a.applyWindowBackground()
	a.persistActiveProject()
	a.persistTabsIfChanged()
	// The rail says which conversations another DSH process is writing before
	// a click reaches them; the sweep throttles itself.
	a.refreshSessionLeases()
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
		title := t("会话异常退出", "Session exited unexpectedly")
		body := fmt.Sprintf(t("%s 退出码 %d", "%s exited with code %d"), trayLabel(tab), code)
		a.recordReminder(noticeTarget{kind: noticeFailure, tab: tab.ID}, title, "", body, false)
		a.refreshModel()
	}
	a.syncTrayIndicators()
}

// isWindowForeground reports whether the user is currently looking at the app
// window. Tests without a native window control this via windowFocused.
func (a *App) isWindowForeground() bool {
	if a.win == nil {
		return a.windowFocused
	}
	return a.windowFocused && a.win.IsVisible() && !a.win.IsMinimized()
}

// isTabVisibleToUser reports whether tab is currently on screen in front of the
// user (window focused, Agent mode active, and tab selected).
func (a *App) isTabVisibleToUser(tab *Tab) bool {
	if tab == nil || tab.cover {
		return false
	}
	return a.isWindowForeground() && a.showsAgent() && tab.ID == a.activeTab
}

// syncAttentionIndicators updates the macOS Dock badge with the number of
// pending ACP approvals/questions across all sessions.
func (a *App) syncAttentionIndicators() {
	_, pending := a.pendingApprovalSummary()
	pending += a.channelPendingApprovalCount()
	badge := ""
	if pending > 0 {
		badge = fmt.Sprint(pending)
	}
	if badge == a.lastDockBadge {
		return
	}
	a.lastDockBadge = badge
	if a.win != nil {
		mygo.App.Dock.SetBadge(badge)
	}
}

// notify shows a desktop notification whose click brings the window back and
// puts the session that asked for the user on screen.
func (a *App) notify(title, body, tabID string) {
	a.notifyDetailed(title, "", body, tabID, false)
}

// notifyDetailed delivers a system notification, sound, and background Dock /
// taskbar nudge respecting the user's notification settings.
func (a *App) notifyDetailed(title, subtitle, body, tabID string, urgent bool) {
	kind := noticeDone
	if urgent {
		kind = noticeFailure
	}
	if a.reminderEnabled(kind) {
		a.deliverDesktopNotification(title, subtitle, body, noticeTarget{tab: tabID}, urgent)
	}
}

func (a *App) deliverDesktopNotification(title, subtitle, body string, target noticeTarget, urgent bool) {
	tabID := target.tab
	playSound, systemNotification := a.notificationChannels()
	if a.notifyHook != nil {
		a.notifyHook(title, subtitle, body, tabID, urgent)
		return
	}
	if a.win == nil {
		return
	}
	if playSound {
		mygo.Shell.Beep()
	}
	if urgent && !a.isWindowForeground() {
		mygo.App.Dock.Bounce(false)
		a.win.FlashFrame(true)
	}
	if !systemNotification || !platform.notifyOK {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:       fmt.Sprintf("codebay-go-%d", time.Now().UnixNano()),
		Title:    title,
		Subtitle: subtitle,
		Body:     body,
		Silent:   !playSound,
		Group:    "codebay-go",
	})
	n.OnClick(func() {
		mygo.RunOnMain(func() {
			a.showWindow()
			if target.kind != "" {
				a.visitNotice(target)
			} else if tabID != "" {
				a.jumpToAgentTab(tabID)
			}
		})
	})
	if err := n.Show(); err != nil {
		log.Println(t("通知：", "Notification: "), err)
	}
}

// sendTestNotification lets the user verify OS notification permissions from Settings.
func (a *App) sendTestNotification() string {
	if !platform.notifyOK {
		return t("当前构建不支持系统通知（请使用签名后的应用包）。",
			"This build cannot post OS notifications (use the signed app bundle).")
	}
	playSound, _ := a.notificationChannels()
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:       fmt.Sprintf("codebay-go-test-%d", time.Now().UnixNano()),
		Title:    t("CodeBay 通知测试", "CodeBay Notification Test"),
		Subtitle: t("ACP 审批与完成提醒已就绪", "ACP approval & completion alerts are ready"),
		Body:     t("当 Agent 在后台等待你的审批或完成任务时，会在这里提醒你。", "You'll see alerts here when an agent awaits approval or finishes in the background."),
		Silent:   !playSound,
		Group:    "codebay-go",
	})
	if playSound {
		mygo.Shell.Beep()
	}
	if err := n.Show(); err != nil {
		return t("发送失败：", "Failed to send: ") + err.Error()
	}
	return t("已发送测试通知。", "Test notification sent.")
}

// notifyAttention is the notice for a session that stopped: a finished turn
// and a declared block read differently, because they ask different things.
func (a *App) notifyAttention(tab *Tab, reason attention.Reason) {
	title := t("需要你：", "Needs you: ") + trayLabel(tab)
	urgent := true
	if reason == attention.ReasonFinished {
		title = t("跑完了：", "Finished: ") + trayLabel(tab)
		urgent = false
	}
	body := strings.TrimSpace(tab.Title)
	if body == "" {
		body = trayLabel(tab)
	}
	a.notifyDetailed(title, a.agentNotifySubtitle(tab), body, tab.ID, urgent)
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
			a.setActiveRun(tab.ID)
			return
		}
	}
	projects := a.projectList
	if !a.daemonAvailable() || len(projects) == 0 {
		a.err = t("没有找到会话 ", "Session not found: ") + id
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// ponytail: newest 400 sessions per project; add an id lookup if
		// links must reach older ones.
		for _, project := range projects {
			list, err := a.listSessionsRPC(ctx, project.ID)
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

// trayIconPNG is the fixed outline-and-three-dot template glyph that macOS
// tints for light and dark bars, at the Retina size mygo requests.
func trayIconPNG() []byte { return menuBarIconPNG }

// stopTab ends one session, as the tray row's Stop does: the tab closes and the
// agent it was running goes with it.
func (a *App) stopTab(id string) {
	if tab := a.runs.Get(id); tab != nil {
		a.closeTab(id)
	}
}

// confirmStopAll ends every session, asking first: running agents are terminated
// and unsaved output is lost.
func (a *App) confirmStopAll() {
	tabs := a.runs.List()
	if len(tabs) == 0 {
		return
	}
	result, _ := mygo.Dialog.Message(mygo.MessageOptions{
		Type:          mygo.MessageWarning,
		Title:         t("结束全部会话？", "Stop All Sessions?"),
		Message:       t("正在运行的 Agent 会被终止，未保存的输出会丢失。", "Running agents will be terminated; unsaved output may be lost."),
		Buttons:       []string{t("结束全部会话", "Stop All Sessions"), t("取消", "Cancel")},
		DefaultButton: 1,
		CancelButton:  1,
	})
	if result.Button != 0 {
		return
	}
	ids := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		ids = append(ids, tab.ID)
	}
	for _, id := range ids {
		a.closeTab(id)
	}
}

// trayTooltip is a row's full title and path, as the Swift tray shows on hover.
func trayTooltip(tab *Tab) string {
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = strings.TrimSpace(tab.AgentName)
	}
	path := tab.WorkspacePath
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(path, home) {
		path = "~" + strings.TrimPrefix(path, home)
	}
	if title == "" {
		return path
	}
	return title + "\n" + path
}

var trayIcons sync.Map

// trayAgentIcon draws an agent's mark into the 16pt box a menu item shows.
func trayAgentIcon(kind string) *mygo.MenuIcon {
	if kind == "" {
		return nil
	}
	if cached, ok := trayIcons.Load(kind); ok {
		icon, _ := cached.(*mygo.MenuIcon)
		return icon
	}
	svg := AgentIcon(kind)
	if svg == nil {
		return nil
	}
	rendered := renderMarkWithAlpha(svg, 16, 2)
	var buf bytes.Buffer
	if err := png.Encode(&buf, rendered); err != nil {
		return nil
	}
	// The mark that ships currentColor is drawn as a template, so the menu tints
	// it to its own text colour, light or dark; brand art keeps its colours.
	icon, err := mygo.NewMenuIcon(buf.Bytes(), tintedAgentMarks[kind])
	if err != nil {
		return nil
	}
	trayIcons.Store(kind, icon)
	return icon
}

// renderMarkWithAlpha draws an SVG on white and on black and solves each pixel
// for its colour and coverage: the headless renderer clears to white, so a
// single pass cannot tell an opaque white pixel from an empty one.
func renderMarkWithAlpha(svg *ui.SVG, size int, scale float32) *image.NRGBA {
	layered := func(ground style.Color) *image.RGBA {
		view := func() {
			ui.Box().Style(style.Width(float32(size)), style.Height(float32(size)), style.Background(ground)).Children(func() {
				ui.Image(svg).Style(style.Width(float32(size)), style.Height(float32(size)))
			})
		}
		return ui.Render(view, size, size, scale)
	}
	onWhite := layered(style.RGB(0xFF, 0xFF, 0xFF))
	onBlack := layered(style.RGB(0x00, 0x00, 0x00))
	bounds := onWhite.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	for y := 0; y < bounds.Dy(); y++ {
		for x := 0; x < bounds.Dx(); x++ {
			wi := onWhite.PixOffset(bounds.Min.X+x, bounds.Min.Y+y)
			bi := onBlack.PixOffset(bounds.Min.X+x, bounds.Min.Y+y)
			var alpha float64
			for channel := 0; channel < 3; channel++ {
				white := float64(onWhite.Pix[wi+channel])
				black := float64(onBlack.Pix[bi+channel])
				alpha += 1 - (white-black)/255
			}
			alpha /= 3
			if alpha <= 0.004 {
				continue
			}
			if alpha > 1 {
				alpha = 1
			}
			// The black pass is the colour times the coverage, so dividing it back
			// out recovers the colour the art was drawn in.
			oi := out.PixOffset(x, y)
			out.Pix[oi+0] = clampByte(float64(onBlack.Pix[bi]) / alpha)
			out.Pix[oi+1] = clampByte(float64(onBlack.Pix[bi+1]) / alpha)
			out.Pix[oi+2] = clampByte(float64(onBlack.Pix[bi+2]) / alpha)
			out.Pix[oi+3] = clampByte(alpha * 255)
		}
	}
	return out
}

// clampByte keeps a solved channel in range.
func clampByte(value float64) uint8 {
	if value <= 0 {
		return 0
	}
	if value >= 255 {
		return 255
	}
	return uint8(value + 0.5)
}

// tintedAgentMarks are the agents whose vendored mark is a single-colour glyph:
// a menu draws those in its own text colour, not in ink.
var tintedAgentMarks = map[string]bool{"openCode": true, "opencode": true}
