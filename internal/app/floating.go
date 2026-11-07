package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// Panel-only sizes, in DIPs; theme.go owns every shared token.
const (
	floatingWidth  = 760
	floatingHeight = 460
	// The panel grows to the grid it mirrors, up to these: a mirror cannot
	// reflow, so the whole grid has to fit.
	floatingMaxWidth         float32 = 1180
	floatingMaxHeight        float32 = 900
	floatingMinWidth                 = 420
	floatingMinHeight                = 240
	floatingBarHeight        float32 = 36
	floatingComposerHeight   float32 = 46
	floatingDrawerWidth      float32 = 260
	floatingDrawerSessions           = 10
	floatingCorner                   = 12
	headerHeightFloat                = 26
	floatingComposerMaxWidth         = 620
	floatingPadX             float32 = 12

	floatingDefaultSheetOpacity = 0.4
	floatingDefaultGlassOpacity = 0.6
	floatingMinSheetOpacity     = 0.05
	floatingMaxSheetOpacity     = 0.9
	floatingMinGlassOpacity     = 0.15
	floatingMaxGlassOpacity     = 1.0
)

// floating is the panel's state, outside the main window like platform.
// Main thread only.
var floating struct {
	win    *mygo.Window
	view   *MirrorView
	plan   floatingPlan
	err    string
	hotkey floatingHotkey
	// attachedTab is the session the second view shows; "" for none.
	attachedTab string
	// pendingClose is the tab whose close waits for an answer.
	pendingClose string
	// composer is the draft field's identity, so Escape can leave a typing user
	// alone without guessing.
	composer ui.Handle
	// appliedSheet and appliedGlass are what the panel already shows, so a
	// settings render does not touch AppKit when nothing changed.
	appliedSheet float64
	appliedGlass float64
	// render lets the headless renderer draw the panel without a window.
	render bool
}

// floatingHotkey is the registered chord and why it did not register.
type floatingHotkey struct {
	accelerator string
	label       string
	problem     string
}

// floatingPlan is whether the panel is up. Its tab is only a memory of the last
// session shown: the panel picks its own tabs, never the main window's.
type floatingPlan struct {
	visible bool
	tab     string
}

// togglePlan hides a visible panel, and shows the current tab otherwise.
func togglePlan(plan floatingPlan, currentTab string) floatingPlan {
	if plan.visible {
		return floatingPlan{}
	}
	return floatingPlan{visible: true, tab: currentTab}
}

// followPlan keeps a visible panel on the current tab; other states are left
// as they are.
func followPlan(plan floatingPlan, currentTab string) floatingPlan {
	if !plan.visible || plan.tab == currentTab {
		return plan
	}
	return floatingPlan{visible: true, tab: currentTab}
}

// carbonKeys names the mygo accelerator key of each Carbon virtual key code,
// as mygo's macOS backend spells them.
var carbonKeys = map[int]string{
	0: "A", 1: "S", 2: "D", 3: "F", 4: "H", 5: "G", 6: "Z", 7: "X", 8: "C", 9: "V",
	11: "B", 12: "Q", 13: "W", 14: "E", 15: "R", 16: "Y", 17: "T",
	18: "1", 19: "2", 20: "3", 21: "4", 22: "6", 23: "5", 24: "=", 25: "9", 26: "7",
	27: "-", 28: "8", 29: "0", 30: "]", 31: "O", 32: "U", 33: "[", 34: "I", 35: "P",
	36: "Enter", 37: "L", 38: "J", 39: "'", 40: "K", 41: ";", 42: "\\", 43: ",", 44: "/",
	45: "N", 46: "M", 47: ".", 48: "Tab", 49: "Space", 50: "`", 51: "Backspace", 53: "Escape",
	65: "NumDec", 67: "NumMult", 69: "NumAdd", 75: "NumDiv", 78: "NumSub",
	82: "Num0", 83: "Num1", 84: "Num2", 85: "Num3", 86: "Num4", 87: "Num5",
	88: "Num6", 89: "Num7", 91: "Num8", 92: "Num9",
	72: "VolumeUp", 73: "VolumeDown", 74: "VolumeMute",
	96: "F5", 97: "F6", 98: "F7", 99: "F3", 100: "F8", 101: "F9", 103: "F11",
	105: "F13", 106: "F16", 107: "F14", 109: "F10", 111: "F12", 113: "F15",
	115: "Home", 116: "PageUp", 117: "Delete", 118: "F4", 119: "End", 120: "F2",
	121: "PageDown", 122: "F1", 123: "Left", 124: "Right", 125: "Down", 126: "Up",
	64: "F17", 79: "F18", 80: "F19", 90: "F20",
}

// floatingHotkeyLabel renders a stored chord with the key's name, which the
// settings helper cannot know from a bare key code.
func floatingHotkeyLabel(keyCode, modifiers int) string {
	name, ok := carbonKeys[keyCode]
	if !ok {
		return settingsHotkeyLabel(keyCode, modifiers)
	}
	if len([]rune(name)) == 1 {
		name = strings.ToUpper(name)
	}
	label := ""
	if modifiers&settingsModControl != 0 {
		label += "⌃"
	}
	if modifiers&settingsModOption != 0 {
		label += "⌥"
	}
	if modifiers&settingsModShift != 0 {
		label += "⇧"
	}
	if modifiers&settingsModCommand != 0 {
		label += "⌘"
	}
	return label + name
}

// floatingAccelerator converts a stored Carbon chord into a mygo accelerator,
// refusing chords that would shadow a menu key or that mygo cannot register.
func floatingAccelerator(keyCode, modifiers int) (string, error) {
	if keyCode == 0 {
		return "", fmt.Errorf("%s", t("未设置热键", "No hotkey is set"))
	}
	key, ok := carbonKeys[keyCode]
	if !ok {
		return "", fmt.Errorf(t("键码 %d 不支持全局热键", "Key code %d cannot be a global hotkey"), keyCode)
	}
	modifiers &= settingsModCommand | settingsModShift | settingsModOption | settingsModControl
	if modifiers&(settingsModCommand|settingsModOption|settingsModControl) == 0 {
		return "", fmt.Errorf("%s", t("热键需要 ⌘、⌥ 或 ⌃ 修饰键", "A global hotkey needs ⌘, ⌥ or ⌃"))
	}
	if keyCode == 37 && modifiers == settingsModCommand|settingsModShift {
		return "", fmt.Errorf("%s", t("与菜单快捷键 ⇧⌘L 冲突", "Conflicts with the ⇧⌘L menu shortcut"))
	}
	var parts []string
	if modifiers&settingsModCommand != 0 {
		parts = append(parts, "Cmd")
	}
	if modifiers&settingsModControl != 0 {
		parts = append(parts, "Ctrl")
	}
	if modifiers&settingsModOption != 0 {
		parts = append(parts, "Alt")
	}
	if modifiers&settingsModShift != 0 {
		parts = append(parts, "Shift")
	}
	return strings.Join(append(parts, key), "+"), nil
}

// The default chord is ⌥Space, as the Swift client stored it.
const (
	floatingDefaultKeyCode   = 49
	floatingDefaultModifiers = settingsModOption
)

// setupFloating creates the panel hidden and takes its global hotkey. Call it
// once the main window exists.
func (a *App) setupFloating() {
	if floating.win != nil || a.win == nil {
		return
	}
	vibrancy := mygo.VibrancyNone
	// The panel paints itself: the system's material follows the app's light or
	// dark appearance, and behind a light one this dark UI cannot be read.
	vibrancy = mygo.VibrancyNone
	sheetOpacity, glassOpacity := a.floatingSheetOpacity(), a.floatingGlassOpacity()
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:        t("CodeBay Go 悬浮窗", "CodeBay Go Panel"),
		Panel:        true,
		Hidden:       true,
		Frameless:    true,
		Transparent:  true,
		AlwaysOnTop:  true,
		SkipTaskbar:  true,
		Vibrancy:     vibrancy,
		CornerRadius: floatingCorner,
		Width:        floatingWidth,
		Height:       floatingHeight,
		MinWidth:     floatingMinWidth,
		MinHeight:    floatingMinHeight,
		// The panel paints its own background: a window-level alpha would let the
		// window behind it show through the terminal.
		Opacity: 1,
		Content: ui.View(a.floatingView),
	})
	floating.win = win
	floating.appliedSheet, floating.appliedGlass = sheetOpacity, glassOpacity
	a.floatingWin = win
	win.OnClose(func(e *mygo.CloseEvent) {
		if platform.quitting {
			return
		}
		e.PreventDefault()
		a.hideFloating()
	})
	win.OnBlur(a.hideFloating)
	a.registerFloatingHotkey()
}

// registerFloatingHotkey reads floating.hotkey and registers it; a refusal is
// kept for the tray and the settings page rather than dropped.
func (a *App) registerFloatingHotkey() {
	floating.hotkey = floatingHotkey{}
	if !settingsBool(a.settingsValues, true, "floating", "isEnabled") {
		floating.hotkey.problem = t("悬浮窗已关闭，未注册热键", "The panel is off, so no hotkey is registered")
		return
	}
	keyCode := settingsInt(a.settingsValues, floatingDefaultKeyCode, "floating", "hotkey", "keyCode")
	modifiers := settingsInt(a.settingsValues, floatingDefaultModifiers, "floating", "hotkey", "modifiers")
	if keyCode > 0 {
		floating.hotkey.label = floatingHotkeyLabel(keyCode, modifiers)
	}
	accelerator, err := floatingAccelerator(keyCode, modifiers)
	if err != nil {
		floating.hotkey.problem = err.Error()
		return
	}
	if err := mygo.GlobalShortcut.Register(accelerator, a.toggleFloating); err != nil {
		floating.hotkey.problem = t("热键 ", "Hotkey ") + floating.hotkey.label +
			t(" 不可用：", " is unavailable: ") + err.Error()
		return
	}
	floating.hotkey.accelerator = accelerator
}

// reregisterFloatingHotkey applies the current settings to the running hotkey.
func (a *App) reregisterFloatingHotkey() {
	if floating.win == nil {
		return
	}
	if floating.hotkey.accelerator != "" {
		mygo.GlobalShortcut.Unregister(floating.hotkey.accelerator)
	}
	a.registerFloatingHotkey()
}

// floatingSheetOpacity is the panel's own translucency, clamped to its range.
func (a *App) floatingSheetOpacity() float64 {
	return settingsClamp(settingsFloat(a.settingsValues, floatingDefaultSheetOpacity, "floating", "sheetOpacity"), floatingMinSheetOpacity, floatingMaxSheetOpacity)
}

// floatingGlassOpacity is the terminal container's translucency.
func (a *App) floatingGlassOpacity() float64 {
	return settingsClamp(settingsFloat(a.settingsValues, floatingDefaultGlassOpacity, "floating", "glassOpacity"), floatingMinGlassOpacity, floatingMaxGlassOpacity)
}

// applyFloatingAppearance pushes the saved opacities into the live panel. A
// settings render calls it after a write, so AppKit is only touched when one changed.
func (a *App) applyFloatingAppearance() {
	if floating.win == nil {
		return
	}
	if sheet := a.floatingSheetOpacity(); sheet != floating.appliedSheet {
		floating.appliedSheet = sheet
		floating.win.SetOpacity(sheet)
	}
	if glass := a.floatingGlassOpacity(); glass != floating.appliedGlass {
		floating.appliedGlass = glass
		floating.win.Invalidate()
	}
}

// toggleFloating shows the panel on its own tabs or hides it.
func (a *App) toggleFloating() {
	if floating.win == nil {
		return
	}
	a.applyFloatingPlan(togglePlan(floating.plan, a.activeTab))
}

// hideFloating hides the panel and lets go of the second view.
func (a *App) hideFloating() {
	if floating.win != nil && floating.win.IsVisible() {
		floating.win.Hide()
	}
	a.floatingOpen = false
	floating.plan = floatingPlan{}
	a.syncFloatingMirror()
}

// applyFloatingPlan shows or hides the panel. The plan's tab is the main
// window's selection, which the panel deliberately does not follow.
func (a *App) applyFloatingPlan(plan floatingPlan) {
	if !plan.visible {
		a.hideFloating()
		return
	}
	wasOpen := a.floatingOpen
	floating.plan = floatingPlan{visible: true, tab: a.floatingModel().activeTab}
	a.floatingOpen = true
	// A summon starts without the drawer — it covers half a small panel — but only
	// the summon may say so: this runs whenever the plan is applied, and closing
	// the drawer on every one of those would fold it under the pointer.
	if !wasOpen {
		a.floatingModel().drawerOpen = false
	}
	a.syncFloatingMirror()
	if floating.win != nil && !floating.win.IsVisible() {
		a.placeFloating()
		floating.win.Show()
	}
}

// placeFloating puts the panel on the display under the pointer, a third of
// the way down, as a launcher.
func (a *App) placeFloating() {
	if floating.win == nil {
		return
	}
	display := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	if a.floatingOnMainScreen() {
		display = mygo.Screen.PrimaryDisplay()
	}
	width, height := floating.win.Size()
	area := display.WorkArea
	floating.win.SetPosition(area.X+(area.Width-width)/2, area.Y+(area.Height-height)/3)
}

// attachFloatingMirror opens the second view of tabID; a failure stays on
// screen instead of leaving an empty terminal.
func (a *App) attachFloatingMirror(tabID string) {
	if tabID == "" {
		return
	}
	tab := a.runs.Get(tabID)
	if tab == nil || tab.Term() == nil {
		floating.err = t("会话已结束", "The session has ended")
		return
	}
	view, err := tab.Attach()
	if err != nil {
		floating.err = t("无法打开第二视图：", "Cannot open the second view: ") + err.Error()
		return
	}
	// A secondary view starts with bare options; give it the session's font
	// and colors.
	options := a.terminalOptions()
	view.Term().SetFont(options.Font)
	defer func() {
		a.sizePanelForGrid()
		a.fitFloatingFont(a.floatingModel())
	}()
	view.Term().SetTheme(a.floatingTheme(options.Theme), a.floatingTheme(options.DarkTheme))
	floating.view = view
	floating.err = ""
}

// detachFloatingMirror closes the second view; the session keeps running.
func (a *App) detachFloatingMirror() {
	if floating.view != nil {
		floating.view.Close()
		floating.view = nil
	}
	floating.err = ""
}

// syncFloatingMirror gives the second view to the model's active tab, and to
// nothing while the panel is hidden.
func (a *App) syncFloatingMirror() {
	want := ""
	if a.floatingOpen {
		if model := a.floatingModel(); model.activeTab != "" {
			want = model.activeTab
		}
	}
	if want == floating.attachedTab {
		return
	}
	a.detachFloatingMirror()
	floating.attachedTab = ""
	if want == "" {
		return
	}
	a.attachFloatingMirror(want)
	if floating.view != nil {
		floating.attachedTab = want
	}
}

// teardownFloating gives the hotkey and the second view back before quitting.
func (a *App) teardownFloating() {
	if floating.hotkey.accelerator != "" {
		mygo.GlobalShortcut.Unregister(floating.hotkey.accelerator)
	}
	floating.hotkey = floatingHotkey{}
	a.detachFloatingMirror()
	floating.attachedTab = ""
	floating.plan = floatingPlan{}
	a.floatingOpen = false
}

// floatingView builds the panel: its own tab strip, terminal, session drawer
// and composer.
func (a *App) floatingView(c *ui.Context) {
	if floating.win == nil && !floating.render {
		return
	}
	// The panel is always dark, whatever the window's appearance says: it is an
	// overlay on the desktop, and a light one would disagree with it.
	previous := a.palette
	a.palette = PaletteFor("dark", true)
	defer func() { a.palette = previous }()
	c.SetTheme(a.palette.Theme())
	p := a.palette
	// One fill for the chrome and the grid, as the main window's column has: the
	// panel's ground is the terminal theme's own, dimmed by "窗口暗度".
	c.Root().Background(a.floatingGround())
	model := a.floatingModel()
	a.syncFloatingMirror()
	// The panel's Escape is an overlay made before its menus and dialog, which
	// then close first.
	panel := ui.Column(c).Fill()
	escape := panel.OverlayShortcut(0, ui.KeyEscape)
	panel.Children(func() {
		a.floatingBar(c, model)
		ui.Box(c).Height(1).Background(p.Separator)
		// Stretch, or the terminal gets its content's height and the grid ends up
		// one row tall.
		ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.floatingBody(c, model)
			if model.drawerOpen {
				a.floatingDrawer(c, model)
			}
		})
		ui.Box(c).Height(1).Background(p.Separator)
		a.floatingStatusBar(c, model)
	})
	a.floatingCloseDialog(c)
	if escape {
		a.floatingEscape(c, model)
	}
}

// floatingBar is the drag handle: the panel's project, its tab chips and the
// actions over them.
func (a *App) floatingBar(c *ui.Context, model *floatingModel) {
	ui.Row(c).Height(floatingBarHeight).Padding(0, floatingPadX).Gap(8).
		AlignItems(ui.Center).DragWindow().Children(func() {
		a.floatingProjectButton(c, model)
		ui.ScrollHorizontal(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for _, id := range model.tabs {
					a.floatingTabChip(c, model, id)
				}
			})
		})
		a.iconButton(c, "plus", t("新建会话", "New session"), func() {
			floating.composer.Focus(c)
		})
		a.toggleButton(c, "stack", t("会话抽屉", "Session drawer"), model.drawerOpen, func() {
			a.toggleFloatingDrawer(model)
		})
		a.iconButton(c, "x", t("隐藏悬浮窗", "Hide the panel"), a.hideFloating)
	})
}

// floatingProjectButton is the panel's project, with the list as a menu.
func (a *App) floatingProjectButton(c *ui.Context, model *floatingModel) {
	p := a.palette
	button := ui.Row(c).Height(24).Padding(0, 8).Gap(6).Radius(8).Shrink(0).
		AlignItems(ui.Center)
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		if svg := Chrome("folder"); svg != nil {
			ui.Icon(c, svg).Size(13, 13).TextColor(p.Muted)
		}
		ui.Text(c, a.floatingProjectName(model)).FontSize(12).TextColor(p.Ink).
			MaxWidth(160).MaxLines(1).Ellipsis("…")
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
		}
	})
	button.PopoverMenuButton(func(m *ui.Menu) {
		if len(a.projectList) == 0 {
			m.Item(t("还没有项目", "No projects yet")).Disabled(true)
			return
		}
		for _, project := range a.projectList {
			if m.Item(project.Name).Checked(project.ID == model.projectID).Chosen() {
				a.switchFloatingProject(model, project)
			}
		}
	})
}

func (a *App) floatingProjectName(model *floatingModel) string {
	if project, ok := a.project(model.projectID); ok {
		return project.Name
	}
	return t("选择项目", "Pick a project")
}

// switchFloatingProject moves the panel to another project and drops the tabs it
// showed; their sessions keep running outside the panel.
func (a *App) switchFloatingProject(model *floatingModel, project projects.Project) {
	if project.ID == model.projectID {
		return
	}
	model.projectID = project.ID
	// The strip keeps every tab the panel opened: switching a project away and
	// back must find the session where it was left.
	model.activeTab = ""
	for _, id := range model.tabs {
		if tab := a.runs.Get(id); tab != nil && tab.ProjectID == project.ID {
			model.activeTab = id
		}
	}
	a.syncFloatingMirror()
}

// floatingTabChip is one of the panel's sessions: its mark, title and close.
func (a *App) floatingTabChip(c *ui.Context, model *floatingModel, id string) {
	tab := a.runs.Get(id)
	if tab == nil {
		return
	}
	p := a.palette
	row := ui.Row(c.Key("float-tab:"+id)).Height(24).Padding(0, 8).Gap(6).Radius(itemRadius).
		Shrink(0).AlignItems(ui.Center)
	switch {
	case id == model.activeTab:
		row.Background(p.Chip)
	case row.Hovered():
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, tab.AgentKind, 12, agentColor(p, agentsession.AgentKind(tab.AgentKind)))
		ui.Text(c, floatingTabTitle(tab)).FontSize(11).TextColor(p.Ink).
			MaxWidth(120).MaxLines(1).Ellipsis("…")
		close := ui.Row(c).Width(14).Height(14).Radius(4).Shrink(0).Label(t("关闭标签", "Close tab"))
		if close.Hovered() {
			close.Background(p.Hover)
		}
		close.Children(func() {
			ui.Box(c).Width(14).Height(14).Center().Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(c, svg).Size(10, 10).TextColor(p.Faint)
				}
			})
		})
		if close.Clicked() {
			a.requestFloatingClose(tab)
		}
	})
	if row.Clicked() {
		model.activeTab = id
		model.drawerOpen = false
		a.syncFloatingMirror()
	}
}

func floatingTabTitle(tab *Tab) string {
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = strings.TrimSpace(tab.AgentName)
	}
	if title == "" {
		title = t("新会话", "New session")
	}
	return title
}

// floatingBody is the mirror terminal, or why there is none.
func (a *App) floatingBody(c *ui.Context, model *floatingModel) {
	if floating.view == nil || floating.view.Term() == nil {
		// The composer is the pane's empty state, as the Swift panel shows it,
		// rather than a bar bolted under a running session.
		ui.Column(c).Grow(1).MinHeight(0).Center().Gap(12).Padding(16).Children(func() {
			a.floatingPlaceholder(c)
			ui.Row(c).MaxWidth(floatingComposerMaxWidth).FillWidth().Children(func() {
				a.floatingComposer(c, model)
			})
		})
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).Padding(8, floatingPadX, 10, floatingPadX).
		Opacity(float32(a.floatingGlassOpacity())).Children(func() {
		// Clipped: a mirrored local session is drawn at the main window's grid,
		// and must not run over the status bar or the composer.
		terminal.View(c, floating.view.Term()).Fill().Clip().AutoFocus()
	})
}

func (a *App) floatingPlaceholder(c *ui.Context) {
	p := a.palette
	title := t("面板里还没有会话", "No session in the panel")
	detail := t("在下面选个 Agent，回车开始。", "Pick an agent below and press return.")
	if floating.err != "" {
		title, detail = t("悬浮窗打不开会话", "The panel could not open a session"), floating.err
	}
	ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
		ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
		ui.Text(c, detail).FontSize(11).TextColor(p.Muted)
	})
}

// floatingDrawer lists the project's recent conversations and opens one in the
// panel instead of the main window.
func (a *App) floatingDrawer(c *ui.Context, model *floatingModel) {
	p := a.palette
	ui.Column(c).Width(floatingDrawerWidth).Shrink(0).FillHeight().Padding(8).Gap(2).
		Background(p.Raised).Border(1, p.Hairline).Children(func() {
		ui.Text(c, t("最近会话", "Recent sessions")).FontSize(11).Bold().
			TextColor(p.Muted).Padding(4, 2)
		project, ok := a.project(model.projectID)
		if !ok {
			ui.Text(c, t("先选择一个项目", "Pick a project first")).FontSize(11).
				TextColor(p.Faint).Padding(6)
			return
		}
		sessions := firstN(a.sessionsOf(project.ID), floatingDrawerSessions)
		if len(sessions) == 0 {
			ui.Text(c, t("这个项目还没有可恢复的会话", "No resumable sessions yet")).
				FontSize(11).TextColor(p.Faint).Padding(6)
			return
		}
		ui.Scroll(c).Grow(1).Gap(0).Children(func() {
			for _, session := range sessions {
				a.floatingSessionRow(c, model, project, session)
			}
		})
	})
}

func (a *App) floatingSessionRow(c *ui.Context, model *floatingModel,
	project projects.Project, session agentsession.AgentSession) {
	p := a.palette
	row := ui.Row(c.Key("float-drawer:"+session.StableIdentity())).Height(navRowHeight).
		Padding(0, 6).Gap(8).Radius(itemRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, string(session.Agent), 14, agentColor(p, session.Agent))
		ui.Text(c, floatingSessionTitle(session)).FontSize(12).TextColor(p.Ink).
			Grow(1).MaxLines(1).Ellipsis("…")
		ui.Text(c, relative(session.LastActiveAt)).FontSize(10).TextColor(p.Faint)
	})
	if row.Clicked() {
		model.drawerOpen = false
		a.resumeFloatingSession(project, session)
	}
}

func floatingSessionTitle(session agentsession.AgentSession) string {
	title := strings.TrimSpace(session.Title)
	if title == "" {
		return t("（无标题会话）", "(Untitled session)")
	}
	return title
}

// OpenFloatingForRender lets the headless renderer draw the panel on its own.
func (a *App) OpenFloatingForRender() { floating.render = true }

// FloatingViewForRender is the panel's content, for the headless renderer.
func (a *App) FloatingViewForRender(c *ui.Context) { a.floatingView(c) }

// CloseFloatingForRender stops drawing the panel headlessly.
func (a *App) CloseFloatingForRender() { floating.render = false }

// toggleFloatingDrawer opens the drawer and asks the index for the project's
// conversations once.
func (a *App) toggleFloatingDrawer(model *floatingModel) {
	model.drawerOpen = !model.drawerOpen
	defer a.fitFloatingFont(model)
	// The state a summon opens in is the last one the user chose.
	_ = a.saveSetting([]string{"floating", "isDrawerOpen"}, model.drawerOpen)
	if !model.drawerOpen || a.win == nil {
		return
	}
	if project, ok := a.project(model.projectID); ok && a.sessions[project.ID] == nil {
		a.loadSessions(project.ID)
	}
}

// floatingComposer starts a panel session: the draft, the agent it goes to and
// the button that starts it.
func (a *App) floatingComposer(c *ui.Context, model *floatingModel) {
	p := a.palette
	// Two rows, so a narrow pane — the drawer takes half of it — keeps the field
	// legible and the button reachable.
	ui.Column(c).FillWidth().Padding(10).Gap(8).Radius(10).
		Background(p.Raised).Border(1, p.Separator).Children(func() {
		input := ui.TextInput(c, &model.draft).
			Placeholder(t("新会话要做什么…", "What should the session do?")).
			FontSize(12).FillWidth()
		input.Ref(&floating.composer)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			a.floatingAgentButton(c, model)
			ui.Spacer(c)
			if ui.Button(c, t("启动", "Launch")).FontSize(11).
				Label(t("启动会话", "Launch session")).Clicked() {
				a.startFloatingDraft(model)
			}
		})
		if input.Submitted() || c.Shortcut(ui.Cmd, ui.KeyEnter) {
			a.startFloatingDraft(model)
		}
	})
}

// floatingAgentButton is the one agent the composer starts, built-in or the
// user's own.
func (a *App) floatingAgentButton(c *ui.Context, model *floatingModel) {
	p := a.palette
	button := ui.Row(c).Height(toolButtonSize).Padding(0, 8).Gap(6).Radius(8).
		Shrink(0).AlignItems(ui.Center)
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		AgentMark(c, model.draftAgent, 14, agentColor(p, agentsession.AgentKind(model.draftAgent)))
		ui.Text(c, a.floatingAgentName(model.draftAgent)).FontSize(12).TextColor(p.Muted)
		if svg := Chrome("chevron-down"); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(p.Faint)
		}
	})
	if button.Clicked() {
		model.pickerOpen = !model.pickerOpen
	}
	ui.Popover(c, button, &model.pickerOpen, func() {
		a.floatingAgentPickerList(c, model)
	})
}

// floatingAgentPickerList is the panel's agent list: the same rows as the
// composer's picker, choosing the one agent the panel starts.
func (a *App) floatingAgentPickerList(c *ui.Context, model *floatingModel) {
	p := a.popoverPalette()
	enabled := a.enabledBuiltinKinds()
	ui.Column(c).MinWidth(180).Padding(4).Gap(1).Children(func() {
		for _, name := range enabled {
			agent, err := launch.Builtin(launch.Kind(name))
			if err != nil {
				continue
			}
			a.floatingAgentPickerRow(c, model, name, agent.Name)
		}
		for _, definition := range a.customAgents() {
			a.floatingAgentPickerRow(c, model, customAgentKind(definition.ID), definition.Name)
		}
		if len(enabled) == 0 {
			row := ui.Row(c).Height(28).Padding(0, 8).Radius(rowRadius).AlignItems(ui.Center)
			if row.Hovered() {
				row.Background(p.Hover)
			}
			row.Children(func() {
				ui.Text(c, t("没有启用的 Agent，去设置…", "No agents enabled — open Settings…")).FontSize(12).TextColor(p.Muted)
			})
			if row.Clicked() {
				model.pickerOpen = false
				a.showWindow()
				a.openAgentSettings()
			}
		}
	})
}

// floatingAgentPickerRow is one agent in the panel's list.
func (a *App) floatingAgentPickerRow(c *ui.Context, model *floatingModel, kind, name string) {
	p := a.popoverPalette()
	on := model.draftAgent == kind
	row := ui.Row(c).Height(28).Padding(0, 8).Gap(8).Radius(rowRadius).AlignItems(ui.Center)
	if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		AgentMark(c, kind, 14, agentColor(p, agentsession.AgentKind(kind)))
		ui.Text(c, name).FontSize(12).TextColor(p.Ink).Grow(1)
		if on {
			if svg := Chrome("check"); svg != nil {
				ui.Icon(c, svg).Size(11, 11).TextColor(p.Ink)
			}
		}
	})
	if row.Clicked() {
		model.draftAgent = kind
		model.pickerOpen = false
	}
}

func (a *App) floatingAgentName(kind string) string {
	if id, ok := strings.CutPrefix(kind, "custom:"); ok {
		if definition, found := a.customAgentFor(id); found {
			return definition.Name
		}
	}
	if agent, err := launch.Builtin(launch.Kind(kind)); err == nil {
		return agent.Name
	}
	return kind
}

// floatingEscape takes one layer per press: the close prompt, then the drawer,
// then the panel; a focused composer keeps Escape for the text field.
func (a *App) floatingEscape(c *ui.Context, model *floatingModel) {
	switch {
	case floating.pendingClose != "":
		floating.pendingClose = ""
	case model.drawerOpen:
		model.drawerOpen = false
	case c.Focused(floating.composer):
		// The draft field handles Escape; the panel stays up.
	default:
		a.hideFloating()
	}
}

// requestFloatingClose asks before ending a live session, and closes at once
// when the program already ended.
func (a *App) requestFloatingClose(tab *Tab) {
	if tab == nil {
		return
	}
	if exited, _ := tab.Exited(); exited {
		a.closeFloatingTab(tab.ID)
		return
	}
	floating.pendingClose = tab.ID
}

// closeFloatingTab ends one panel session and forgets it.
func (a *App) closeFloatingTab(id string) {
	floating.pendingClose = ""
	model := a.floatingModel()
	model.removeTab(id)
	a.syncFloatingMirror()
	a.closeTab(id)
}

// floatingCloseDialog draws the prompt a close of a live panel session raises.
func (a *App) floatingCloseDialog(c *ui.Context) {
	if floating.pendingClose == "" {
		return
	}
	p := a.palette
	open := true
	ui.Modal(c, &open, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, t("关闭这个标签？", "Close this tab?")).FontSize(15).Bold().TextColor(p.Ink)
			ui.Text(c, t("这会结束正在运行的会话。", "This ends the running session.")).
				FontSize(12).TextColor(p.Muted)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, t("取消", "Cancel")).Clicked() {
					open = false
				}
				if ui.Button(c, t("关闭并结束", "Close and end")).Background(p.Red).
					TextColor(hex(0xFFFFFF)).Clicked() {
					a.closeFloatingTab(floating.pendingClose)
				}
			})
		})
	})
	if !open {
		floating.pendingClose = ""
	}
}

// startFloatingDraft starts the composer's agent with its draft as the first
// message.
func (a *App) startFloatingDraft(model *floatingModel) {
	project, ok := a.project(model.projectID)
	if !ok {
		floating.err = t("先选择一个项目", "Pick a project first")
		return
	}
	kind := model.draftAgent
	if kind == "" {
		kind = a.draftAgentKind()
	}
	if kind == "" {
		floating.err = t("没有可用的 Agent，请先在设置里启用一个。", "No agent is available; enable one in Settings.")
		return
	}
	// startFloatingSessionTab also selects the new tab for the main window, so
	// the selection is put back: the panel launch must not move the user.
	mainTab, mainProject := a.activeTab, a.activeProject
	id, err := a.startFloatingSessionTab(kind, project, "", strings.TrimSpace(model.draft))
	a.activeTab, a.activeProject = mainTab, mainProject
	if err != nil {
		floating.err = err.Error()
		return
	}
	floating.err = ""
	model.draft = ""
	model.addTab(id)
	a.syncFloatingMirror()
}

// resumeFloatingSession reopens an indexed conversation in the panel, where
// openSession would put it in the main window.
func (a *App) resumeFloatingSession(project projects.Project, indexed agentsession.AgentSession) {
	agent, err := launch.Builtin(launch.Kind(indexed.Agent))
	if err != nil {
		floating.err = err.Error()
		return
	}
	conversation := launch.Session{ID: indexed.ID, Title: indexed.Title}
	if indexed.FileURL != nil {
		conversation.FilePath = indexed.FileURL.Path()
	}
	spec, err := launch.Resume(a.launchRequest(agent, project, ""), conversation)
	if err != nil {
		floating.err = err.Error()
		return
	}
	a.openFloatingTab(project, spec, string(indexed.Agent), agent.Name, indexed.ID)
}

// openFloatingTab starts spec on the panel's surface and remembers its tab.
func (a *App) openFloatingTab(project projects.Project, spec launch.Spec, kind, agentName, sessionID string) {
	mainTab, mainProject := a.activeTab, a.activeProject
	tab := a.startTabOnSurface("floating", project, spec, kind, agentName, sessionID, "")
	a.activeTab, a.activeProject = mainTab, mainProject
	if tab == nil {
		return
	}
	floating.err = ""
	model := a.floatingModel()
	model.addTab(tab.ID)
	a.syncFloatingMirror()
}

// floatingStatusText is the settings page's line under the hotkey: the chord
// and whether the system took it.
func (a *App) floatingStatusText() string {
	h := floating.hotkey
	switch {
	case h.problem != "":
		return h.problem
	case h.accelerator != "":
		return h.label + t(" 已注册", " registered")
	case h.label != "":
		return h.label + t(" 已设置", " set")
	}
	return t("尚未注册热键", "No hotkey registered yet")
}

// floatingTrayNote is the tray's line about the panel, or "" when the hotkey
// works.
func (a *App) floatingTrayNote() string {
	if floating.hotkey.problem != "" {
		return truncateRunes(t("悬浮窗：", "Panel: ")+floating.hotkey.problem, 60)
	}
	if floating.hotkey.label != "" {
		return truncateRunes(t("悬浮窗热键 ", "Panel hotkey ")+floating.hotkey.label, 60)
	}
	return ""
}

// floatingSignature tells the tray when its floating rows change.
func (a *App) floatingSignature() string {
	return fmt.Sprintf("%v|%s", a.floatingOpen, a.floatingTrayNote())
}

// floatingStatusBar closes the panel: what is running, where, and the chords
// worth remembering, as the Swift status bar lists them.
func (a *App) floatingStatusBar(c *ui.Context, model *floatingModel) {
	p := a.palette
	live := floating.view != nil && floating.view.Term() != nil
	agent := a.draftAgentName()
	if live {
		if kind := a.floatingActiveKind(model); kind != "" {
			agent = a.floatingAgentName(kind)
		}
	}
	ui.Row(c).Height(headerHeightFloat).Padding(0, floatingPadX).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Width(6).Height(6).Radius(3).Background(func() ui.Color {
			if live {
				return p.Green
			}
			return p.Faint
		}())
		ui.Text(c, func() string {
			if live {
				return "LIVE"
			}
			return "IDLE"
		}()).FontSize(9).LetterSpacing(0.6).TextColor(func() ui.Color {
			if live {
				return p.Green
			}
			return p.Faint
		}())
		ui.Text(c, agent).FontSize(10).TextColor(p.Muted).MaxLines(1)
		if name := a.floatingProjectName(model); name != "" {
			ui.Text(c, "·").FontSize(10).TextColor(p.Faint)
			ui.Text(c, name).FontSize(10).TextColor(p.Faint).MaxLines(1).Ellipsis("…")
		}
		ui.Spacer(c)
		if floating.hotkey.label != "" {
			a.floatingHint(c, floating.hotkey.label, t("唤出", "Toggle"))
		}
		a.floatingHint(c, "⌘L", t("会话", "Sessions"))
		a.floatingHint(c, "⌘T", t("新建", "New"))
	})
}

// floatingHint is one chord and what it does.
func (a *App) floatingHint(c *ui.Context, chord, label string) {
	p := a.palette
	ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
		key := ui.Row(c).Padding(1, 4).Radius(4).Background(p.Chip).AlignItems(ui.Center)
		key.Children(func() {
			ui.Text(c, chord).FontSize(9).TextColor(p.Muted)
		})
		ui.Text(c, label).FontSize(10).TextColor(p.Faint)
	})
}

// floatingActiveKind is the agent kind of the panel's session on screen.
func (a *App) floatingActiveKind(model *floatingModel) string {
	for _, tab := range a.runs.List() {
		if tab.ID == model.activeTab {
			return tab.AgentKind
		}
	}
	return ""
}

// floatingOnMainScreen reports whether the panel opens on the main display
// rather than on the one the pointer is on.
func (a *App) floatingOnMainScreen() bool {
	return settingsString(a.settingsValues, "floating", "appearsOn") == "mainScreen"
}

// OpenFloatingDrawerForRender opens the panel's session drawer headlessly.
func (a *App) OpenFloatingDrawerForRender() { a.floatingModel().drawerOpen = true }

// floatingGround is the panel's fill: the dark terminal theme's background,
// dimmed by "窗口暗度", so the chrome and the grid are one colour.
func (a *App) floatingGround() ui.Color {
	theme := terminalThemeFor(settingsString(a.settingsValues, "terminal", "themes", "dark"), true)
	base := a.palette.Surface
	if theme != nil {
		base = theme.Background
	}
	return mixColor(base, ui.RGB(0x00, 0x00, 0x00), float32(1-a.floatingSheetOpacity())*0.5)
}

// floatingTheme is the terminal theme painted on that ground.
func (a *App) floatingTheme(theme *terminal.Theme) *terminal.Theme {
	if theme == nil {
		return nil
	}
	copied := *theme
	copied.Background = a.floatingGround()
	return &copied
}

// floatingFitFont is the font the panel's mirror can show whole. A mirror keeps
// the main window's grid, which is usually taller than the panel: at the normal
// size the last rows — the prompt among them — fall below the fold.
func (a *App) floatingFitFont(model *floatingModel) terminal.Font {
	font := a.terminalOptions().Font
	if floating.view == nil || floating.view.Term() == nil {
		return font
	}
	cols, rows := floating.view.Term().Size()
	if cols <= 0 || rows <= 0 {
		return font
	}
	width, height := int(floatingWidth), int(floatingHeight)
	if floating.win != nil {
		if w, h := floating.win.Size(); w > 0 && h > 0 {
			width, height = w, h
		}
	}
	available := float32(width) - 2*floatingPadX - 16
	if model != nil && model.drawerOpen {
		available -= floatingDrawerWidth
	}
	usable := float32(height) - floatingBarHeight - 28 - 24
	byWidth := available / (float32(cols) * 0.6)
	byHeight := usable / (float32(rows) * 1.2)
	size := font.Size
	if byWidth < size {
		size = byWidth
	}
	if byHeight < size {
		size = byHeight
	}
	if size < 6 {
		size = 6
	}
	if size > font.Size {
		size = font.Size
	}
	font.Size = size
	return font
}

// fitFloatingFont applies that size to the mirror after a resize or a drawer
// toggle.
func (a *App) fitFloatingFont(model *floatingModel) {
	if floating.view == nil || floating.view.Term() == nil {
		return
	}
	floating.view.Term().SetFont(a.floatingFitFont(model))
}

// sizePanelForGrid grows the panel to the grid the mirror shows. A mirror keeps
// the main window's grid, so a small panel either clips its last rows or shrinks
// the text; making the panel fit keeps the text at its normal size.
func (a *App) sizePanelForGrid() {
	if floating.win == nil {
		return
	}
	if floating.view == nil || floating.view.Term() == nil {
		return
	}
	cols, rows := floating.view.Term().Size()
	if cols <= 0 || rows <= 0 {
		return
	}
	font := a.terminalOptions().Font
	cellWidth := font.Size * 0.6
	cellHeight := font.Size * 1.2
	width := float32(cols)*cellWidth + 2*floatingPadX + 16
	height := float32(rows)*cellHeight + floatingBarHeight + 28 + 24
	width = clampFloat(width, floatingMinWidth, floatingMaxWidth)
	height = clampFloat(height, floatingMinHeight, floatingMaxHeight)
	floating.win.SetSize(int(width), int(height))
}

// clampFloat keeps v between lo and hi.
func clampFloat(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
