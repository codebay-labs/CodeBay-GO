package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Panel-only sizes, in DIPs; theme.go owns every shared token.
const (
	floatingWidth             = 760
	floatingHeight            = 460
	floatingMinWidth          = 420
	floatingMinHeight         = 240
	floatingBarHeight float32 = 36
	floatingCorner            = 12
	floatingPadX      float32 = 12
)

// floating is the panel's state, outside the main window like platform.
// Main thread only.
var floating struct {
	win    *mygo.Window
	view   *MirrorView
	plan   floatingPlan
	err    string
	hotkey floatingHotkey
}

// floatingHotkey is the registered chord and why it did not register.
type floatingHotkey struct {
	accelerator string
	label       string
	problem     string
}

// floatingPlan is what the panel shows: whether it is up, and the tab whose
// mirror it shows ("" for none).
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
		return "", fmt.Errorf("未设置热键")
	}
	key, ok := carbonKeys[keyCode]
	if !ok {
		return "", fmt.Errorf("键码 %d 不支持全局热键", keyCode)
	}
	modifiers &= settingsModCommand | settingsModShift | settingsModOption | settingsModControl
	if modifiers&(settingsModCommand|settingsModOption|settingsModControl) == 0 {
		return "", fmt.Errorf("热键需要 ⌘、⌥ 或 ⌃ 修饰键")
	}
	if keyCode == 37 && modifiers == settingsModCommand|settingsModShift {
		return "", fmt.Errorf("与菜单快捷键 ⇧⌘L 冲突")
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
	if settingsBool(a.settingsValues, true, "floating", "usesGlass") {
		vibrancy = mygo.VibrancyHUD
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:        "CodeBay 悬浮窗",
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
		Content:      ui.View(a.floatingView),
	})
	floating.win = win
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
		floating.hotkey.problem = "悬浮窗已关闭，未注册热键"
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
		floating.hotkey.problem = "热键 " + floating.hotkey.label + " 不可用：" + err.Error()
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

// toggleFloating shows the panel on the current tab or hides it.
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
	a.detachFloatingMirror()
	floating.plan = floatingPlan{}
	a.floatingOpen = false
}

// applyFloatingPlan moves the panel to plan: it attaches or drops the mirror
// as the tab changes, and only touches the window when showing or hiding.
func (a *App) applyFloatingPlan(plan floatingPlan) {
	if plan == floating.plan {
		return
	}
	if !plan.visible {
		a.hideFloating()
		return
	}
	if plan.tab != floating.plan.tab {
		a.detachFloatingMirror()
		a.attachFloatingMirror(plan.tab)
	}
	floating.plan = plan
	a.floatingOpen = true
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
		floating.err = "会话已结束"
		return
	}
	view, err := tab.Attach()
	if err != nil {
		floating.err = "无法打开第二视图：" + err.Error()
		return
	}
	// A secondary view starts with bare options; give it the session's font
	// and colors.
	options := a.terminalOptions()
	view.Term().SetFont(options.Font)
	view.Term().SetTheme(options.Theme, options.DarkTheme)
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

// teardownFloating gives the hotkey and the second view back before quitting.
func (a *App) teardownFloating() {
	if floating.hotkey.accelerator != "" {
		mygo.GlobalShortcut.Unregister(floating.hotkey.accelerator)
	}
	floating.hotkey = floatingHotkey{}
	a.detachFloatingMirror()
	floating.plan = floatingPlan{}
	a.floatingOpen = false
}

// floatingView builds the panel: one bar over the current tab's mirror.
func (a *App) floatingView(c *ui.Context) {
	if floating.win == nil {
		return
	}
	if c.Shortcut(0, ui.KeyEscape) {
		a.hideFloating()
	}
	a.applyFloatingPlan(followPlan(floating.plan, a.activeTab))
	c.SetTheme(a.palette.Theme())
	p := a.palette
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	} else {
		c.Root().Background(p.Surface)
	}
	ui.Column(c).Fill().Children(func() {
		a.floatingBar(c)
		ui.Box(c).Height(1).Background(p.Separator)
		a.floatingBody(c)
	})
}

// floatingBar is the drag handle: project, branch, title and the close mark.
func (a *App) floatingBar(c *ui.Context) {
	p := a.palette
	tab := a.runs.Get(floating.plan.tab)
	ui.Row(c).Height(floatingBarHeight).Padding(0, floatingPadX).Gap(8).
		AlignItems(ui.Center).DragWindow().Children(func() {
		name, branch := "CodeBay", ""
		if tab != nil {
			if project, ok := a.project(tab.ProjectID); ok {
				name = project.Name
				a.ensurePanels(project)
				branch = a.panelsFor(tab.ProjectID).branch
			}
		}
		ui.Text(c, name).FontSize(12).Bold().TextColor(p.Ink).MaxWidth(180).Ellipsis("…")
		if branch != "" {
			ui.Text(c, "⎇ "+branch).FontSize(10).TextColor(p.Faint).MaxWidth(150).Ellipsis("…")
		}
		title := ""
		if tab != nil {
			title = strings.TrimSpace(tab.Title)
			if title == "" {
				title = tab.AgentName
			}
		}
		ui.Text(c, title).FontSize(11).TextColor(p.Muted).Grow(1).Ellipsis("…")
		if ui.Button(c, "关闭").FontSize(11).Label("隐藏悬浮窗").Clicked() {
			a.hideFloating()
		}
	})
}

// floatingBody is the mirror terminal, or why there is none.
func (a *App) floatingBody(c *ui.Context) {
	if floating.view == nil || floating.view.Term() == nil {
		a.floatingPlaceholder(c)
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).Padding(8, floatingPadX, 10, floatingPadX).
		Children(func() {
			terminal.View(c, floating.view.Term()).Fill().AutoFocus()
		})
}

func (a *App) floatingPlaceholder(c *ui.Context) {
	p := a.palette
	title, detail := "没有正在跑的会话", "回主窗口开一个会话，再按热键回来。"
	if floating.err != "" {
		title, detail = "悬浮窗打不开会话", floating.err
	}
	ui.Column(c).Grow(1).Center().Gap(10).Children(func() {
		ui.Text(c, title).FontSize(15).Bold().TextColor(p.Ink)
		ui.Text(c, detail).FontSize(11).TextColor(p.Muted)
		if ui.PrimaryButton(c, "回主窗口").Clicked() {
			a.showWindow()
			a.hideFloating()
		}
	})
}

// floatingStatusText is the settings page's line under the hotkey: the chord
// and whether the system took it.
func (a *App) floatingStatusText() string {
	h := floating.hotkey
	switch {
	case h.problem != "":
		return h.problem
	case h.accelerator != "":
		return h.label + " 已注册"
	case h.label != "":
		return h.label + " 已设置"
	}
	return "尚未注册热键"
}

// floatingTrayNote is the tray's line about the panel, or "" when the hotkey
// works.
func (a *App) floatingTrayNote() string {
	if floating.hotkey.problem != "" {
		return truncateRunes("悬浮窗："+floating.hotkey.problem, 60)
	}
	if floating.hotkey.label != "" {
		return truncateRunes("悬浮窗热键 "+floating.hotkey.label, 60)
	}
	return ""
}

// floatingSignature tells the tray when its floating rows change.
func (a *App) floatingSignature() string {
	return fmt.Sprintf("%v|%s", a.floatingOpen, a.floatingTrayNote())
}
