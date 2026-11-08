package app

import (
	"testing"
)

// TestWindowGroundStepsAwayFromTheCard proves the desk under the cards is never
// the cards' own colour: a light card sits on a darker desk and a dark one on a
// lighter desk, whatever theme supplies the ground.
func TestWindowGroundStepsAwayFromTheCard(t *testing.T) {
	light := New()
	light.appearance = "light"
	light.palette = PaletteFor("light", false)
	if light.windowGround() == light.terminalGround() {
		t.Fatal("the light desk matches the card")
	}
	if luminance(light.windowGround()) >= luminance(light.terminalGround()) {
		t.Fatalf("light desk %v is not darker than the card %v", light.windowGround(), light.terminalGround())
	}

	dark := New()
	dark.appearance = "dark"
	dark.systemDark = true
	dark.palette = PaletteFor("dark", true)
	if luminance(dark.windowGround()) <= luminance(dark.terminalGround()) {
		t.Fatalf("dark desk %v is not lighter than the card %v", dark.windowGround(), dark.terminalGround())
	}

	// Another theme moves both together, and the step stays.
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
	if luminance(acrylic.windowGround()) <= luminance(acrylic.terminalGround()) {
		t.Fatalf("acrylic desk %v is not lighter than the card %v", acrylic.windowGround(), acrylic.terminalGround())
	}
}
