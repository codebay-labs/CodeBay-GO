package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/indexdb"
)

// A background rescan stays off remote hosts the user is not on: only the
// project being opened, or an already-live backend, may cold-boot a server.
func TestMayScanRemoteKeepsBackgroundRescanOffIdleHosts(t *testing.T) {
	cases := []struct {
		name      string
		projectID string
		activeID  string
		connected bool
		want      bool
	}{
		{"opening it", "keban", "keban", false, true},
		{"already live", "keban", "ecrobot", true, true},
		{"background idle host", "keban", "ecrobot", false, false},
		{"no active project", "keban", "", false, false},
	}
	for _, tc := range cases {
		if got := mayScanRemote(tc.projectID, tc.activeID, tc.connected); got != tc.want {
			t.Fatalf("%s: mayScanRemote = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The rail's refresh button rescans the active project and replaces the list:
// the seeded sessions give way to the (empty) stores under the test home, and
// the busy flag the button wears clears when the scan lands.
func TestRailRefreshRescansTheActiveProject(t *testing.T) {
	state := homeTestApp(t)
	store, err := indexdb.Open(filepath.Join(t.TempDir(), "session-index.db"))
	if err != nil {
		t.Fatal(err)
	}
	state.index = store
	tt := ui.NewTester(state.View, 1280, 820)
	tt.Frame()
	if err := tt.Click("刷新会话"); err != nil {
		t.Fatalf("rail header must offer a manual refresh: %v", err)
	}
	waitFor(t, func() bool { return len(state.sessions["p1"]) == 0 && !state.loading["p1"] },
		"manual refresh did not replace the session list with the scanned one")
}
