package app

import (
	"testing"

	s "github.com/egoist/mygo/style"
)

// minReadableGap is how far a pointer fill must be from what it sits on to be
// seen at all. Anything under this reads as no hover.
const minReadableGap = 10

// TestHoverReadsOnTheDesk keeps the regression that made every hover
// invisible: the fills were derived from the card's ground while the rail and
// the window paint the desk, one level off — a fill that close to what is
// under it reads as no hover at all. It also guards the opposite mistake, a
// fill that jumps all the way to black or white.
func TestHoverReadsOnTheDesk(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		state := &App{appearance: appearance, settingsValues: map[string]any{}}
		state.palette = PaletteFor(appearance, false).onGround(state.terminalGround())
		desk := state.windowGround()
		base := luminance(desk)
		p := state.palette
		for name, fill := range map[string]s.Color{"hover": p.Hover, "selection": p.Selection} {
			got := luminance(fill)
			gap := absF(got - base)
			if gap < minReadableGap {
				t.Errorf("%s: %s is %.0f off the desk, want at least %d", appearance, name, gap, minReadableGap)
			}
			// The other way to get a fill wrong: a jump all the way to black
			// or white, which reads as a hole rather than a highlight.
			if got < 25 || got > 240 {
				t.Errorf("%s: %s lands at %.0f, too extreme to be a fill", appearance, name, got)
			}
		}
		if p.SidebarHoverFill.A < 20 || p.SidebarPressedFill.A < 20 {
			t.Errorf("%s: the rail's fills are too faint: %v / %v", appearance, p.SidebarHoverFill, p.SidebarPressedFill)
		}
	}
}
