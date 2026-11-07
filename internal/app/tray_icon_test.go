package app

import "testing"

// TestTrayAgentIconRenders proves the tray can draw an agent's mark into the
// 16pt box a menu item shows, which the menu needs before it opens.
func TestTrayAgentIconRenders(t *testing.T) {
	for _, kind := range []string{"claudeCode", "codex", "openCode", "deepSeek", "omp", "pi"} {
		if icon := trayAgentIcon(kind); icon == nil {
			t.Fatalf("no tray icon for %s", kind)
		}
	}
	if trayAgentIcon("") != nil {
		t.Fatal("an empty kind should have no icon")
	}
}
