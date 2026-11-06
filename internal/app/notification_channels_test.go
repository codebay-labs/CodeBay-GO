package app

import "testing"

// TestNotificationChannels keeps the two delivery switches honest: absent means
// on (the settings.json default), and an explicit false turns the channel off.
func TestNotificationChannels(t *testing.T) {
	state := &App{settingsValues: map[string]any{}}
	sound, system := state.notificationChannels()
	if !sound || !system {
		t.Fatalf("defaults = (%v, %v), want both on", sound, system)
	}
	state.settingsValues = map[string]any{"notifications": map[string]any{
		"playsSound":             false,
		"usesNotificationCenter": false,
	}}
	sound, system = state.notificationChannels()
	if sound || system {
		t.Fatalf("explicit off = (%v, %v), want both off", sound, system)
	}
}
