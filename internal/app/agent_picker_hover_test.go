package app

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/launch"
)

// TestAgentPickerHoverClearsThePopoverFill: the picker draws on mygo's popover
// panel, which the theme fills with the canvas. Its hover is derived from that
// fill, so it must stand off it for every terminal theme: derived from a light
// page ground instead, a light theme leaves the hover one level away, which
// reads as no hover at all.
func TestAgentPickerHoverClearsThePopoverFill(t *testing.T) {
	for _, id := range terminalPaletteOrder {
		pal := terminalPalettes[id]
		for _, preference := range []string{"light", "dark"} {
			base := PaletteFor(preference, pal.dark)
			state := &App{palette: base.onGround(hex(pal.background))}
			hover, panel := state.popoverPalette().Hover, base.Canvas
			step := levels(color.RGBA{R: hover.R, G: hover.G, B: hover.B, A: hover.A},
				color.RGBA{R: panel.R, G: panel.G, B: panel.B, A: panel.A})
			if step < 6 {
				t.Errorf("%s on the %s palette: hover %v on panel %v, only %d levels", id, preference, hover, panel, step)
			}
		}
	}
}

// TestAgentPickerRowHoverPaints: moving the pointer onto an agent repaints its
// row by a step a reader can see, on the light and the dark window alike.
func TestAgentPickerRowHoverPaints(t *testing.T) {
	settingsTestHome(t)
	state := New()
	state.reload()
	state.enableAgents([]string{string(launch.Claude), string(launch.Codex)})

	for _, appearance := range []string{"light", "dark"} {
		state.appearance = appearance
		state.palette = PaletteFor(appearance, false).onGround(state.terminalGround())
		state.cascaderOpen = true

		tt := ui.NewTester(state.View, 1280, 820)
		tt.Frame()
		row, ok := tt.Find("Codex")
		if !ok {
			t.Fatalf("%s: no Codex row; texts = %v", appearance, tt.Texts())
		}
		before := copyPixels(tt.Image())
		tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
		tt.Frame()
		after := tt.Image()

		// The row's own fill, either side of its words, within the row's height.
		step := 0
		for y := max(int(row.Y)-4, 0); y <= min(int(row.Y+row.H)+4, before.Rect.Max.Y-1); y++ {
			for x := max(int(row.X)-40, 0); x <= min(int(row.X+row.W)+60, before.Rect.Max.X-1); x++ {
				step = max(step, levels(before.RGBAAt(x, y), after.RGBAAt(x, y)))
				if step >= 8 {
					break
				}
			}
			if step >= 8 {
				break
			}
		}
		if step < 8 {
			t.Fatalf("%s: hovering the row moved it by %d levels, want a visible step", appearance, step)
		}
		state.cascaderOpen = false
	}
}

// levels is how far apart two colours are, in the channel that differs most.
func levels(a, b color.RGBA) int {
	step := 0
	for _, diff := range []int{int(a.R) - int(b.R), int(a.G) - int(b.G), int(a.B) - int(b.B)} {
		if diff < 0 {
			diff = -diff
		}
		step = max(step, diff)
	}
	return step
}

func copyPixels(img *image.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Rect)
	copy(out.Pix, img.Pix)
	return out
}
