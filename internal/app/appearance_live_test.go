package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRailAppearanceTogglesMainWindowImmediately(t *testing.T) {
	state := homeTestApp(t)
	state.palette = Light()
	state.appearance = "light"
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	chooseDesktopManagement(t, tt, "切换外观")
	tt.Frame()
	if !state.palette.Dark || state.appearance != "dark" {
		t.Fatalf("appearance=%q dark=%t, want dark", state.appearance, state.palette.Dark)
	}
	if state.modelContext == nil || !state.modelContext.Theme().Dark {
		t.Fatalf("main window theme did not switch to dark immediately")
	}
}
