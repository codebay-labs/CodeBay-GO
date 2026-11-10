package app

import (
	"testing"

	"github.com/egoist/mygo"
)

// fakeWindow records the close handler closeToHide installs, so the rule is
// tested without a native window.
type fakeWindow struct {
	handler func(e *mygo.CloseEvent)
}

func (f *fakeWindow) OnClose(fn func(e *mygo.CloseEvent)) (off func()) {
	f.handler = fn
	return func() {}
}

// A close while the app runs only puts the window away, but the same close
// during a quit has to go through: mygo cancels the whole quit when a window
// vetoes it, and a panel that always vetoed left CodeBay running in the Dock
// with its main window already closed -- only Force Quit ended it.
func TestCloseToHideLetsAQuitThrough(t *testing.T) {
	// platform.quitting is the package global the handlers read.
	old := platform.quitting
	defer func() { platform.quitting = old }()

	hidden := 0
	win := &fakeWindow{}
	closeToHide(win, func() { hidden++ })
	if win.handler == nil {
		t.Fatal("closeToHide installed no close handler")
	}

	// The user closes the window: it is put away, not closed.
	platform.quitting = false
	user := &mygo.CloseEvent{}
	win.handler(user)
	if !user.DefaultPrevented() {
		t.Error("a close while running was not prevented")
	}
	if hidden != 1 {
		t.Errorf("hidden = %d, want 1", hidden)
	}

	// The quit closes it: the close goes through, and the window is not asked
	// to hide -- quitting tears it down.
	platform.quitting = true
	quit := &mygo.CloseEvent{}
	win.handler(quit)
	if quit.DefaultPrevented() {
		t.Error("a close during a quit was prevented, which cancels the quit")
	}
	if hidden != 1 {
		t.Errorf("hidden = %d after the quit, want 1", hidden)
	}
}
