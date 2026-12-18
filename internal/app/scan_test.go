package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/projects"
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
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		// Posted scan completions run on Frame in a Tester; keep the frame loop
		// moving while waiting on the real store.
		tt.Frame()
		if len(state.sessions["p1"]) == 0 && !state.loading["p1"] {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("manual refresh did not replace the session list with the scanned one")
}

func TestSessionsOfFiltersToEnabledAgentsAndScanSettings(t *testing.T) {
	a := New()
	a.projectList = []projects.Project{{ID: "p1", Name: "Local", Path: "/tmp/p1"}}
	a.activeProject = "p1"
	a.settingsValues = map[string]any{
		"agents": []any{
			string(launch.Claude), map[string]any{"isEnabled": true},
			string(launch.OpenCode), map[string]any{"isEnabled": false},
		},
	}
	a.sessions["p1"] = []agentsession.AgentSession{
		{ID: "s1", ProjectID: "p1", Agent: agentsession.ClaudeCode, Title: "Claude chat"},
		{ID: "s2", ProjectID: "p1", Agent: agentsession.OpenCode, Title: "Disabled OpenCode"},
		{ID: "s3", ProjectID: "p1", Agent: agentsession.DeepSeek, Title: "Unconfigured DeepSeek"},
	}

	got := a.sessionsOf("p1")
	if len(got) != 1 || got[0].ID != "s1" {
		t.Fatalf("sessionsOf filtered = %+v, want only s1 (enabled Claude)", got)
	}

	scan := scanAgentSettings(a.settingsValues)
	if scan[string(launch.Claude)].Enabled == nil || !*scan[string(launch.Claude)].Enabled {
		t.Fatalf("expected Claude enabled in scanAgentSettings: %+v", scan[string(launch.Claude)])
	}
	if scan[string(launch.DeepSeek)].Enabled == nil || *scan[string(launch.DeepSeek)].Enabled {
		t.Fatalf("expected unconfigured DeepSeek explicitly disabled in scanAgentSettings: %+v", scan[string(launch.DeepSeek)])
	}
}
