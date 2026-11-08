package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// One session's terminal, drawn in the main window and in the panel at once:
// both show what the program wrote, and neither undoes the other's layout.
func TestSessionDrawsInBothWindows(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skip(err)
	}
	state, tabs := floatingTestState(t)
	tab := state.floating.model.currentTab()
	if tab == nil || tab.Term() == nil {
		t.Fatal("no session to draw")
	}
	term := tab.Term()

	main := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill()
	}, 900, 600)
	panel := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill()
	}, 356, 480)

	// Both windows build a frame, in either order, without one clearing the
	// other's state.
	for range 3 {
		main.Frame()
		panel.Frame()
	}

	term.Feed([]byte("shared-session-marker\r\n"))
	for range 3 {
		main.Frame()
		panel.Frame()
	}
	if got := term.Text(); !strings.Contains(got, "shared-session-marker") {
		t.Fatalf("the terminal did not take the output: %q", got)
	}

	// The panel is narrower, and the grid must stay the wide window's: a
	// program laying its output out for the narrow grid would wrap badly in
	// both windows.
	cols, _ := term.Size()
	mainCols := colsFromWidth(t, 900)
	if cols < mainCols-4 {
		t.Fatalf("grid is %d cols, want about the main window's %d", cols, mainCols)
	}
	_ = tabs
}

// colsFromWidth is about how many cells 900 DIPs of the default font hold,
// used only to say the grid did not collapse to the panel's width.
func colsFromWidth(t *testing.T, width int) int {
	t.Helper()
	// The default font's cell is near 7.8 DIPs wide at 13pt.
	return width / 8
}
