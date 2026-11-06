package app

import "testing"

// TestFloatingScreenChoice keeps the placement reading honest: the default is
// the pointer's screen, and only the explicit "mainScreen" moves it.
func TestFloatingScreenChoice(t *testing.T) {
	state := &App{settingsValues: map[string]any{}}
	if state.floatingOnMainScreen() {
		t.Fatal("the default should follow the pointer")
	}
	state.settingsValues = map[string]any{"floating": map[string]any{"appearsOn": "mouseScreen"}}
	if state.floatingOnMainScreen() {
		t.Fatal("mouseScreen should follow the pointer")
	}
	state.settingsValues = map[string]any{"floating": map[string]any{"appearsOn": "mainScreen"}}
	if !state.floatingOnMainScreen() {
		t.Fatal("mainScreen should pin the panel to the main display")
	}
}
