package app

import "testing"

// TestAgentSettingsFromRemoteValues proves the Agent page and launcher read the
// same scoped settings tree, including the pairs-encoded agents array.
func TestAgentSettingsFromRemoteValues(t *testing.T) {
	values := map[string]any{
		"agents": []any{
			"claudeCode", map[string]any{
				"isEnabled":      true,
				"executablePath": "/srv/bin/claude",
				"extraArguments": []any{"--model", "opus"},
			},
		},
	}
	if !agentEnabledIn(values, "claudeCode") {
		t.Fatal("claudeCode should be enabled")
	}
	if agentEnabledIn(values, "codex") {
		t.Fatal("codex should stay off")
	}
	settings := agentSettingsFrom(values, "claudeCode")
	if settings.ExecutablePath != "/srv/bin/claude" {
		t.Errorf("executable = %q", settings.ExecutablePath)
	}
	if len(settings.ExtraArguments) != 2 || settings.ExtraArguments[0] != "--model" {
		t.Errorf("extra arguments = %q", settings.ExtraArguments)
	}
}

// TestNestedSettingsPatchKeepsLeafValue proves a remote patch replaces only the
// named path instead of sending the whole tree.
func TestNestedSettingsPatchKeepsLeafValue(t *testing.T) {
	patch := nestedSettingsPatch([]string{"customAgents"}, []any{"kept"})
	list, ok := patch["customAgents"].([]any)
	if !ok || len(list) != 1 || list[0] != "kept" {
		t.Fatalf("patch = %#v", patch)
	}
}
