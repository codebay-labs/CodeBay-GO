package app

import (
	"image/color"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The neutral control accent and the explicit Sage-Soft9 focus outline serve
// different purposes. Keep the actual design literals independent of palette
// derivation, and the 1px focus bounds so fields never regain a thick halo.
func TestThemeAccentIsTheChromesGraphite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		palette Palette
		focus   s.Color
	}{{"light", Light(), hex(0x356E5C)}, {"dark", Dark(), hex(0x9DC9B6)}} {
		theme := tc.palette.Theme()
		if theme.Accent != tc.palette.Accent || spread(theme.Accent) > 12 {
			t.Errorf("%s: neutral control accent = %v, want palette graphite %v", tc.name, theme.Accent, tc.palette.Accent)
		}
		if theme.Accent == tc.palette.Brand {
			t.Errorf("%s: the general chrome accent lost its neutral hierarchy", tc.name)
		}
		if theme.AccentText != tc.palette.OnInk {
			t.Errorf("%s: text on the accent = %v, want %v", tc.name, theme.AccentText, tc.palette.OnInk)
		}
		if theme.Focus != tc.focus || tc.palette.Brand != tc.focus || theme.FocusRingWidth != 1 || theme.FocusRingOffset != 0 {
			t.Errorf("%s: focus = %v, width %v offset %v, want subtle Sage %v", tc.name, theme.Focus, theme.FocusRingWidth, theme.FocusRingOffset, tc.focus)
		}
	}
}

// Inspect an actual shared form field rather than the darkest pixel of the
// entire input: that might just be text or a resting neutral border. The Sage
// outline should only appear when the field gains focus.
func TestFocusedFieldRingsInTheChromesInk(t *testing.T) {
	for _, tc := range []struct {
		name    string
		palette Palette
		focus   s.Color
	}{{"light", Light(), hex(0x356E5C)}, {"dark", Dark(), hex(0x9DC9B6)}} {
		palette := tc.palette
		var value string
		view := func() {
			c := ui.Current()
			c.SetTheme(palette.Theme())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(palette.Surface), s.Padding(20)).Children(func() {
				panelTextInput(palette, bindUI(&value)).Style(s.Width(200))
			})
		}
		tt := ui.NewTester(view, 320, 140)
		tt.SetDark(palette.Dark)
		tt.Frame()
		target := color.RGBA{R: tc.focus.R, G: tc.focus.G, B: tc.focus.B, A: 255}
		pixelCount := func() int {
			img := tt.Image()
			n := 0
			for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
				for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
					if fail(img.RGBAAt(x, y), target) <= 2 {
						n++
					}
				}
			}
			return n
		}
		before := pixelCount()
		tt.ClickAt(ui.Point{X: 100, Y: 36})
		tt.Frame()
		if after := pixelCount(); before != 0 || after < 20 {
			t.Errorf("%s: focus outline pixels before=%d after=%d, want visible Sage only when focused", tc.name, before, after)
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
