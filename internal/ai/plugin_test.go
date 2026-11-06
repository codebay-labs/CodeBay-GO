package ai

import (
	"strings"
	"testing"
)

// TestPluginEvidenceLines keeps the facts the model is given honest: an absent
// command says so, and no candidates says none rather than nothing.
func TestPluginEvidenceLines(t *testing.T) {
	lines := strings.Join(PluginEvidence{Command: "aider"}.Lines(), "\n")
	if !strings.Contains(lines, "NOT INSTALLED") {
		t.Fatalf("missing install state: %s", lines)
	}
	if !strings.Contains(lines, "none found") {
		t.Fatalf("missing candidate state: %s", lines)
	}

	full := PluginEvidence{
		Command: "aider", Path: "/usr/local/bin/aider",
		Help:              "--resume SESSION",
		SessionCandidates: []string{"~/.aider/sessions"},
	}
	message := PluginAuthorMessageWithEvidence("aider", "en", Context{}, full)
	for _, want := range []string{"/usr/local/bin/aider", "~/.aider/sessions", "--resume SESSION", "The plugin to write:"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message lacks %q:\n%s", want, message)
		}
	}
}
