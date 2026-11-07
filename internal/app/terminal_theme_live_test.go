package app

import "testing"

// TestTerminalThemeFollowsTheSetting proves a picked theme reaches the options a
// terminal is opened with, and that repainting without terminals is harmless.
func TestTerminalThemeFollowsTheSetting(t *testing.T) {
	state := New()
	state.appearance = "dark"
	state.systemDark = true
	state.palette = PaletteFor("dark", true)
	state.settingsValues = map[string]any{
		"terminal": map[string]any{"themes": map[string]any{"dark": "acrylic-dark"}},
	}
	if got := state.terminalOptions().Theme.Background; got != hex(0x202020) {
		t.Fatalf("theme ground = %v, want acrylic-dark's 202020", got)
	}
	// Nothing is running, so this must be a no-op rather than a panic.
	state.applyTerminalTheme()
}
