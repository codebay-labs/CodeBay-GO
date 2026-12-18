package app

import (
	"image/color"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestSwitchOnTrackContrastsItsKnob pins the dark-theme bug: MyGo's knob is always
// pure white, so an on track filled with the chrome's near-white Accent read as
// one blank pill with no visible knob.
func TestSwitchOnTrackContrastsItsKnob(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		state := &App{palette: PaletteFor(appearance, false)}
		on := true
		// Under the app's own theme: the bug is the palette's neutral Accent,
		// not MyGo's default one.
		view := func() {
			ui.Themed(state.palette.Theme()).Style(s.Padding(12)).Children(func() {
				state.switchControl(&on).Label("启用")
			})
		}
		tt := ui.NewTester(view, 140, 70)
		tt.Frame()
		sw, ok := tt.AccessNamed("启用")
		if !ok {
			t.Fatalf("%s: no switch; texts = %v", appearance, tt.Texts())
		}
		img := tt.Image()
		// On puts the knob at the right, so the left end is bare track.
		track := img.RGBAAt(int(sw.Bounds.X+3), int(sw.Bounds.Y+sw.Bounds.H/2))
		white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
		if step := levels(track, white); step < 40 {
			t.Fatalf("%s: on track %v is only %d levels from the white knob", appearance, track, step)
		}
	}
}

// The themed wrapper must not swallow the toggle: every settings switch reads
// Changed to write its value back.
func TestSwitchControlStillReportsChanged(t *testing.T) {
	state := &App{palette: Dark()}
	on := false
	changed := false
	view := func() {
		ui.Row().Style(s.Padding(12)).Children(func() {
			state.switchControl(&on).Label("启用").OnChange(func() {
				changed = true
			})
		})
	}
	tt := ui.NewTester(view, 140, 70)
	tt.Frame()
	if err := tt.Click("启用"); err != nil {
		t.Fatalf("cannot click the switch: %v", err)
	}
	tt.Frame()
	if !on || !changed {
		t.Fatalf("toggle lost through the themed wrapper: on=%t changed=%t", on, changed)
	}
}
