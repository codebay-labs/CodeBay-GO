package terminal

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Two windows show one terminal at once -- the main window and a floating
// panel, say. Each keeps its own view, and one drawing does not reset the
// other's size, which is what a single shared view would do.
func TestTwoViewsKeepTheirOwnSize(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), Theme: LightTheme()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	wide := ui.NewTester(func(c *ui.Context) { View(c, term).Fill() }, 800, 600)
	narow := ui.NewTester(func(c *ui.Context) { View(c, term).Fill() }, 320, 200)
	wide.Frame()
	narow.Frame()
	wide.Frame()

	views := term.viewsOf()
	if len(views) != 2 {
		t.Fatalf("views = %d, want one per window", len(views))
	}
	sizes := map[[2]int]bool{}
	for _, v := range views {
		sizes[[2]int{v.cols, v.rows}] = true
	}
	if len(sizes) != 2 {
		t.Fatalf("both views kept one size %v, want one each", sizes)
	}
}

// The screen is as wide as the widest window showing it: a narrow panel must
// not squeeze the grid the main window shows, or a program would lay its
// output out for the narrow grid in both.
func TestGridFollowsTheWidestView(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe(), Theme: LightTheme()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	wide := ui.NewTester(func(c *ui.Context) { View(c, term).Fill() }, 1200, 700)
	wide.Frame()
	wideCols, _ := term.Size()

	narow := ui.NewTester(func(c *ui.Context) { View(c, term).Fill() }, 300, 200)
	narow.Frame()
	if cols, _ := term.Size(); cols != wideCols {
		t.Fatalf("the narrow view squeezed the grid: %d cols, want %d", cols, wideCols)
	}

	// Closing the wide window lets the narrow one have its size back.
	wide.SetSize(300, 200)
	wide.Frame()
	narow.Frame()
	if cols, _ := term.Size(); cols >= wideCols {
		t.Fatalf("grid stayed wide: %d cols, want it to follow the remaining view", cols)
	}
}

// A screen change asks every window for a frame: one view repainting would
// leave the other showing the screen as it was.
func TestRedrawReachesEveryView(t *testing.T) {
	loadLib(t)
	p := newPipe()
	term, err := New(Options{Conn: p, Theme: LightTheme()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	var main, panel int
	mainTester := ui.NewTester(func(c *ui.Context) {
		main++
		View(c, term).Fill()
	}, 800, 600)
	panelTester := ui.NewTester(func(c *ui.Context) {
		panel++
		View(c, term).Fill()
	}, 800, 600)
	mainTester.Frame()
	panelTester.Frame()

	mainBefore, panelBefore := main, panel
	term.Feed([]byte("output that must reach both windows\r\n"))
	mainTester.Frame()
	panelTester.Frame()
	if main <= mainBefore || panel <= panelBefore {
		t.Fatalf("a screen change reached main=%d panel=%d frames", main-mainBefore, panel-panelBefore)
	}
}
