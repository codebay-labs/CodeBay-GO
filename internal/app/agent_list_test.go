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

// TestAgentUserCardWrapsLongUnbrokenText pins the outgoing card to the column
// width: a pasted URL has no spaces, and its min-content width must not push
// the card past the transcript, at wide and narrow windows alike.
func TestAgentUserCardWrapsLongUnbrokenText(t *testing.T) {
	a := &App{palette: Light()}
	tab := &Tab{ID: "t", agentStatus: acpservice.StatusReady}
	text := "https://example.com/assistant/customer-groups/buyers?_start_time=1794672000&consult_end_time=1797263999&sub_nick_list=sundayinsumme5%3Adengrui&deal_status=0&page_num=1&page_size=20 看看日志到底是哪儿有问题"
	tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: acp.EntryUser, Text: text})
	tt := ui.NewTester(func(c *ui.Context) { a.agentTranscript(c, tab) }, 900, 700)
	tt.Frame()
	tt.Frame()
	r, ok := tt.Find(text)
	if !ok {
		t.Fatalf("user entry not rendered; texts = %v", tt.Texts())
	}
	// The card caps at 580 including its 12 padding + 1 border per side.
	if r.W > 554 || r.H < 30 {
		t.Fatalf("long URL text box = %v, want wrapped within 554 DIPs", r)
	}
	tt.SetSize(560, 700)
	tt.Frame()
	tt.Frame()
	r, ok = tt.Find(text)
	if !ok || r.X < 0 || r.X+r.W > 560 {
		t.Fatalf("narrow window text box = %v (ok=%v), want inside the window", r, ok)
	}
}
