package app

import (
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// TestTabObserve pins the attention state machine the strip draws: a declared
// block raises at once, a finished turn needs a working phase and a silent
// stretch, and going back to work takes the notice down.
func TestTabObserve(t *testing.T) {
	threshold := 8 * time.Second
	tab := &Tab{AgentKind: "claudeCode"}

	tab.activity = attention.ActivityWaiting
	if signal := tab.observe(0, threshold); signal.Kind != attention.SignalNeedsAttention {
		t.Fatalf("a declared block raised %v", signal.Kind)
	}
	if !tab.NeedsAttention() {
		t.Fatal("the strip must show the block")
	}
	if signal := tab.observe(0, threshold); signal.Kind != attention.SignalNone {
		t.Fatalf("a second look raised %v again", signal.Kind)
	}

	tab.activity = attention.ActivityWorking
	tab.observe(0, threshold)
	if tab.NeedsAttention() {
		t.Fatal("working must take the notice down")
	}

	// A finished turn is: seen working, then quiet past the threshold.
	tab.activity = attention.ActivityUnknown
	if signal := tab.observe(threshold/2, threshold); signal.Kind != attention.SignalNone {
		t.Fatal("a short silence is not a finished turn")
	}
	if signal := tab.observe(threshold, threshold); signal.Kind != attention.SignalNeedsAttention {
		t.Fatal("a long silence after work must raise")
	}
	if !tab.NeedsAttention() {
		t.Fatal("the finished turn must stay shown")
	}
}

// TestTabAdoptReadsTitle keeps the ported title rules wired to the tab.
func TestTabAdoptReadsTitle(t *testing.T) {
	tab := &Tab{AgentKind: "claudeCode"}
	tab.adopt("Claude Code needs permission")
	if tab.Activity() != attention.ActivityWaiting {
		t.Fatalf("activity = %v, want waiting", tab.Activity())
	}
	if tab.lastTitleAt.IsZero() {
		t.Fatal("a title must reset the quiet clock")
	}
}
