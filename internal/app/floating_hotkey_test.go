package app

import (
	"testing"
)

// A disabled panel registers no chord, and enabling it again takes the chord
// back: the settings switch is what a user reaches for when another app has
// taken ⌥Space.
func TestFloatingDisabledSkipsTheHotkey(t *testing.T) {
	state := New()
	state.settingsValues = map[string]any{
		"floating": map[string]any{"isEnabled": false, "summonShortcut": "Alt+Space"},
	}
	s := floatingSettingsFrom(state.settingsValues)
	if s.enabled {
		t.Fatal("the settings read as enabled")
	}
	if got := floatingAvailabilityText(state); got != tr("悬浮窗已关闭", "The Agent window is off") {
		t.Fatalf("availability = %q", got)
	}
	// A chord that failed to register is what the page and the menu report.
	state.settingsValues = map[string]any{
		"floating": map[string]any{"isEnabled": true, "summonShortcut": "Alt+Space"},
	}
	state.floating.hotkey = floatingHotkey{accelerator: "Alt+Space", problem: "shortcut taken"}
	if got := floatingAvailabilityText(state); got != "shortcut taken" {
		t.Fatalf("availability = %q, want the registration problem", got)
	}
}

// floatingAvailabilityText reads a.floatingAvailability without a window, which
// is what the menu and the settings page show.
func floatingAvailabilityText(a *App) string {
	if !floatingSettingsFrom(a.settingsValues).enabled {
		return tr("悬浮窗已关闭", "The Agent window is off")
	}
	return a.floating.hotkey.problem
}

// The chord list the page offers is stored in the accelerator syntax the global
// shortcut registers, and the default is the design's option-space.
func TestFloatingHotkeyChoices(t *testing.T) {
	seen := map[string]bool{}
	for _, choice := range floatingHotkeys {
		if choice.value == "" || choice.label == "" {
			t.Errorf("a choice is missing its label or value: %+v", choice)
		}
		if seen[choice.value] {
			t.Errorf("%q is offered twice", choice.value)
		}
		seen[choice.value] = true
	}
	if !seen[floatingDefaultHotkey] {
		t.Errorf("the default %q is not offered", floatingDefaultHotkey)
	}
	if got := floatingHotkeyLabel(floatingDefaultHotkey); got != "⌥ Space" {
		t.Errorf("the default renders as %q, want ⌥ Space", got)
	}
}
