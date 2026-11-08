package app

import (
	"strings"
	"testing"
)

// The quit alert decides how a quit ends the sessions. The rules the dialog
// answers with are here, away from the dialog itself, so the choice is tested:
// a stray Return used to press Cancel and look like a quit that did nothing.
func TestQuitAlertChoice(t *testing.T) {
	cases := []struct {
		name      string
		keep      bool // whether a daemon holds the sessions
		button    int  // the answer, cancel as the last index
		wantKeep  bool
		wantQuits bool
	}{
		// With a daemon: button 0 ends everything, button 1 keeps the sessions,
		// and the last cancels.
		{"keep, end everything", true, 0, false, true},
		{"keep, keep sessions", true, 1, true, true},
		{"keep, cancel", true, 2, false, false},
		{"no daemon, end everything", false, 0, false, true},
		{"no daemon, cancel", false, 1, false, false},
		{"dismissed", true, -1, false, false},
	}
	for _, tc := range cases {
		keep, quits := quitAlertChoice(tc.keep, tc.button)
		if quits != tc.wantQuits {
			t.Errorf("%s: quits = %v, want %v", tc.name, quits, tc.wantQuits)
		}
		if quits && keep != tc.wantKeep {
			t.Errorf("%s: keep = %v, want %v", tc.name, keep, tc.wantKeep)
		}
	}
}

// The alert's buttons and their default follow the same rule: the first button
// is what Return presses, and only a cancel answers "do not quit".
func TestQuitAlertButtons(t *testing.T) {
	for _, keep := range []bool{true, false} {
		buttons, cancel := quitAlertButtons(keep)
		if cancel != len(buttons)-1 {
			t.Errorf("keep=%v: cancel = %d of %d buttons, want the last", keep, cancel, len(buttons))
		}
		if !strings.Contains(strings.ToLower(buttons[cancel]), "cancel") &&
			!strings.Contains(buttons[cancel], "取消") {
			t.Errorf("keep=%v: the last button %q is not a cancel", keep, buttons[cancel])
		}
		if len(buttons) != 2+map[bool]int{true: 1}[keep] {
			t.Errorf("keep=%v: %d buttons, want %d", keep, len(buttons), 2+map[bool]int{true: 1}[keep])
		}
	}
}
