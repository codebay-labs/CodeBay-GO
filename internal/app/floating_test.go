package app

import (
	"strings"
	"testing"
)

func TestFloatingAccelerator(t *testing.T) {
	tests := []struct {
		keyCode, modifiers int
		want               string
		errText            string
	}{
		{49, settingsModOption, "Alt+Space", ""},
		{8, settingsModControl, "Ctrl+C", ""},
		{1, settingsModCommand, "Cmd+S", ""},
		{2, settingsModCommand | settingsModShift, "Cmd+Shift+D", ""},
		{8, settingsModControl | settingsModShift, "Ctrl+Shift+C", ""},
		{49, settingsModOption | 1<<16, "Alt+Space", ""},
		{126, settingsModCommand | settingsModShift, "Cmd+Shift+Up", ""},
		{24, settingsModCommand | settingsModShift, "Cmd+Shift+=", ""},
		{37, settingsModCommand | settingsModOption, "Cmd+Alt+L", ""},
		{37, settingsModCommand | settingsModShift, "", "⇧⌘L"},
		{0, 0, "", "未设置热键"},
		{36, 0, "", "修饰键"},
		{36, settingsModShift, "", "修饰键"},
		{999, settingsModCommand, "", "999"},
	}
	for _, test := range tests {
		got, err := floatingAccelerator(test.keyCode, test.modifiers)
		if test.errText != "" {
			if err == nil || !strings.Contains(err.Error(), test.errText) {
				t.Errorf("floatingAccelerator(%d, %d) error = %v, want %q",
					test.keyCode, test.modifiers, err, test.errText)
			}
			continue
		}
		if err != nil {
			t.Errorf("floatingAccelerator(%d, %d): %v", test.keyCode, test.modifiers, err)
			continue
		}
		if got != test.want {
			t.Errorf("floatingAccelerator(%d, %d) = %q, want %q",
				test.keyCode, test.modifiers, got, test.want)
		}
	}
}

func TestFloatingHotkeyLabel(t *testing.T) {
	tests := []struct {
		keyCode, modifiers int
		want               string
	}{
		{49, settingsModOption, "⌥Space"},
		{37, settingsModCommand | settingsModShift, "⇧⌘L"},
		{8, settingsModControl, "⌃C"},
		{36, settingsModCommand, "⌘Enter"},
		{37, 0, "L"},
	}
	for _, test := range tests {
		if got := floatingHotkeyLabel(test.keyCode, test.modifiers); got != test.want {
			t.Errorf("floatingHotkeyLabel(%d, %d) = %q, want %q",
				test.keyCode, test.modifiers, got, test.want)
		}
	}
}

func TestFloatingPlan(t *testing.T) {
	hidden := floatingPlan{}
	shown := floatingPlan{visible: true, tab: "tab-1"}

	if got := togglePlan(hidden, "tab-1"); got != shown {
		t.Fatalf("toggle from hidden = %#v, want %#v", got, shown)
	}
	if got := togglePlan(shown, "tab-1"); got != hidden {
		t.Fatalf("toggle from shown = %#v, want hidden", got)
	}
	empty := togglePlan(hidden, "")
	if !empty.visible || empty.tab != "" {
		t.Fatalf("toggle with no tab = %#v, want visible with no tab", empty)
	}

	if got := followPlan(hidden, "tab-2"); got != hidden {
		t.Fatalf("hidden follow = %#v, want hidden", got)
	}
	if got := followPlan(shown, "tab-2"); got != (floatingPlan{visible: true, tab: "tab-2"}) {
		t.Fatalf("follow another tab = %#v", got)
	}
	if got := followPlan(shown, "tab-1"); got != shown {
		t.Fatalf("follow same tab = %#v, want unchanged", got)
	}
	if got := followPlan(shown, ""); got != (floatingPlan{visible: true}) {
		t.Fatalf("follow no tab = %#v, want visible with no tab", got)
	}
}

func TestFloatingStatusText(t *testing.T) {
	saved := floating.hotkey
	t.Cleanup(func() { floating.hotkey = saved })

	app := &App{}
	floating.hotkey = floatingHotkey{}
	if got := app.floatingStatusText(); got != "尚未注册热键" {
		t.Errorf("empty hotkey status = %q", got)
	}
	floating.hotkey = floatingHotkey{accelerator: "Alt+Space", label: "⌥Space"}
	if got := app.floatingStatusText(); got != "⌥Space 已注册" {
		t.Errorf("registered status = %q", got)
	}
	floating.hotkey = floatingHotkey{label: "⌥Space", problem: "与菜单快捷键 ⇧⌘L 冲突"}
	if got := app.floatingStatusText(); got != "与菜单快捷键 ⇧⌘L 冲突" {
		t.Errorf("failed status = %q", got)
	}
}

// TestTrayMenuHasNoFloatingRow keeps the tray on the Swift app's script: the
// panel is summoned by its hotkey, not from the menu bar.
func TestTrayMenuHasNoFloatingRow(t *testing.T) {
	menu := trayMenuTemplate(nil, trayActions{})
	for _, item := range menu {
		if strings.Contains(item.Label, "悬浮窗") {
			t.Fatalf("tray still offers %q", item.Label)
		}
	}
}
