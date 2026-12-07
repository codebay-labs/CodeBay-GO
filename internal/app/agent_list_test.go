package app

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

// A long transcript must build only the rows in view, and a fresh one must
// sit at its tail; appended entries keep following while pinned there.
func TestAgentTranscriptVirtualizesLongSessions(t *testing.T) {
	a := &App{palette: Light()}
	tab := &Tab{ID: "t", agentStatus: acpservice.StatusReady}
	for i := 0; i < 1200; i++ {
		kind := acp.EntryUser
		if i%2 == 1 {
			kind = acp.EntryAgent
		}
		tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: kind, Text: fmt.Sprintf("message %d with some body text to give the row a height", i)})
	}
	tt := ui.NewTester(func(c *ui.Context) { a.agentTranscript(c, tab) }, 900, 700)
	tt.Frame()
	tt.Frame()
	first, last := tab.agentList.Visible()
	t.Logf("rows %d..%d of %d built", first, last, len(tab.agentEntries))
	if last-first > 60 {
		t.Fatalf("built %d rows of 1200", last-first)
	}
	if !tab.agentList.AtEnd() {
		t.Fatal("a fresh transcript should sit at its end")
	}
	for i := 0; i < 5; i++ {
		tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: acp.EntryAgent, Text: fmt.Sprintf("late %d", i)})
	}
	tt.Frame()
	if !tab.agentList.AtEnd() {
		t.Fatal("appended entries should keep the tail in view")
	}
}
