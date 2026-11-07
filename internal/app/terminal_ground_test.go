package app

import "testing"

// TestTerminalGroundFollowsTheTheme keeps the column on the terminal's own fill:
// a theme brings its ground, and the card is painted with it rather than over it.
func TestTerminalGroundFollowsTheTheme(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		state := New()
		state.appearance = appearance
		state.systemDark = appearance == "dark"
		state.palette = PaletteFor(appearance, state.systemDark)
		options := state.terminalOptions()
		if options.Theme == nil {
			t.Fatalf("%s: no theme", appearance)
		}
		if got := state.terminalGround(); got != options.Theme.Background {
			t.Fatalf("%s: column ground = %v, want the theme's %v", appearance, got, options.Theme.Background)
		}
	}

	// A chosen theme is what the ground reports, not the card colour behind it.
	state := New()
	state.appearance = "dark"
	state.systemDark = true
	state.palette = PaletteFor("dark", true)
	state.settingsValues = map[string]any{
		"terminal": map[string]any{
			"themes": map[string]any{"dark": "acrylic-dark"},
		},
	}
	if got := state.terminalGround(); got != hex(0x202020) {
		t.Fatalf("acrylic-dark ground = %v, want 202020", got)
	}
}
