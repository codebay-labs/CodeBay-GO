package app

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

func TestTabAdoptsTitleActivity(t *testing.T) {
	tab := &Tab{AgentKind: "claudeCode"}

	tab.adopt("Claude Code needs permission")
	if tab.Activity() != attention.ActivityWaiting {
		t.Fatalf("activity = %q, want waiting", tab.Activity())
	}
	if !tab.NeedsAttention() {
		t.Fatal("a blocked agent must ask for attention")
	}

	tab.adopt("Claude Code working")
	if tab.NeedsAttention() {
		t.Fatal("working clears the attention mark")
	}

	tab.adopt("plain shell title")
	if tab.NeedsAttention() {
		t.Fatal("a shell title is not attention")
	}
}
