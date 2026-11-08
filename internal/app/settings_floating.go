package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// floatingHotkeys are the summon chords the settings offer, in the accelerator
// syntax MyGo's GlobalShortcut takes: a system-wide chord that another app has
// taken fails to register, and the page says so.
var floatingHotkeys = []settingsChoice{
	{"⌥ Space", "Alt+Space"},
	{"⌃⌥ Space", "Ctrl+Alt+Space"},
	{"⌥ ⇧ Space", "Alt+Shift+Space"},
	{"⌃ ⌥ ⌘ Space", "Ctrl+Alt+Cmd+Space"},
	{"F8", "F8"},
	{"F9", "F9"},
}

// settingsFloatingPage is the Agent window's page: whether it is on, the chord
// that summons it, and what it remembers.
func (a *App) settingsFloatingPage(c *ui.Context, writeErr *string) {
	enabled := settingsBool(a.settingsValues, true, "floating", "isEnabled")
	a.settingsGroup(c, func() {
		a.settingsToggle(c, t("启用悬浮窗", "Enable the Agent Window"),
			t("一个手机比例的面板，浮在所有应用之上，显示并操作 Agent 会话", "A phone-shaped panel over every app that shows and drives agent sessions"),
			[]string{"floating", "isEnabled"}, true, writeErr)
		a.settingsSelectField(c, t("唤起快捷键", "Summon Shortcut"), []string{"floating", "summonShortcut"}, floatingHotkeys,
			floatingSettingsFrom(a.settingsValues).hotkey, settingsKeepValue, writeErr)
	})
	// The chord is registered when the page is drawn after a change: a shortcut
	// that fails here is the one a user needs told about, because the panel it
	// would open is the only way back to it.
	if enabled {
		if problem := a.floating.hotkey.problem; problem != "" {
			ui.Row(c).Padding(0, 2, 8, 2).Children(func() {
				ui.Text(c, t("快捷键注册失败：", "The shortcut could not be registered: ")+problem).
					FontSize(11).TextColor(a.palette.Red).MaxLines(2)
			})
		}
		a.settingsGroup(c, func() {
			a.settingsRow(c, t("当前状态", "Now"), "", func() {
				label := t("已收起", "Collapsed")
				if a.floating.visible && a.floating.phase == phaseExpanded {
					label = t("已展开", "Expanded")
				} else if a.floating.visible {
					label = t("贴在屏幕边缘", "Snapped to an edge") + " · " + a.floatingEdgeLabel()
				}
				ui.Text(c, label).FontSize(12).TextColor(a.palette.Muted)
			})
			a.settingsRow(c, t("显示", "Show"), "", func() {
				if ui.Button(c, t("打开悬浮窗", "Open the Agent Window")).FontSize(12).Clicked() {
					a.requestFloatingFromUser()
				}
			})
			a.settingsRow(c, t("重置位置", "Reset Position"), t("忘掉记住的屏幕位置与吸附边", "Forget the remembered position and edge"), func() {
				if ui.Button(c, t("重置", "Reset")).FontSize(12).Clicked() {
					if _, err := a.settingsStore.Patch(map[string]any{"floating": map[string]any{
						"x":    float64(0),
						"y":    float64(0),
						"edge": "right",
					}}); err != nil {
						*writeErr = err.Error()
						return
					}
					a.reload()
					a.floating.edge = edgeRight
					if a.floating.win != nil {
						a.placeFloating()
					}
				}
			})
		})
	}
	a.settingsSectionTitle(c, t("快捷键", "Shortcuts"))
	a.settingsGroup(c, func() {
		a.settingsRow(c, t("切换 Agent", "Switch Agent"), "", func() {
			ui.Text(c, "⌘ ←  ⌘ →").FontSize(12).TextColor(a.palette.Muted)
		})
		a.settingsRow(c, t("切换会话", "Switch Session"), "", func() {
			ui.Text(c, "⌘ ↑  ⌘ ↓").FontSize(12).TextColor(a.palette.Muted)
		})
		a.settingsRow(c, t("收起悬浮窗", "Put the Panel Away"), "", func() {
			ui.Text(c, "⌘ Esc").FontSize(12).TextColor(a.palette.Muted)
		})
	})
	a.settingsFooter(c, t("⌘ 方向键只在悬浮窗拿到键盘时生效，不会和终端里的快捷键冲突。",
		"The arrow chords work only while the panel has the keyboard, so they never fight the terminal's own shortcuts."))
}

// floatingEdgeLabel names the edge the panel is attached to.
func (a *App) floatingEdgeLabel() string {
	switch a.floating.edge {
	case edgeLeft:
		return t("左侧", "left")
	case edgeRight:
		return t("右侧", "right")
	case edgeTop:
		return t("顶部", "top")
	case edgeBottom:
		return t("底部", "bottom")
	}
	return t("自由位置", "free")
}

// floatingHotkeyLabel renders a stored accelerator the way the page names it:
// the stored form is what GlobalShortcut takes, and a page that edits it needs
// to say it in keys a person presses.
func floatingHotkeyLabel(accelerator string) string {
	for _, choice := range floatingHotkeys {
		if choice.value == accelerator {
			return choice.label
		}
	}
	return strings.ReplaceAll(accelerator, "+", " ")
}
