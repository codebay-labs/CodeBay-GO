package app

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// darkAppLightPanel is an app whose appearance is dark while the system is
// light, which is how the Agent panel ended up light over a dark app.
func darkAppLightPanel() *App {
	state := New()
	state.appearance = "dark"
	state.systemDark = true
	state.palette = PaletteFor("dark", true)
	state.settingsValues = map[string]any{
		"terminal": map[string]any{"themes": map[string]any{"dark": "acrylic-dark", "light": "april"}},
	}
	return state
}

// The panel follows the system appearance, so its session has to carry both
// themes: the app was dark, the panel light, and a session opened with the dark
// theme alone painted a black conversation inside the light card.
func TestPanelSessionsCarryBothThemes(t *testing.T) {
	state := darkAppLightPanel()
	light, dark := state.terminalThemesForSurface("floating")
	if light == nil || light.Background != hex(0xFFFFFF) {
		t.Fatalf("panel light ground = %v, want april's FFFFFF", light)
	}
	if dark == nil || dark.Background != hex(0x202020) {
		t.Fatalf("panel dark ground = %v, want acrylic-dark's 202020", dark)
	}
	// The main window pins the app's palette, so its sessions keep the pair it
	// was opened with: both slots of a dark app hold the dark theme.
	mainTheme, mainDark := state.terminalThemesForSurface("main")
	if mainTheme == nil || mainTheme.Background != hex(0x202020) ||
		mainDark == nil || mainDark.Background != hex(0x202020) {
		t.Fatalf("main window theme = %v/%v, want acrylic-dark in both slots", mainTheme, mainDark)
	}
}

// The pair is what the view reads: the same terminal paints the light theme in
// a light frame and the dark one in a dark frame.
func TestPanelTerminalPaintsTheFrameAppearance(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library: %v", err)
	}
	state := darkAppLightPanel()
	theme, dark := state.terminalThemesForSurface("floating")
	term, err := terminal.New(terminal.Options{Theme: theme, DarkTheme: dark})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Feed([]byte("hello\r\n"))

	paint := func(darkFrame bool) ui.Color {
		img := ui.Render(func(c *ui.Context) {
			if darkFrame {
				c.SetTheme(ui.DarkTheme())
			}
			terminal.View(c, term).Fill()
		}, 240, 120, 1)
		px := img.RGBAAt(220, 100)
		return ui.RGB(px.R, px.G, px.B)
	}
	if got := paint(false); got != hex(0xFFFFFF) {
		t.Errorf("a light frame painted the panel's terminal %v, want april's FFFFFF", got)
	}
	if got := paint(true); got != hex(0x202020) {
		t.Errorf("a dark frame painted the panel's terminal %v, want acrylic-dark's 202020", got)
	}
}
