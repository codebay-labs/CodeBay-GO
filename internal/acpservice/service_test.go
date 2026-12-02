package acpservice

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestMain(m *testing.M) {
	if os.Getenv("CODEBAY_FAKE_ACP") == "1" {
		fakeAgent()
		return
	}
	os.Exit(m.Run())
}

func fakeAgent() {
	in := json.NewDecoder(bufio.NewReader(os.Stdin))
	out := json.NewEncoder(os.Stdout)
	send := func(v any) { _ = out.Encode(v) }
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := in.Decode(&msg); err != nil {
			return
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
				"result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}})
		case "session/new":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "s1"}})
		case "session/prompt":
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{"sessionId": "s1", "update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "working"},
				}}})
			send(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "session/request_permission",
				"params": map[string]any{"sessionId": "s1",
					"toolCall": map[string]any{"toolCallId": "t1", "title": "Run tests", "kind": "execute"},
					"options":  []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}}}})
			var answer struct {
				Result struct {
					Outcome struct {
						Outcome  string `json:"outcome"`
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				} `json:"result"`
			}
			if err := in.Decode(&answer); err != nil {
				return
			}
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{"sessionId": "s1", "update": map[string]any{
					"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Run tests",
					"kind": "execute", "status": "completed",
				}}})
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}

type emitted struct {
	kind    string
	payload any
}

func waitFor(t *testing.T, events <-chan emitted, kind string, match func(any) bool) any {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.kind == kind && match(ev.payload) {
				return ev.payload
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", kind)
		}
	}
}

func TestSessionRunsTurnAndApproves(t *testing.T) {
	events := make(chan emitted, 256)
	service := New(func(kind string, payload any) {
		select {
		case events <- emitted{kind: kind, payload: payload}:
		default:
		}
	})
	defer service.CloseAll()

	params, _ := json.Marshal(map[string]any{
		"id": "tab-1", "agent": "deepSeek", "cwd": os.TempDir(),
		"argv": []string{os.Args[0]}, "env": append(os.Environ(), "CODEBAY_FAKE_ACP=1"),
		"prompt": "run the tests",
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})

	// The prompt is sent by Start, so the first entries must arrive.
	user := waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryUser
	}).(EntryEvent)
	if user.Entry.Text != "run the tests" {
		t.Fatalf("user entry %+v", user.Entry)
	}
	// The first assistant chunk must arrive as a whole entry: an append for an
	// entry the client has never seen would be dropped by every client.
	reply := waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryAgent
	}).(EntryEvent)
	if reply.Entry.Text != "working" {
		t.Fatalf("agent entry %+v", reply.Entry)
	}
	request := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)
	if request.Request.ToolCall.Title != "Run tests" {
		t.Fatalf("request %+v", request.Request)
	}
	if _, err := service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-1", "request_id": request.RequestID, "option_id": "allow",
	})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryTool && e.Entry.Tool != nil && e.Entry.Tool.Status == "completed"
	})
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
