package app

import "testing"

// TestOpenSettingsSetsTheFlag keeps the one entry point honest in the headless
// case: no window yet, so the flag is all there is to check.
func TestOpenSettingsSetsTheFlag(t *testing.T) {
	state := New()
	state.openSettings()
	if !state.settingsOpen {
		t.Fatal("openSettings left the window closed")
	}
	state.openAgentSettings()
	if !state.settingsOpen || state.settingsPage != settingsPageIndex("agents") {
		t.Fatalf("agent settings: open=%v page=%d", state.settingsOpen, state.settingsPage)
	}
}
