package app

import "testing"

func TestAttentionNotificationFiresOncePerBlock(t *testing.T) {
	tab := &Tab{AgentKind: "claudeCode"}
	tab.adopt("Claude Code needs permission")
	if !tab.NeedsAttention() || tab.AttentionNotified() {
		t.Fatal("a blocked agent must need attention and be unannounced")
	}
	tab.MarkAttentionNotified()
	if !tab.AttentionNotified() {
		t.Fatal("marking must stick")
	}
	tab.adopt("Claude Code working")
	if tab.AttentionNotified() {
		t.Fatal("leaving the block re-arms the announcement")
	}
	tab.adopt("Claude Code needs permission")
	if tab.AttentionNotified() {
		t.Fatal("a new block is a new announcement")
	}
}
