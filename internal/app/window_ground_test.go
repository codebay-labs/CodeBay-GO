package app

import (
	"testing"
)

// TestWindowGroundIsThePalettesDesk proves the desk under the cards comes from
// the palette's Canvas: #EFEFEF in light, #0F0F0F in dark, a step away from the
// cards' own Surface, and unmoved by whatever ground the terminal theme asks for.
func TestWindowGroundIsThePalettesDesk(t *testing.T) {
	light := New()
	light.appearance = "light"
	light.palette = PaletteFor("light", false)
	if got := light.windowGround(); got != hex(0xEFEFEF) {
		t.Fatalf("light desk = %v, want #EFEFEF", got)
	}
	if luminance(light.windowGround()) >= luminance(light.palette.Surface) {
		t.Fatalf("light desk %v is not darker than the cards %v", light.windowGround(), light.palette.Surface)
	}

	dark := New()
	dark.appearance = "dark"
	dark.systemDark = true
	dark.palette = PaletteFor("dark", true)
	if got := dark.windowGround(); got != hex(0x0F0F0F) {
		t.Fatalf("dark desk = %v, want #0F0F0F", got)
	}
	if luminance(dark.windowGround()) >= luminance(dark.palette.Surface) {
		t.Fatalf("dark desk %v is not darker than the cards %v", dark.windowGround(), dark.palette.Surface)
	}

	// A terminal theme moves the terminal's ground, never the desk's.
	acrylic := New()
	acrylic.appearance = "dark"
	acrylic.systemDark = true
	acrylic.palette = PaletteFor("dark", true)
	acrylic.settingsValues = map[string]any{
		"terminal": map[string]any{"themes": map[string]any{"dark": "acrylic-dark"}},
	}
	if acrylic.terminalGround() != hex(0x202020) {
		t.Fatalf("acrylic ground = %v", acrylic.terminalGround())
	}
	if got := acrylic.windowGround(); got != hex(0x0F0F0F) {
		t.Fatalf("the terminal theme moved the desk to %v", got)
	}
}
