package daemon

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

// A zero scrollback is not "no scrollback" in this dependency: NewScrollback
// replaces it with a 10000 line default. The grid is a checkpoint buffer, so the
// cap has to be stated outright or one attached session costs hundreds of MB.
func TestGridScrollbackIsBoundedNotDefaulted(t *testing.T) {
	if gridScrollbackLines <= 0 || gridScrollbackLines >= 10000 {
		t.Fatalf("gridScrollbackLines = %d, want a small positive cap", gridScrollbackLines)
	}

	// The trap itself, pinned: zero means the dependency's own default, not none.
	grid := vt.NewSafeEmulator(80, 24)
	grid.SetScrollbackSize(0)
	for i := 0; i < 4000; i++ {
		if _, err := grid.Write([]byte(strings.Repeat("x", 60) + "\r\n")); err != nil {
			t.Fatal(err)
		}
	}
	if lines := grid.Scrollback().Len(); lines == 0 {
		t.Fatal("a zero scrollback kept nothing, so the trap this guards against is gone")
	}
}

// The cap the daemon uses has to be enough for a reattach to rebuild a screen.
func TestGridScrollbackCapCoversAScreenful(t *testing.T) {
	if gridScrollbackLines < 24 {
		t.Fatalf("gridScrollbackLines = %d, less than one screen", gridScrollbackLines)
	}
}
