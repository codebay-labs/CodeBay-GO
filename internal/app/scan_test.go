package app

import "testing"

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
