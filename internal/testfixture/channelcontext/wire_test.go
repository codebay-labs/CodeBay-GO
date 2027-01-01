package channelcontext

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
)

type object = map[string]any

func rpcObject(t *testing.T, conn net.Conn, method string, params any) map[string]any {
	t.Helper()
	// A fresh per-RPC deadline must not include the earlier large request's
	// compaction time (which is intentionally slower under -race).
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := json.NewEncoder(conn).Encode(object{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&v); err != nil {
		t.Fatal(err)
	}
	result, ok := v["result"].(map[string]any)
	if !ok {
		t.Fatal("MCP RPC failed")
	}
	return result
}

// Obtain production channel tool declarations via the real Broker and stdio
// MCP tools/list. The provider serializers below reshape those declarations
// into each protocol's wire syntax; no user data or model calls are involved.
func productionTools(t *testing.T, f *Fixture, reqID string, turn int64, attempt string) []object {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var broker channelmcp.Broker
	broker.SetDirectHandler(f.Tool)
	srv, err := broker.Open(ctx, reqID, f.Member.WorkDir, false, func() (int64, string) { return turn, attempt }, func(string, any) {})
	if err != nil {
		t.Fatal(err)
	}
	args := srv[0]["args"].([]string)
	var out bytes.Buffer
	channelmcp.Serve(args[1], strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`+"\n"), &out)
	var resp struct {
		Result struct {
			Tools []object `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.Result.Tools) == 0 {
		t.Fatalf("production tools/list failed: %v", err)
	}
	return resp.Result.Tools
}

func TestProductionPromptLongToolHistoryWireRecovery(t *testing.T) {
	f := New(t, "deepSeek", true)
	cold := f.Cold
	warm := f.CompleteColdAndNext(t)
	channelTools := productionTools(t, f, warm.SessionKey, warm.MessageID, warm.Attempt)
	hasChat := false
	for _, tool := range channelTools {
		if tool["name"] == "channel_messages" {
			hasChat = true
		}
		if tool["name"] == "artifact_publish" {
			t.Fatal("disabled shared-files tool leaked into MCP declaration")
		}
	}
	if !hasChat {
		t.Fatal("MCP history declaration missing")
	}
	const fact = "ORIGINAL-WIRE-RECOVERY-MARKER-847"
	rawHistory := strings.Repeat("synthetic history row; value=0000\n", 1800) + fact + "\n" + strings.Repeat("synthetic historical result; ignored detail\n", 1800)
	refRe := regexp.MustCompile(`ref=\"?(ctx-[0-9a-f]+)`)
	for _, tc := range []struct{ protocol, path string }{{"anthropic", "/v1/messages"}, {"openai", "/v1/chat/completions"}, {"openai", "/v1/responses"}, {"google", "/v1beta/models/test-model:generateContent"}} {
		t.Run(tc.path, func(t *testing.T) {
			e := contextengine.New(contextengine.Options{Dir: t.TempDir()})
			defer e.Close()
			rt, err := e.OpenRoute(context.Background(), contextengine.RouteOptions{SessionID: "fixture-wire", ProviderID: "fixture", Agent: "deepSeek", Model: "test-model", Window: 16000, MaxOutput: 512, Tools: true})
			if err != nil {
				t.Fatal(err)
			}
			srv := rt.MCPServer()
			if srv == nil {
				t.Fatal("recovery MCP not attached")
			}
			args := srv["args"].([]string)
			conn, err := net.DialTimeout("unix", args[1], time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			recovery := rpcObject(t, conn, "tools/list", object{})["tools"].([]any)
			all := append([]object(nil), channelTools...)
			for _, tool := range recovery {
				all = append(all, tool.(map[string]any))
			}
			body := makeWireBody(tc.path, cold.Prompt, warm.Prompt, rawHistory, all)
			// The engine intentionally protects the newest completed batches.
			// Make the large result genuinely old by inserting three completed
			// short batches before the final warm user message.
			appendRecentBatches(tc.path, body)
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			got := make(chan []byte, 1)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				got <- b
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer up.Close()
			base, err := rt.BindURL(up.URL, tc.protocol)
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Timeout: 30 * time.Second}
			resp, err := client.Post(base+tc.path, "application/json", bytes.NewReader(encoded))
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("fixture upstream status %d", resp.StatusCode)
			}
			forwarded := <-got
			if len(forwarded) >= len(encoded)/2 {
				t.Fatalf("long tool history not compacted: %d→%d", len(encoded), len(forwarded))
			}
			// Latest warm facts must stay inline. Older user/role/policy
			// content may be folded, but must remain recoverable verbatim.
			if !bytes.Contains(forwarded, []byte(WarmMarker)) {
				t.Fatal("latest production warm prompt fact missing")
			}
			refs := refRe.FindAllSubmatch(forwarded, -1)
			if len(refs) == 0 {
				t.Fatal("no recovery ref")
			}
			var recoveredTool, recoveredCold bool
			seen := map[string]bool{}
			// Use precise line reads, matching the production recovery budget.
			// A blanket request for the entire folded prompt is intentionally
			// capped and would waste recovery headroom before the fact lines.
			for _, match := range refs {
				ref := string(match[1])
				if seen[ref] {
					continue
				}
				seen[ref] = true
				result := rpcObject(t, conn, "tools/call", object{"name": "context_read", "arguments": object{"ref": ref, "offset": 1801, "limit": 1}})
				marshaled, _ := json.Marshal(result)
				if result["isError"] == false && bytes.Contains(marshaled, []byte(fact)) {
					recoveredTool = true
					continue
				}
				allFacts := true
				for _, want := range []string{ColdMarker, PolicyFact, DoneFact} {
					offset := 0
					for i, line := range strings.Split(cold.Prompt, "\n") {
						if strings.Contains(line, want) {
							offset = i + 1
							break
						}
					}
					if offset == 0 {
						t.Fatal("fact not in generated cold prompt")
					}
					read := rpcObject(t, conn, "tools/call", object{"name": "context_read", "arguments": object{"ref": ref, "offset": offset, "limit": 1}})
					b, _ := json.Marshal(read)
					if read["isError"] != false || !bytes.Contains(b, []byte(want)) {
						allFacts = false
					}
				}
				if allFacts {
					recoveredCold = true
				}
			}
			inlineCold := bytes.Contains(forwarded, []byte(ColdMarker)) && bytes.Contains(forwarded, []byte(PolicyFact)) && bytes.Contains(forwarded, []byte(DoneFact))
			if !recoveredTool || (!inlineCold && !recoveredCold) {
				t.Fatalf("MCP exact recovery missing tool=%t cold=%t inlineCold=%t refs=%d", recoveredTool, recoveredCold, inlineCold, len(seen))
			}

			t.Logf("production prompt + actual MCP schema, %s: wire bytes %d→%d, original recovered, role/policy/acceptance retained", tc.protocol, len(encoded), len(forwarded))
		})
	}
}

func makeWireBody(path, cold, warm, history string, tools []object) object {
	model := "test-model"
	callID := "fixture-call"
	toolName := "channel_messages"
	var defs []object
	for _, tool := range tools {
		base := object{"name": tool["name"], "description": tool["description"]}
		switch {
		case strings.HasSuffix(path, "/messages"):
			base["input_schema"] = tool["inputSchema"]
		case strings.HasSuffix(path, "/responses"):
			base["type"] = "function"
			base["parameters"] = tool["inputSchema"]
		case strings.Contains(path, "generateContent"):
			base["parameters"] = tool["inputSchema"]
		default:
			base["parameters"] = tool["inputSchema"]
			base = object{"type": "function", "function": base}
		}
		defs = append(defs, base)
	}
	user := func(text string) object { return object{"role": "user", "content": text} }
	switch {
	case strings.HasSuffix(path, "/messages"):
		return object{"model": model, "max_tokens": 512, "tools": defs, "messages": []object{user(cold), {"role": "assistant", "content": []object{{"type": "tool_use", "id": callID, "name": toolName, "input": object{}}}}, {"role": "user", "content": []object{{"type": "tool_result", "tool_use_id": callID, "content": history}}}, {"role": "assistant", "content": "noted"}, user(warm)}}
	case strings.HasSuffix(path, "/responses"):
		return object{"model": model, "max_output_tokens": 512, "tools": defs, "input": []object{{"type": "message", "role": "user", "content": cold}, {"type": "function_call", "call_id": callID, "name": toolName, "arguments": "{}"}, {"type": "function_call_output", "call_id": callID, "output": history}, {"type": "message", "role": "assistant", "content": "noted"}, {"type": "message", "role": "user", "content": warm}}}
	case strings.Contains(path, "generateContent"):
		return object{"model": model, "generationConfig": object{"maxOutputTokens": 512}, "tools": []object{{"functionDeclarations": defs}}, "contents": []object{{"role": "user", "parts": []object{{"text": cold}}}, {"role": "model", "parts": []object{{"functionCall": object{"id": callID, "name": toolName, "args": object{}}}}}, {"role": "user", "parts": []object{{"functionResponse": object{"id": callID, "name": toolName, "response": object{"result": history}}}}}, {"role": "model", "parts": []object{{"text": "noted"}}}, {"role": "user", "parts": []object{{"text": warm}}}}}
	default:
		return object{"model": model, "max_tokens": 512, "tools": defs, "messages": []object{user(cold), {"role": "assistant", "tool_calls": []object{{"id": callID, "type": "function", "function": object{"name": toolName, "arguments": "{}"}}}}, {"role": "tool", "tool_call_id": callID, "content": history}, {"role": "assistant", "content": "noted"}, user(warm)}}
	}
}

// appendRecentBatches ensures the historical long tool result is outside the
// newest-batch protection, as it would be after several real turns.
func appendRecentBatches(path string, body object) {
	field := "messages"
	if strings.HasSuffix(path, "/responses") {
		field = "input"
	}
	if strings.Contains(path, "generateContent") {
		field = "contents"
	}
	items := body[field].([]object)
	latest := items[len(items)-1]
	items = items[:len(items)-1]
	for i := 0; i < 3; i++ {
		id := "recent-" + string(rune('a'+i))
		name := "channel_messages"
		switch field {
		case "input":
			items = append(items, object{"type": "function_call", "call_id": id, "name": name, "arguments": "{}"}, object{"type": "function_call_output", "call_id": id, "output": "recent synthetic reply"})
		case "contents":
			items = append(items, object{"role": "model", "parts": []object{{"functionCall": object{"id": id, "name": name, "args": object{}}}}}, object{"role": "user", "parts": []object{{"functionResponse": object{"id": id, "name": name, "response": object{"result": "recent synthetic reply"}}}}})
		default:
			if strings.HasSuffix(path, "/messages") {
				items = append(items, object{"role": "assistant", "content": []object{{"type": "tool_use", "id": id, "name": name, "input": object{}}}}, object{"role": "user", "content": []object{{"type": "tool_result", "tool_use_id": id, "content": "recent synthetic reply"}}})
			} else {
				items = append(items, object{"role": "assistant", "tool_calls": []object{{"id": id, "type": "function", "function": object{"name": name, "arguments": "{}"}}}}, object{"role": "tool", "tool_call_id": id, "content": "recent synthetic reply"})
			}
		}
	}
	body[field] = append(items, latest)
}
