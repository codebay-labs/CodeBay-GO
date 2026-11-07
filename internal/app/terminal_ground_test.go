package app

import "testing"

// TestTerminalGroundIsTheCard keeps the grid and the column on one fill in both
// appearances, as the Swift surface does.
func TestTerminalGroundIsTheCard(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		state := New()
		state.appearance = appearance
		state.systemDark = appearance == "dark"
		state.palette = PaletteFor(appearance, state.systemDark)
		options := state.terminalOptions()
		if options.Theme == nil || options.DarkTheme == nil {
			t.Fatalf("%s: themes missing", appearance)
		}
		if options.Theme.Background != state.palette.Surface {
			t.Fatalf("%s: theme ground = %v, want the card %v", appearance, options.Theme.Background, state.palette.Surface)
		}
		if options.DarkTheme.Background != state.palette.Surface {
			t.Fatalf("%s: dark ground = %v, want the card %v", appearance, options.DarkTheme.Background, state.palette.Surface)
		}
	}
}
