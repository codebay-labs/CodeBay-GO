package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("CODEBAY_FAKE_ACP") == "1" {
		fakeAgent()
		return
	}
	os.Exit(m.Run())
}

// fakeAgent is the agent side of the protocol, scripted to prove the client
// reads updates, asks for permission and finishes a turn.
func fakeAgent() {
	in := json.NewDecoder(bufio.NewReader(os.Stdin))
	out := json.NewEncoder(os.Stdout)
	send := func(v any) { _ = out.Encode(v) }
	for {
		var msg message
		if err := in.Decode(&msg); err != nil {
			return
		}
		switch msg.Method {
		case "initialize":
			send(map[string]any{
				"jsonrpc": "2.0", "id": msg.ID,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "fake"},
					"agentCapabilities": map[string]any{
						"loadSession":        true,
						"promptCapabilities": map[string]any{"image": false},
					},
				},
			})
		case "session/new":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": "s1"}})
		case "session/prompt":
			send(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{"sessionId": "s1", "update": map[string]any{
					"sessionUpdate": "agent_message_chunk",
					"content":       map[string]any{"type": "text", "text": "Hello"},
				}},
			})
			send(map[string]any{
				"jsonrpc": "2.0", "id": 100, "method": "session/request_permission",
				"params": map[string]any{
					"sessionId": "s1",
					"toolCall":  map[string]any{"toolCallId": "t1", "title": "Run rm", "kind": "execute", "rawInput": map[string]any{"command": "rm -rf /tmp/x"}},
					"options": []map[string]any{
						{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
						{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
					},
				},
			})
			var answer message
			if err := in.Decode(&answer); err != nil {
				return
			}
			send(map[string]any{
				"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{"sessionId": "s1", "update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCallId":    "t1",
					"title":         "Run rm",
					"kind":          "execute",
					"status":        "completed",
					"rawInput":      map[string]any{"command": "rm -rf /tmp/x"},
					"content": []map[string]any{
						{"type": "content", "content": map[string]any{"type": "text", "text": "done"}},
					},
				}},
			})
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}

func TestClientRunsATurnAndAnswersPermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var updates []Update
	var asked PermissionRequest
	client, err := Start(ctx, Config{
		Argv:     []string{os.Args[0]},
		Env:      append(os.Environ(), "CODEBAY_FAKE_ACP=1"),
		OnUpdate: func(u Update) { updates = append(updates, u) },
		OnPermission: func(p PermissionRequest) (string, bool) {
			asked = p
			return "allow", true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	init, err := client.Initialize(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	if !init.AgentCapabilities.LoadSession {
		t.Fatalf("capabilities %+v", init.AgentCapabilities)
	}
	info, err := client.NewSession(ctx, os.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	session := info.SessionID
	if session != "s1" {
		t.Fatalf("session %q", session)
	}
	result, err := client.Prompt(ctx, session, []ContentBlock{{Type: "text", Text: "hi"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.StopReason != "end_turn" {
		t.Fatalf("stop reason %q", result.StopReason)
	}
	if asked.ToolCall.Title != "Run rm" {
		t.Fatalf("permission %+v", asked)
	}
	if len(updates) < 2 {
		t.Fatalf("updates %d", len(updates))
	}
	if updates[0].SessionUpdate != "agent_message_chunk" {
		t.Fatalf("first update %+v", updates[0])
	}
}

func TestTimelineFoldsChunksToolsAndPlan(t *testing.T) {
	timeline := NewTimeline()
	changes := timeline.Apply(Update{SessionUpdate: "agent_message_chunk",
		Content: json.RawMessage(`{"type":"text","text":"Hel"}`)})
	if len(changes) != 1 || changes[0].Append != "Hel" {
		t.Fatalf("changes %+v", changes)
	}
	timeline.Apply(Update{SessionUpdate: "agent_message_chunk",
		Content: json.RawMessage(`{"type":"text","text":"lo"}`)})
	if timeline.Entries[0].Text != "Hello" {
		t.Fatalf("text %q", timeline.Entries[0].Text)
	}
	timeline.Apply(Update{SessionUpdate: "tool_call", ToolCallID: "t", Title: "Read", Kind: "read", Status: "running"})
	timeline.Apply(Update{SessionUpdate: "tool_call_update", ToolCallID: "t", Status: "completed",
		Content: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"ok"}}]`)})
	if len(timeline.Entries) != 2 || timeline.Entries[1].Tool == nil {
		t.Fatalf("entries %+v", timeline.Entries)
	}
	if timeline.Entries[1].Tool.Status != "completed" || timeline.Entries[1].Tool.Output != "ok" {
		t.Fatalf("tool %+v", timeline.Entries[1].Tool)
	}
	timeline.Apply(Update{SessionUpdate: "plan", Plan: []PlanItem{{Content: "step", Status: "pending"}}})
	if len(timeline.Entries) != 3 || timeline.Entries[2].Kind != EntryPlan {
		t.Fatalf("plan %+v", timeline.Entries)
	}
}

func TestCloseTurnStampsFooter(t *testing.T) {
	timeline := NewTimeline()
	timeline.PushUserMessage("first", nil, nil)
	timeline.Apply(Update{SessionUpdate: "agent_message_chunk",
		Content: json.RawMessage(`{"type":"text","text":"one"}`)})
	timeline.PushUserMessage("second", nil, nil)
	timeline.Apply(Update{SessionUpdate: "agent_message_chunk",
		Content: json.RawMessage(`{"type":"text","text":"two"}`)})
	timeline.Apply(Update{SessionUpdate: "plan", Plan: []PlanItem{{Content: "step", Status: "pending"}}})
	cost := &Cost{Amount: 0.01, Currency: "USD"}
	changes := timeline.CloseTurn(600, cost)
	if len(changes) != 2 || changes[0].Index != 4 || changes[1].Index != 3 {
		t.Fatalf("changes %+v", changes)
	}
	if timeline.Entries[4].EndedMs == 0 {
		t.Fatal("last entry has no end stamp")
	}
	answer := timeline.Entries[3]
	if answer.Tokens != 600 || answer.Cost != cost {
		t.Fatalf("answer %+v", answer)
	}
	// The previous turn's answer keeps its own stamps.
	if timeline.Entries[1].Tokens != 0 || timeline.Entries[1].EndedMs != 0 {
		t.Fatalf("previous answer %+v", timeline.Entries[1])
	}
	if NewTimeline().CloseTurn(1, nil) != nil {
		t.Fatal("empty timeline stamped")
	}
}

func TestUsageSince(t *testing.T) {
	now := &Usage{Used: 900, Size: 1000, Cost: &Cost{Amount: 0.5, Currency: "USD"}}
	if tokens, cost := now.Since(nil); tokens != 900 || cost == nil || cost.Amount != 0.5 {
		t.Fatalf("nil base: %d %+v", tokens, cost)
	}
	base := &Usage{Used: 400, Cost: &Cost{Amount: 0.25, Currency: "USD"}}
	if tokens, cost := now.Since(base); tokens != 500 || cost == nil || cost.Amount != 0.25 {
		t.Fatalf("delta: %d %+v", tokens, cost)
	}
	// Compaction shrinks the context: the turn counts no tokens, not a negative.
	shrunk := &Usage{Used: 100}
	if tokens, cost := shrunk.Since(base); tokens != 0 || cost != nil {
		t.Fatalf("shrunk: %d %+v", tokens, cost)
	}
	var none *Usage
	if tokens, cost := none.Since(base); tokens != 0 || cost != nil {
		t.Fatalf("nil usage: %d %+v", tokens, cost)
	}
}

func TestSessionParamsMetaSerialization(t *testing.T) {
	raw, err := json.Marshal(sessionParams{Cwd: "/tmp", McpServers: []map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, exists := m["_meta"]; exists {
		t.Fatalf("expected _meta omitted when empty, got %s", raw)
	}

	raw, err = json.Marshal(loadSessionParams{
		SessionID:  "s1",
		Cwd:        "/tmp",
		McpServers: []map[string]any{},
		Meta:       map[string]any{"claudeCode": map[string]any{"options": map[string]any{"settings": map[string]any{"env": map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:9999/bili/http://127.0.0.1:3425"}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	m = nil
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, exists := m["_meta"]; !exists {
		t.Fatalf("expected _meta present when set, got %s", raw)
	}
}

func TestAntigravitySessionMetaPreservesUserInstructions(t *testing.T) {
	prompt := map[string]any{"append": "original"}
	meta := map[string]any{"antigravity": map[string]any{"systemPrompt": prompt, "other": true}, "extension": 1}
	for range 2 {
		got := AntigravitySessionMeta(meta, "extra")
		vendor := got["antigravity"].(map[string]any)
		if got["extension"] != 1 || vendor["other"] != true || vendor["systemPrompt"].(map[string]any)["append"] != "original\n\nextra" || prompt["append"] != "original" {
			t.Fatal("lost metadata or mutated original")
		}
	}
}

func TestCleanProcessExitFailsPendingAndFutureCalls(t *testing.T) {
	pending := make(chan response, 1)
	client := &Client{closed: make(chan struct{}), pending: map[int64]chan response{1: pending}}
	client.closeWith(nil)
	result := <-pending
	if !errors.Is(result.err, io.EOF) {
		t.Fatalf("clean process exit reported pending RPC success: %v", result.err)
	}
	if err := client.Call(context.Background(), "initialize", nil, nil); !errors.Is(err, io.EOF) {
		t.Fatalf("closed process accepted a new RPC: %v", err)
	}
}
