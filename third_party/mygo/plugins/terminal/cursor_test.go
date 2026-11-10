package terminal

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// render draws frames of term as a window does, counting the builds, and
// clicks the grid so the view has the keyboard focus.
func renderTerminal(t *testing.T, term *Terminal) (*ui.Tester, *int) {
	t.Helper()
	builds := 0
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		View(c, term).Fill()
	}, 300, 120)
	tt.ClickAt(100, 50)
	tt.Frame()
	return tt, &builds
}

// TestFocusedCursorBlinkBuildsFrames checks the frame the cursor's blink asks
// for: while the view has the keyboard focus the terminal builds a frame every
// period, and a terminal that does not blink, or one without the focus, asks
// for none.
func TestFocusedCursorBlinkBuildsFrames(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cursor  CursorStyle
		noBlink bool
		frames  int
	}{
		{"block", CursorBlock, false, 1},
		{"bar", CursorBar, false, 1},
		{"steady", CursorBlock, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			term, err := New(Options{Conn: newPipe(), Cursor: tc.cursor, NoBlink: tc.noBlink})
			if err != nil {
				t.Skipf("terminal: %v", err)
			}
			defer term.Close()
			term.Feed([]byte("hello"))

			tt, builds := renderTerminal(t, term)
			before := *builds
			tt.Advance(blinkPeriod)
			if got := *builds - before; got != tc.frames {
				t.Errorf("the blink asked for %d frames, want %d", got, tc.frames)
			}
			v := term.testView()
			if v == nil {
				t.Fatal("no view")
			}
			if v.cursor.Blinking != !tc.noBlink || v.cursor.Style != vtCursor(tc.cursor) {
				t.Errorf("cursor style %d blinking %v, want %d %v",
					v.cursor.Style, v.cursor.Blinking, vtCursor(tc.cursor), !tc.noBlink)
			}
		})
	}
}

// TestSetCursorChangesTheOpenTerminal checks the setter the settings page
// needs: a cursor changed after the terminal was made takes the new shape and
// blink at once, and the blink frames follow it.
func TestSetCursorChangesTheOpenTerminal(t *testing.T) {
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Skipf("terminal: %v", err)
	}
	defer term.Close()
	term.Feed([]byte("hello"))

	tt, builds := renderTerminal(t, term)
	if v := term.testView(); v == nil || !v.cursor.Blinking || v.cursor.Style != vtCursor(CursorBlock) {
		t.Fatalf("the default cursor is not the blinking block the options asked for: %+v", v.cursor)
	}

	term.SetCursor(CursorBar, true)
	tt.Frame()
	if v := term.testView(); v.cursor.Style != vtCursor(CursorBar) || !v.cursor.Blinking {
		t.Errorf("after SetCursor(bar, true): style %d blinking %v", v.cursor.Style, v.cursor.Blinking)
	}
	before := *builds
	tt.Advance(blinkPeriod)
	if *builds == before {
		t.Error("the blinking bar asked for no blink frame")
	}

	term.SetCursor(CursorUnderline, false)
	tt.Frame()
	if v := term.testView(); v.cursor.Style != vtCursor(CursorUnderline) || v.cursor.Blinking {
		t.Errorf("after SetCursor(underline, false): style %d blinking %v", v.cursor.Style, v.cursor.Blinking)
	}
	// The frame the blinking cursor had asked for already is answered; from
	// the steady cursor on, the terminal asks for none.
	tt.Advance(blinkPeriod)
	tt.Frame()
	before = *builds
	tt.Advance(2 * blinkPeriod)
	if *builds != before {
		t.Errorf("the steady cursor asked for %d blink frames", *builds-before)
	}
}
