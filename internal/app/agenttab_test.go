package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestAgentEventsFoldIntoTheTab(t *testing.T) {
	a := &App{runs: NewSessions(func(f func()) { f() }, func() terminal.Options { return terminal.Options{} })}
	tab := a.runs.OpenAgent("p1", "/tmp", "deepSeek", "DeepSeek", "demo")
	a.activeTab = tab.ID

	emit := func(kind string, payload any) {
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		a.applyAgentEvent(protocol.Event{Type: kind, Payload: body})
	}

	emit(protocol.EventAgentEntry, acpservice.EntryEvent{
		ID: tab.ID, Index: 0, Entry: acp.Entry{Kind: acp.EntryAgent, Text: "Hel"},
	})
	emit(protocol.EventAgentAppend, acpservice.AppendEvent{ID: tab.ID, Index: 0, Text: "lo"})
	if got := tab.agentEntries[0].Text; got != "Hello" {
		t.Fatalf("text %q", got)
	}

	emit(protocol.EventAgentStatus, acpservice.StatusEvent{
		ID: tab.ID, Status: acpservice.StatusNeedsInput, Title: "Fix login", SessionID: "s1",
	})
	if tab.agentStatus != acpservice.StatusNeedsInput || tab.Title != "Fix login" || tab.agentSession != "s1" {
		t.Fatalf("tab after status: %+v", tab)
	}
	if !tab.NeedsAttention() {
		t.Fatal("a waiting agent must draw attention")
	}

	emit(protocol.EventAgentRequest, acpservice.RequestEvent{
		ID: tab.ID, RequestID: 7,
		Request: acp.PermissionRequest{ToolCall: acp.ToolCall{Title: "Run tests", Kind: "execute"}},
	})
	if tab.agentRequest == nil || tab.agentRequest.ID != 7 {
		t.Fatalf("request %+v", tab.agentRequest)
	}

	emit(protocol.EventAgentExit, acpservice.ExitEvent{ID: tab.ID, Code: 0})
	if tab.agentRequest != nil {
		t.Fatal("an exited session keeps no approval request")
	}
}
