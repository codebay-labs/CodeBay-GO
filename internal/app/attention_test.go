package app

import (
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

func TestTabAdoptsTitleActivity(t *testing.T) {
	threshold := 8 * time.Second
	tab := &Tab{AgentKind: "claudeCode"}

	tab.adopt("Claude Code needs permission")
	if tab.Activity() != attention.ActivityWaiting {
		t.Fatalf("activity = %q, want waiting", tab.Activity())
	}
	tab.observe(0, threshold)
	if !tab.NeedsAttention() {
		t.Fatal("a blocked agent must ask for attention")
	}

	tab.adopt("Claude Code working")
	tab.observe(0, threshold)
	if tab.NeedsAttention() {
		t.Fatal("working clears the attention mark")
	}

	tab.adopt("plain shell title")
	tab.observe(0, threshold)
	if tab.NeedsAttention() {
		t.Fatal("a shell title is not attention")
	}
}
