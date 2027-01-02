package app

import (
	"strings"
	"testing"
)

// TestSettingsSkinFollowsTheTheme is the guard for the flash a theme switch
// left behind: a hidden window keeps the frame it drew, so a palette that
// changed while it was closed has to be noticed before it is shown again.
func TestSettingsSkinFollowsTheTheme(t *testing.T) {
	state := &App{settingsValues: map[string]any{}}
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	light := state.settingsSkin()

	state.appearance = "dark"
	state.palette = PaletteFor("dark", false).onGround(state.terminalGround())
	dark := state.settingsSkin()

	if light == dark {
		t.Fatal("the skin did not change with the palette: a stale frame would show")
	}

	state.settingsPage = 2
	if state.settingsSkin() == dark {
		t.Fatal("the skin ignores the page")
	}
}

// TestWindowBackgroundFollowsTheTheme is the guard for the flash a theme
// switch showed: a window paints its own colour until a frame of the new
// appearance arrives, so that colour has to be the theme's, not the system's.
func TestWindowBackgroundFollowsTheTheme(t *testing.T) {
	state := &App{settingsValues: map[string]any{}}
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	lightMain, lightSettings := state.windowBackground(), state.settingsBackground()

	state.appearance = "dark"
	state.palette = PaletteFor("dark", false).onGround(state.terminalGround())
	darkMain, darkSettings := state.windowBackground(), state.settingsBackground()

	if lightMain == darkMain || lightSettings == darkSettings {
		t.Fatalf("a window kept one colour across themes: %q %q / %q %q",
			lightMain, darkMain, lightSettings, darkSettings)
	}
	for _, c := range []string{lightMain, darkMain, lightSettings, darkSettings} {
		if !strings.HasPrefix(c, "#") || len(c) != 7 {
			t.Fatalf("background %q is not a hex colour a window takes", c)
		}
	}

	// Settings content inherits the group chat message area ground; keep the
	// baseline literal so the window pre-paint colour tracks the page itself.
	state.appearance = "light"
	state.palette = PaletteFor("light", false).onGround(state.terminalGround())
	if got, want := state.settingsBackground(), "#F8F8F6"; got != want {
		t.Fatalf("settings background = %q, want group chat ground %q", got, want)
	}
	state.appearance = "dark"
	state.palette = PaletteFor("dark", false).onGround(state.terminalGround())
	if got, want := state.settingsBackground(), "#191919"; got != want {
		t.Fatalf("dark settings background = %q, want group chat ground %q", got, want)
	}
}
