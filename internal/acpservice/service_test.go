package acpservice

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	if os.Getenv("CODEBAY_FAKE_SYSTEM") == "reject-launch" && len(os.Args) > 1 {
		if os.Args[1] == "--help" {
			_, _ = os.Stdout.WriteString("--append-system-prompt\n")
			return
		}
		if strings.HasPrefix(os.Args[1], "--append-system-prompt=") {
			_ = os.WriteFile(os.Getenv("CODEBAY_FAKE_SETUP_LOG")+".rejected", []byte("rejected"), 0600)
			return
		}
	}
	in := json.NewDecoder(bufio.NewReader(os.Stdin))
	out := json.NewEncoder(os.Stdout)
	send := func(v any) { _ = out.Encode(v) }
	for {
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := in.Decode(&msg); err != nil {
			return
		}
		if log := os.Getenv("CODEBAY_FAKE_SETUP_LOG"); log != "" && (msg.Method == "session/new" || msg.Method == "session/load" || msg.Method == "session/resume") {
			if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
				_ = json.NewEncoder(f).Encode(msg)
				_ = f.Close()
			}
			if os.Getenv("CODEBAY_FAKE_SYSTEM") == "reject" && strings.Contains(string(msg.Params), `"systemPrompt"`) {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "unsupported systemPrompt"}})
				continue
			}
		}
		switch msg.Method {
		case "initialize":
			caps := map[string]any{"loadSession": true}
			if os.Getenv("CODEBAY_FAKE_ACP_RESUME") == "1" {
				caps = map[string]any{"sessionCapabilities": map[string]any{"resume": map[string]any{}}}
			}
			if os.Getenv("CODEBAY_FAKE_AGY") == "1" {
				caps["_meta"] = map[string]any{"antigravity": map[string]any{"systemPrompt": map[string]any{"append": true}}}
			} else if os.Getenv("CODEBAY_FAKE_SYSTEM") != "" {
				session, _ := caps["sessionCapabilities"].(map[string]any)
				if session == nil {
					session = map[string]any{}
				}
				session["systemPrompt"] = map[string]any{}
				caps["sessionCapabilities"] = session
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
				"result": map[string]any{"protocolVersion": 1, "agentCapabilities": caps}})
		case "session/new":
			if reject := os.Getenv("CODEBAY_FAKE_ACP_REJECT_MCP_NAME"); reject != "" {
				var req struct {
					MCPServers []map[string]any `json:"mcpServers"`
				}
				_ = json.Unmarshal(msg.Params, &req)
				for _, srv := range req.MCPServers {
					if name, _ := srv["name"].(string); name == reject {
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
							"error": map[string]any{"code": -32603, "message": "mcp server " + reject + " failed to initialize"}})
						goto nextMsg
					}
				}
			}
			result := map[string]any{"sessionId": "s1"}
			if os.Getenv("CODEBAY_FAKE_ACP_MODES") == "1" {
				result["modes"] = map[string]any{
					"currentModeId":  "ask",
					"availableModes": []map[string]any{{"id": "ask", "name": "Ask"}, {"id": "auto", "name": "Auto"}},
				}
			}
			if cfg := fakeModelConfig(); cfg != nil {
				result["configOptions"] = cfg
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		case "session/load", "session/resume":
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if os.Getenv("CODEBAY_FAKE_ACP_LOAD_MISSING") == "1" {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
					"error": map[string]any{"code": -32602, "message": "session not found: " + p.SessionID}})
			} else if os.Getenv("CODEBAY_FAKE_ACP_LOAD_REFUSED") == "1" {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID,
					"error": map[string]any{"code": -32603, "message": "Could not restore model xiaoduo/glm-5.2-kingsoft"}})
			} else {
				if os.Getenv("CODEBAY_FAKE_ACP_REPLAY") == "1" {
					send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{"sessionId": p.SessionID, "update": map[string]any{
							"sessionUpdate": "user_message_chunk",
							"content":       map[string]any{"type": "text", "text": "hello history"},
						}}})
					send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
						"params": map[string]any{"sessionId": p.SessionID, "update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "old reply"},
						}}})
				}
				result := map[string]any{"sessionId": p.SessionID}
				if cfg := fakeModelConfig(); cfg != nil {
					result["configOptions"] = cfg
				}
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
			}
		case "session/set_mode":
			var p struct {
				ModeID string `json:"modeId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if log := os.Getenv("CODEBAY_FAKE_ACP_LOG"); log != "" {
				if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
					_, _ = f.WriteString("session/set_mode:" + p.ModeID + "\n")
					_ = f.Close()
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/set_config_option":
			var p struct {
				ConfigID string `json:"configId"`
				Value    any    `json:"value"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if log := os.Getenv("CODEBAY_FAKE_ACP_LOG"); log != "" {
				if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
					_, _ = f.WriteString("session/set_config_option:" + p.ConfigID + "=" + toString(p.Value) + "\n")
					_ = f.Close()
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/delete":
			if log := os.Getenv("CODEBAY_FAKE_ACP_LOG"); log != "" {
				if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
					_, _ = f.WriteString("session/delete\n")
					_ = f.Close()
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
		case "session/prompt":
			if mode := os.Getenv("CODEBAY_FAKE_COMPACT"); mode != "" {
				var req struct {
					Prompt []acp.ContentBlock `json:"prompt"`
				}
				_ = json.Unmarshal(msg.Params, &req)
				text := req.Prompt[0].Text
				if f, err := os.OpenFile(os.Getenv("CODEBAY_FAKE_ACP_PROMPT_LOG"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600); err == nil {
					_, _ = f.WriteString(text + "\n")
					_ = f.Close()
				}
				update := func(u acp.Update) {
					send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s1", "update": u}})
				}
				if mode != "unsupported" {
					update(acp.Update{SessionUpdate: "available_commands_update", Commands: []acp.Command{{Name: "compact"}}})
				}
				if text == "/compact" {
					update(acp.Update{SessionUpdate: "agent_message_chunk", Content: json.RawMessage(`{"type":"text","text":"maintenance output"}`)})
					if mode == "exit" {
						return
					}
					if mode == "failure" {
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32603, "message": "compact failed"}})
						continue
					}
					if mode != "noAfter" {
						update(acp.Update{SessionUpdate: "usage_update", Used: 20, Size: 100})
					}
				} else {
					update(acp.Update{SessionUpdate: "agent_message_chunk", Content: json.RawMessage(`{"type":"text","text":"real reply"}`)})
					if text != "silent" {
						update(acp.Update{SessionUpdate: "usage_update", Used: 81, Size: 100})
					}
				}
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}

			if log := os.Getenv("CODEBAY_FAKE_ACP_LOG"); log != "" {
				if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
					_, _ = f.WriteString("session/prompt\n")
					_ = f.Close()
				}
			}
			if os.Getenv("CODEBAY_FAKE_ACP_NEXT_HINT") == "1" {
				var pp struct {
					Prompt []map[string]any `json:"prompt"`
				}
				_ = json.Unmarshal(msg.Params, &pp)
				if log := os.Getenv("CODEBAY_FAKE_ACP_PROMPT_LOG"); log != "" {
					var first string
					if len(pp.Prompt) > 0 {
						first, _ = pp.Prompt[0]["text"].(string)
					}
					if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
						_, _ = f.WriteString(first + "\n---\n")
						_ = f.Close()
					}
				}
				send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
					"params": map[string]any{"sessionId": "s1", "update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "已修复问题。\n\n[[next:运行受影响的单测并构建应用]]"},
					}}})
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				continue
			}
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
			send(map[string]any{"jsonrpc": "2.0", "method": "session/update",
				"params": map[string]any{"sessionId": "s1", "update": map[string]any{
					"sessionUpdate": "usage_update", "used": 600, "size": 131072,
					"cost": map[string]any{"amount": 0.01, "currency": "USD"},
				}}})
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
		}
	nextMsg:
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
	// The turn's footer data: CloseTurn republishes the last entry with the end
	// stamp and the answer with the turn's consumption.
	waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryTool && e.Entry.EndedMs > 0
	})
	footer := waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryAgent && e.Entry.Tokens == 600
	}).(EntryEvent)
	if footer.Entry.Cost == nil || footer.Entry.Cost.Amount != 0.01 {
		t.Fatalf("footer cost %+v", footer.Entry.Cost)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

// TestReopenFallsBackWhenSessionMissing checks a stale provider id (the agent
// process or its storage was replaced) degrades to a new provider session
// instead of failing the tab: the local transcript still belongs to the tab.
func TestReopenFallsBackWhenSessionMissing(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	params, _ := json.Marshal(map[string]any{
		"id": "tab-gone", "agent": "deepSeek", "cwd": os.TempDir(),
		"argv":   []string{os.Args[0]},
		"env":    append(os.Environ(), "CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_LOAD_MISSING=1"),
		"resume": "ses_gone",
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	ready := waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	}).(StatusEvent)
	if ready.SessionID == "ses_gone" || ready.SessionID == "" {
		t.Fatalf("reopen must fall back to a fresh provider session, got %q", ready.SessionID)
	}
}

// TestReopenSurvivesLoadRefusal checks a load refusal that is not "not found"
// (a changed model, a cwd the provider rejects) still leaves a working tab: a
// new provider session plus one non-fatal warning, never a failed page.
func TestReopenSurvivesLoadRefusal(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	params, _ := json.Marshal(map[string]any{
		"id": "tab-refused", "agent": "deepSeek", "cwd": os.TempDir(),
		"argv":   []string{os.Args[0]},
		"env":    append(os.Environ(), "CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_LOAD_REFUSED=1"),
		"resume": "ses_refused",
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	warning := waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		e := p.(StatusEvent)
		return e.Status == StatusReady && e.Error != ""
	}).(StatusEvent)
	if warning.SessionID != "s1" {
		t.Fatalf("refused load must fall back to a fresh session, got %q", warning.SessionID)
	}
	if !strings.Contains(warning.Error, "cannot reopen the session") || !strings.Contains(warning.Error, "started a new session") {
		t.Fatalf("warning = %q", warning.Error)
	}
}

// TestRestoreRefusalFailsWithoutNewSession checks a launch-time restore whose
// load is refused fails instead of fabricating a fresh empty session: those
// orphans piled up in the rail on every launch.
func TestRestoreRefusalFailsWithoutNewSession(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	params, _ := json.Marshal(map[string]any{
		"id": "tab-restore", "agent": "deepSeek", "cwd": os.TempDir(),
		"argv":   []string{os.Args[0]},
		"env":    append(os.Environ(), "CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_LOAD_REFUSED=1"),
		"resume": "ses_refused", "restore": true,
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	failed := waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusFailed
	}).(StatusEvent)
	if !strings.Contains(failed.Error, "cannot reopen the session") {
		t.Fatalf("error = %q", failed.Error)
	}
}

// fakeModelConfig advertises a DeepSeek Harness style model picker: each value
// is a JSON string holding [provider, model], and the agent's own default is
// the Magpie route. Nil unless the test asks for it.
func fakeModelConfig() []map[string]any {
	if os.Getenv("CODEBAY_FAKE_ACP_MODEL") != "1" {
		return nil
	}
	return []map[string]any{
		{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": `["magpie","xiaoduo/qwen4-max"]`,
			"options": []map[string]any{
				{"value": `["magpie","xiaoduo/qwen4-max"]`, "name": "Magpie"},
				{"value": `["xiaoduo","qwen4-max"]`, "name": "qwen4-max"},
			},
		},
		{
			"id": "reasoning_effort", "name": "Effort", "category": "thought_level", "type": "select",
			"currentValue": "",
			"options": []map[string]any{
				{"value": "", "name": "Provider default"},
				{"value": "medium", "name": "Medium"},
				{"value": "high", "name": "High"},
			},
		},
	}
}

// startFake opens a session on the fake agent and waits until it is ready.
func startFake(t *testing.T, service *Service, events <-chan emitted, id string, modes bool) {
	t.Helper()
	env := append(os.Environ(), "CODEBAY_FAKE_ACP=1")
	if modes {
		env = append(env, "CODEBAY_FAKE_ACP_MODES=1")
	}
	params, _ := json.Marshal(map[string]any{
		"id": id, "agent": "deepSeek", "cwd": os.TempDir(),
		"argv": []string{os.Args[0]}, "env": env,
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

func newFakeService(events chan emitted) *Service {
	return New(func(kind string, payload any) {
		select {
		case events <- emitted{kind: kind, payload: payload}:
		default:
		}
	})
}

// TestAutoApproveDefersToAgentModes checks that an agent with its own permission
// modes keeps control: client-side auto-approval must not answer its requests.
func TestAutoApproveDefersToAgentModes(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startFake(t, service, events, "tab-modes", true)
	if _, err := service.SetAutoApprove(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-modes", "enabled": true,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-modes", "text": "run the tests",
	})); err != nil {
		t.Fatal(err)
	}
	// The request must reach the client despite auto-approval being on.
	request := waitFor(t, events, protocol.EventAgentRequest, func(any) bool { return true }).(RequestEvent)
	if _, err := service.Approve(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-modes", "request_id": request.RequestID, "option_id": "allow",
	})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

// TestAutoApproveAnswersWithoutModes checks the client-side switch still answers
// requests itself for agents that advertise no permission modes of their own.
func TestAutoApproveAnswersWithoutModes(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	startFake(t, service, events, "tab-auto", false)
	if _, err := service.SetAutoApprove(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-auto", "enabled": true,
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Prompt(context.Background(), mustJSON(t, map[string]any{
		"id": "tab-auto", "text": "run the tests",
	})); err != nil {
		t.Fatal(err)
	}
	// No Approve call: auto-approval must answer the request itself.
	waitFor(t, events, protocol.EventAgentEntry, func(p any) bool {
		e := p.(EntryEvent)
		return e.Entry.Kind == acp.EntryTool && e.Entry.Tool != nil && e.Entry.Tool.Status == "completed"
	})
	waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
		return p.(StatusEvent).Status == StatusReady
	})
}

// TestStartResolvesBareExecutableBeyondPATH checks that a bare program name is
// found in the install directories even when the daemon's PATH lacks them: a
// GUI launch or an SSH bootstrap never loads the user's shell profile.
func TestStartResolvesBareExecutableBeyondPATH(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".opencode", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "codebay-fake-agent"), self, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")

	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	params, _ := json.Marshal(map[string]any{
		"id": "tab-bare", "agent": "openCode", "cwd": os.TempDir(),
		"argv": []string{"codebay-fake-agent"},
		"env":  append(os.Environ(), "CODEBAY_FAKE_ACP=1"),
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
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

// TestReplayShipsOneSnapshot pins the reopen pacing: the adapter streams the
// transcript in small slices, so the daemon folds the replay silently and ships
// one whole-timeline snapshot instead of per-chunk entry/append events.
func TestReplayShipsOneSnapshot(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	params, _ := json.Marshal(map[string]any{
		"id": "tab-replay", "agent": "deepSeek", "cwd": os.TempDir(),
		"argv":   []string{os.Args[0]},
		"env":    append(os.Environ(), "CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_REPLAY=1"),
		"resume": "ses_replay",
	})
	if _, err := service.Start(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	snap := waitFor(t, events, protocol.EventAgentSnapshot, func(any) bool { return true }).(SnapshotEvent)
	if len(snap.Entries) != 2 || snap.Entries[0].Text != "hello history" || snap.Entries[1].Text != "old reply" {
		t.Fatalf("snapshot %+v", snap.Entries)
	}
	// No per-chunk stream may accompany or trail the snapshot.
	deadline := time.After(400 * time.Millisecond)
	for {
		select {
		case ev := <-events:
			if ev.kind == protocol.EventAgentEntry || ev.kind == protocol.EventAgentAppend {
				t.Fatalf("replay leaked a per-chunk event: %s", ev.kind)
			}
		case <-deadline:
			return
		}
	}
}

// TestCloseDeletesAbandonedSession pins the rail-litter fix: a session the
// daemon created and never used is deleted from the agent store on close,
// while a reopened conversation is left alone.
func TestCloseDeletesAbandonedSession(t *testing.T) {
	events := make(chan emitted, 256)
	service := newFakeService(events)
	defer service.CloseAll()
	logNew := filepath.Join(t.TempDir(), "new.log")
	logOld := filepath.Join(t.TempDir(), "old.log")
	start := func(id, log, resume string, replay bool) {
		t.Helper()
		env := append(os.Environ(), "CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_ACP_LOG="+log)
		if replay {
			env = append(env, "CODEBAY_FAKE_ACP_REPLAY=1")
		}
		params, _ := json.Marshal(map[string]any{
			"id": id, "agent": "deepSeek", "cwd": os.TempDir(),
			"argv": []string{os.Args[0]}, "env": env, "resume": resume,
		})
		if _, err := service.Start(context.Background(), params); err != nil {
			t.Fatal(err)
		}
		waitFor(t, events, protocol.EventAgentStatus, func(p any) bool {
			e := p.(StatusEvent)
			return e.Status == StatusReady && e.ID == id
		})
	}
	start("tab-new", logNew, "", false)
	start("tab-old", logOld, "s1", true)
	for _, id := range []string{"tab-new", "tab-old"} {
		raw, _ := json.Marshal(map[string]any{"id": id})
		if _, err := service.Close(context.Background(), raw); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(logNew); err != nil || !strings.Contains(string(b), "session/delete") {
		t.Fatalf("abandoned session not deleted: %q %v", b, err)
	}
	if b, _ := os.ReadFile(logOld); strings.Contains(string(b), "session/delete") {
		t.Fatalf("reopened session must not be deleted: %q", b)
	}
}

func TestTurnDeltaResumed(t *testing.T) {
	s := Session{usage: &acp.Usage{Used: 256458, Cost: &acp.Cost{Amount: 3}}}
	if n, c := s.turnDelta(); n != 0 || c != nil {
		t.Fatal(n, c)
	}
	s.turnUsage = &acp.Usage{Used: 256400, Cost: &acp.Cost{Amount: 2}}
	if n, c := s.turnDelta(); n != 58 || c == nil || c.Amount != 1 {
		t.Fatal(n, c)
	}
	s.created = true
	s.turnUsage = nil
	if n, _ := s.turnDelta(); n != 256458 {
		t.Fatal(n)
	}
}

func TestExpectedChannelAttemptCloseIsAtomicAndPreservesOtherOwner(t *testing.T) {
	service := newFakeService(make(chan emitted, 32))
	defer service.CloseAll()
	id := "chan:c:t:m"
	service.sessions[id] = &Session{id: id, project: "ch:c", channelAttempt: "new-attempt"}
	if _, err := service.Close(context.Background(), mustJSON(t, map[string]any{"id": id, "expected_channel_attempt": "old-attempt"})); err == nil || service.session(id) == nil {
		t.Fatal("old attempt could close current session")
	}
	service.sessions[id].ownsChannel = true
	if _, err := service.Close(context.Background(), mustJSON(t, map[string]any{"id": id, "expected_channel_attempt": "new-attempt"})); err == nil || service.session(id) == nil {
		t.Fatal("remote retirement closed locally owned session")
	}
	service.sessions[id].ownsChannel = false
	if _, err := service.Close(context.Background(), mustJSON(t, map[string]any{"id": id, "expected_channel_attempt": "new-attempt"})); err != nil || service.session(id) != nil {
		t.Fatalf("owned close failed: %v", err)
	}
}

func TestChannelInstructionsDelivery(t *testing.T) {
	for _, tc := range []struct {
		name, agent, capability, method string
		injected                        bool
	}{
		{"claude", "claudeCode", "yes", "session/new", true},
		{"codex", "codex", "yes", "session/new", true},
		{"load", "codex", "yes", "session/load", true},
		{"resume", "claudeCode", "yes", "session/resume", true},
		{"absent", "codex", "", "session/new", false},
		{"rejected", "claudeCode", "reject", "session/load", false},
		{"other", "deepSeek", "yes", "session/new", false},
		{"old-opencode", "openCode", "", "session/new", false},
		{"omp-retry", "omp", "reject-launch", "session/new", false},
		{"agy", "antigravity", "yes", "session/new", true},
		{"agy-unsupported", "antigravity", "", "session/new", false},
		{"agy-rejected", "antigravity", "reject", "session/new", false},
		{"agy-reopen", "antigravity", "yes", "session/load", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make(chan emitted, 256)
			s := newFakeService(events)
			defer s.CloseAll()
			dir := t.TempDir()
			setup, log := filepath.Join(dir, "setup"), filepath.Join(dir, "turns")
			const instructions = "Standing instructions.\n\n"
			p := StartParams{ID: "chan:c:t:m", ProjectID: "ch:c", ChannelTurn: 1, ChannelAttempt: "first", Cwd: dir, Agent: tc.agent, Argv: []string{os.Args[0]}, Env: []string{"CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_SYSTEM=" + tc.capability, "CODEBAY_FAKE_SETUP_LOG=" + setup, "CODEBAY_FAKE_COMPACT=unsupported", "CODEBAY_FAKE_ACP_PROMPT_LOG=" + log}, ChannelInstructions: instructions, Prompt: instructions + "用户原文"}
			if tc.agent == "antigravity" && tc.capability != "" {
				p.Env = append(p.Env, "CODEBAY_FAKE_AGY=1")
			}
			if tc.method != "session/new" {
				p.Resume = "s1"
			}
			if tc.method == "session/resume" {
				p.Env = append(p.Env, "CODEBAY_FAKE_ACP_RESUME=1")
			}
			if err := s.StartOwnedChannel(p); err != nil {
				t.Fatal(err)
			}
			ready := func() {
				waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusRunning })
				waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusReady })
			}
			ready()
			if err := s.PromptOwnedChannel(PromptParams{ID: p.ID, ChannelTurn: 2, ChannelAttempt: "second", Text: "next"}); err != nil {
				t.Fatal(err)
			}
			ready()
			if tc.capability == "reject-launch" {
				if _, err := os.Stat(setup + ".rejected"); err != nil {
					t.Fatal("injected launch was not attempted")
				}
			}
			raw, err := os.ReadFile(setup)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			count := 1
			if tc.capability == "reject" {
				count = 2
			}
			if len(lines) != count {
				t.Fatalf("unexpected setup: %s", raw)
			}
			for i, line := range lines {
				var req struct {
					Method string
					Params struct {
						SystemPrompt *acp.SystemPrompt
						Meta         struct {
							Antigravity struct{ SystemPrompt struct{ Append string } }
						} `json:"_meta"`
					}
				}
				if err := json.Unmarshal([]byte(line), &req); err != nil || req.Method != tc.method {
					t.Fatalf("setup: %s", line)
				}
				sp := req.Params.SystemPrompt
				if tc.agent == "antigravity" {
					want := ""
					if tc.method == "session/new" && i == 0 && tc.capability != "" {
						want = instructions
					}
					if sp != nil || req.Params.Meta.Antigravity.SystemPrompt.Append != want {
						t.Fatalf("unexpected AGY setup: %s", line)
					}
					continue
				}
				if tc.injected || count == 2 && i == 0 {
					if sp == nil || sp.Mode != "append" || len(sp.Content) != 1 || sp.Content[0].Type != "text" || sp.Content[0].Text != instructions {
						t.Fatalf("invalid system instructions: %s", line)
					}
				} else if sp != nil {
					t.Fatalf("unexpected system instructions: %s", line)
				}
			}
			want := "用户原文\nnext\n"
			if !tc.injected {
				want = instructions + want
			}
			if got, err := os.ReadFile(log); err != nil || string(got) != want {
				t.Fatalf("turns=%q err=%v", got, err)
			}
		})
	}
}
