package app

import (
	"image/color"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestThemeAccentIsTheChromesGraphite: MyGo borders a focused field, colours
// its caret and fills the checked controls with the theme's Accent, so it is
// the palette's graphite rather than the brand blue the chrome never shows.
func TestThemeAccentIsTheChromesGraphite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		palette Palette
	}{{"light", Light()}, {"dark", Dark()}} {
		theme := tc.palette.Theme()
		if theme.Accent != tc.palette.Accent {
			t.Errorf("%s: accent = %v, want the palette's %v", tc.name, theme.Accent, tc.palette.Accent)
		}
		if theme.Accent == tc.palette.Brand {
			t.Errorf("%s: the fields ring themselves in the brand blue", tc.name)
		}
		if theme.AccentText != tc.palette.OnInk {
			t.Errorf("%s: text on the accent = %v, want %v", tc.name, theme.AccentText, tc.palette.OnInk)
		}
		if theme.Focus != tc.palette.Ring {
			t.Errorf("%s: focus ring = %v, want %v", tc.name, theme.Focus, tc.palette.Ring)
		}
		if spread(theme.Focus) > 12 {
			t.Errorf("%s: the focus ring is a colour of its own: %v", tc.name, theme.Focus)
		}
	}
}

// TestFocusedFieldRingsInTheChromesInk: the border MyGo draws around a focused
// field is neutral — a blue one is what the window does not otherwise show.
func TestFocusedFieldRingsInTheChromesInk(t *testing.T) {
	for _, tc := range []struct {
		name    string
		palette Palette
	}{{"light", Light()}, {"dark", Dark()}} {
		palette := tc.palette
		var value string
		view := func() {
			c := ui.Current()
			c.SetTheme(palette.Theme())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(palette.Surface), s.Padding(20)).Children(func() {
				ui.TextInput(bindUI(&value)).Style(s.Width(200))
			})
		}
		tt := ui.NewTester(view, 320, 140)
		tt.Frame()
		tt.ClickAt(ui.Point{X: 100, Y: 36})
		tt.Frame()

		// Nothing else is drawn here, so the field's border is the pixel
		// furthest from the surface it sits on.
		img := tt.Image()
		surface := color.RGBA{R: palette.Surface.R, G: palette.Surface.G, B: palette.Surface.B, A: 255}
		border := surface
		for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
			for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
				if px := img.RGBAAt(x, y); fail(px, surface) > fail(border, surface) {
					border = px
				}
			}
		}
		if spread(s.RGB(border.R, border.G, border.B)) > 12 {
			t.Errorf("%s: the focused field's border is %v, a colour of its own", tc.name, border)
		}
	}
}

// spread is how far apart a colour's channels are: a neutral is under a few.
func spread(c s.Color) int {
	lo, hi := 255, 0
	for _, v := range []int{int(c.R), int(c.G), int(c.B)} {
		lo = min(lo, v)
		hi = max(hi, v)
	}
	return hi - lo
}

// fail is how far a colour stands from another, in the channel that differs most.
func fail(a, b color.RGBA) int {
	step := 0
	for _, diff := range []int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B)} {
		if diff < 0 {
			diff = -diff
		}
		step = max(step, diff)
	}
	return step
}
