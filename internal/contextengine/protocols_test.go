package contextengine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func chatBody(first, model string, tags []string, lines int) []byte {
	msgs := []any{map[string]any{"role": "user", "content": first}}
	for _, tag := range tags {
		id := "chat-" + tag + "-1"
		msgs = append(msgs,
			map[string]any{
				"role":    "assistant",
				"content": nil,
				"tool_calls": []any{map[string]any{
					"id":   id,
					"type": "function",
					"function": map[string]any{
						"name":      "run",
						"arguments": "{}",
					},
				}},
			},
			map[string]any{"role": "tool", "tool_call_id": id, "content": longToolText(tag, lines)},
		)
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": "please continue"})
	raw, _ := json.Marshal(map[string]any{"model": model, "max_tokens": 100, "messages": msgs})
	return raw
}

func responsesBody(first, model string, tags []string, lines int) []byte {
	items := []any{map[string]any{"type": "message", "role": "user", "content": first}}
	for _, tag := range tags {
		id := "resp-" + tag + "-1"
		items = append(items,
			map[string]any{"type": "function_call", "call_id": id, "name": "run", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": id, "output": longToolText(tag, lines)},
		)
	}
	items = append(items, map[string]any{"type": "message", "role": "user", "content": "please continue"})
	raw, _ := json.Marshal(map[string]any{"model": model, "max_output_tokens": 100, "input": items})
	return raw
}

func TestOpenAIChatAndResponsesFolding(t *testing.T) {
	ctx := contextWithTimeout(t)
	t.Run("chat completions", func(t *testing.T) {
		e := newTestEngine(t, "", 0)
		up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":700,"completion_tokens":30,"total_tokens":730,"prompt_tokens_details":{"cached_tokens":50}}}`))
		})
		rt, err := e.OpenRoute(ctx, RouteOptions{
			SessionID:  "chat-session",
			ProviderID: "prov-chat",
			Agent:      "opencode",
			Protocol:   "openai",
			Model:      testModel,
			Tools:      true,
		})
		if err != nil {
			t.Fatalf("OpenRoute: %v", err)
		}
		base, err := rt.BindURL(up.srv.URL, "openai")
		if err != nil {
			t.Fatalf("BindURL: %v", err)
		}
		tags := []string{"A", "B", "C", "D"}
		body := chatBody("first prompt", testModel, tags, 80)
		start := time.Now().Add(-time.Second)
		resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/chat/completions", body, map[string]string{"x-request-id": "chat-1"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("chat status=%d", resp.StatusCode)
		}
		if up.count() != 1 {
			t.Fatalf("upstream count=%d", up.count())
		}
		sent := up.last().Body
		refs := refsIn(sent)
		if len(refs) != 2 {
			t.Fatalf("chat folded refs=%d want 2: %s", len(refs), sent)
		}
		var root map[string]any
		if err := json.Unmarshal(sent, &root); err != nil {
			t.Fatalf("parse chat sent: %v", err)
		}
		msgs, _ := root["messages"].([]any)
		if len(msgs) != 1+2*len(tags)+1 {
			t.Fatalf("chat message count=%d want %d", len(msgs), 1+2*len(tags)+1)
		}
		contentByCall := map[string]string{}
		var order []string
		for _, mm := range msgs {
			m, _ := mm.(map[string]any)
			role, _ := m["role"].(string)
			switch role {
			case "assistant":
				calls, _ := m["tool_calls"].([]any)
				for _, cc := range calls {
					c, _ := cc.(map[string]any)
					order = append(order, fmt.Sprint(c["id"]))
				}
			case "tool":
				id, _ := m["tool_call_id"].(string)
				content, _ := m["content"].(string)
				contentByCall[id] = content
				order = append(order, id)
			}
		}
		if strings.Join(order, ",") != "chat-A-1,chat-A-1,chat-B-1,chat-B-1,chat-C-1,chat-C-1,chat-D-1,chat-D-1" {
			t.Fatalf("chat call/result order changed: %v", order)
		}
		for _, tag := range []string{"A", "B"} {
			id := "chat-" + tag + "-1"
			got := contentByCall[id]
			if !strings.HasPrefix(got, "[context-engine] Older tool output folded into ref=") {
				t.Fatalf("chat %s not folded: %q", tag, got[:min(len(got), 100)])
			}
			if strings.Contains(got, "MIDDLE-MARKER-"+tag) {
				t.Fatalf("chat %s folded content still has tail: %q", tag, got)
			}
			if !strings.Contains(got, "ERROR: failed-"+tag) || !strings.Contains(got, "HEAD-"+tag) {
				t.Fatalf("chat %s summary missing head/error: %q", tag, got)
			}
		}
		for _, tag := range []string{"C", "D"} {
			id := "chat-" + tag + "-1"
			if got := contentByCall[id]; got != longToolText(tag, 80) {
				t.Fatalf("chat recent %s modified", tag)
			}
		}
		reading := waitUsage(t, e, usageQueryFor("chat-session", "prov-chat", start, time.Now().Add(time.Second)), 700, 30)
		if reading.Input != 700 || reading.Output != 30 {
			t.Fatalf("chat usage=%+v want input=700 output=30", reading)
		}
	})

	t.Run("responses", func(t *testing.T) {
		e := newTestEngine(t, "", 0)
		up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_up_1","object":"response","model":"test-model","output":[],"usage":{"input_tokens":500,"output_tokens":25,"input_tokens_details":{"cached_tokens":40}}}`))
		})
		rt, err := e.OpenRoute(ctx, RouteOptions{
			SessionID:  "resp-session",
			ProviderID: "prov-resp",
			Agent:      "codex",
			Protocol:   "openai",
			Model:      testModel,
			Tools:      true,
		})
		if err != nil {
			t.Fatalf("OpenRoute: %v", err)
		}
		base, err := rt.BindURL(up.srv.URL, "openai")
		if err != nil {
			t.Fatalf("BindURL: %v", err)
		}
		tags := []string{"A", "B", "C", "D"}
		body := responsesBody("first prompt", testModel, tags, 80)
		start := time.Now().Add(-time.Second)
		resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/responses", body, map[string]string{"x-request-id": "resp-1"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("responses status=%d", resp.StatusCode)
		}
		sent := up.last().Body
		refs := refsIn(sent)
		if len(refs) != 2 {
			t.Fatalf("responses folded refs=%d want 2: %s", len(refs), sent)
		}
		var root map[string]any
		if err := json.Unmarshal(sent, &root); err != nil {
			t.Fatalf("parse responses sent: %v", err)
		}
		items, _ := root["input"].([]any)
		if len(items) != 1+2*len(tags)+1 {
			t.Fatalf("responses item count=%d", len(items))
		}
		outByCall := map[string]string{}
		var order []string
		for _, it := range items {
			m, _ := it.(map[string]any)
			typ, _ := m["type"].(string)
			if typ == "function_call_output" {
				id, _ := m["call_id"].(string)
				out, _ := m["output"].(string)
				outByCall[id] = out
				order = append(order, id)
			}
		}
		if strings.Join(order, ",") != "resp-A-1,resp-B-1,resp-C-1,resp-D-1" {
			t.Fatalf("responses output order changed: %v", order)
		}
		for _, tag := range []string{"A", "B"} {
			got := outByCall["resp-"+tag+"-1"]
			if !strings.HasPrefix(got, "[context-engine] Older tool output folded into ref=") {
				t.Fatalf("responses %s not folded: %q", tag, got[:min(len(got), 100)])
			}
			if !strings.Contains(got, "ERROR: failed-"+tag) || !strings.Contains(got, "HEAD-"+tag) {
				t.Fatalf("responses %s summary missing head/error", tag)
			}
		}
		for _, tag := range []string{"C", "D"} {
			if got := outByCall["resp-"+tag+"-1"]; got != longToolText(tag, 80) {
				t.Fatalf("responses recent %s modified", tag)
			}
		}
		reading := waitUsage(t, e, usageQueryFor("resp-session", "prov-resp", start, time.Now().Add(time.Second)), 500, 25)
		if reading.Input != 500 || reading.Output != 25 {
			t.Fatalf("responses usage=%+v want input=500 output=25", reading)
		}

		// Incremental server-side history must be forwarded byte-for-byte.
		before := e.store.countContents("resp-session")
		inc := responsesBody("first prompt", testModel, tags, 80)
		var incMap map[string]any
		if err := json.Unmarshal(inc, &incMap); err != nil {
			t.Fatal(err)
		}
		incMap["previous_response_id"] = "resp_prev"
		inc, _ = json.Marshal(incMap)
		incResp, _ := doRequest(t, nil, http.MethodPost, base+"/v1/responses", inc, map[string]string{"x-request-id": "resp-inc-1"})
		if incResp.StatusCode != http.StatusOK {
			t.Fatalf("incremental status=%d", incResp.StatusCode)
		}
		if !bytes.Equal(up.last().Body, inc) {
			t.Fatalf("incremental previous_response_id body was rewritten")
		}
		if got := e.store.countContents("resp-session"); got != before {
			t.Fatalf("incremental request created new stored contents: %d -> %d", before, got)
		}
	})
}

func googleRequestBody(first, model string) []byte {
	longA := longToolText("A", 150)
	longB := longToolText("B", 60)
	longC1 := longToolText("C1", 150)
	longC2 := longToolText("C2", 150)
	longD := longToolText("D", 60)
	longE := longToolText("E", 50)
	longF := longToolText("F", 50)
	contents := []any{
		map[string]any{"role": "user", "parts": []any{map[string]any{"text": first}}},
		map[string]any{"role": "model", "parts": []any{
			map[string]any{"functionCall": map[string]any{"id": "ga1", "name": "f", "args": map[string]any{}}, "thoughtSignature": "sigA1"},
			map[string]any{"functionCall": map[string]any{"id": "ga2", "name": "f", "args": map[string]any{}}, "thoughtSignature": "sigA2"},
		}},
		map[string]any{"role": "user", "parts": []any{
			map[string]any{"functionResponse": map[string]any{"id": "ga1", "name": "f", "response": map[string]any{"result": longA}}},
			map[string]any{"functionResponse": map[string]any{"id": "ga2", "name": "f", "response": map[string]any{"other": "x"}}},
		}},
		map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"id": "gb1", "name": "f", "args": map[string]any{}}}}},
		map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": "gb1", "name": "f", "response": map[string]any{"result": longB}}}}},
		map[string]any{"role": "model", "parts": []any{
			map[string]any{"functionCall": map[string]any{"id": "gc1", "name": "f", "args": map[string]any{}}, "thoughtSignature": "sigC1"},
			map[string]any{"functionCall": map[string]any{"id": "gc2", "name": "f", "args": map[string]any{}}, "thoughtSignature": "sigC2"},
		}},
		map[string]any{"role": "user", "parts": []any{
			map[string]any{"functionResponse": map[string]any{"id": "gc1", "name": "f", "response": map[string]any{"result": longC1}}},
			map[string]any{"functionResponse": map[string]any{"id": "gc2", "name": "f", "response": map[string]any{"result": longC2}}},
		}},
		map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"id": "gd1", "name": "f", "args": map[string]any{}}}}},
		map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": "gd1", "name": "f", "response": map[string]any{"result": longD}}}}},
		map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"id": "ge1", "name": "f", "args": map[string]any{}}}}},
		map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": "ge1", "name": "f", "response": map[string]any{"result": longE}}}}},
		map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"id": "gf1", "name": "f", "args": map[string]any{}}}}},
		map[string]any{"role": "user", "parts": []any{map[string]any{"functionResponse": map[string]any{"id": "gf1", "name": "f", "response": map[string]any{"result": longF}}}}},
	}
	raw, _ := json.Marshal(map[string]any{
		"model":            model,
		"generationConfig": map[string]any{"maxOutputTokens": 100},
		"contents":         contents,
	})
	return raw
}

func googleResponsesByID(t *testing.T, body []byte) map[string]map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatalf("parse google sent: %v", err)
	}
	contents, _ := root["contents"].([]any)
	out := map[string]map[string]any{}
	for _, cc := range contents {
		c, _ := cc.(map[string]any)
		parts, _ := c["parts"].([]any)
		for _, pp := range parts {
			part, _ := pp.(map[string]any)
			fr, ok := part["functionResponse"].(map[string]any)
			if !ok {
				continue
			}
			id, _ := fr["id"].(string)
			resp, _ := fr["response"].(map[string]any)
			if id != "" && resp != nil {
				out[id] = resp
			}
		}
	}
	return out
}

func googleSignatures(t *testing.T, body []byte) map[string]string {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		t.Fatalf("parse google sent: %v", err)
	}
	out := map[string]string{}
	contents, _ := root["contents"].([]any)
	for _, cc := range contents {
		c, _ := cc.(map[string]any)
		parts, _ := c["parts"].([]any)
		for _, pp := range parts {
			part, _ := pp.(map[string]any)
			fc, ok := part["functionCall"].(map[string]any)
			if !ok {
				continue
			}
			id, _ := fc["id"].(string)
			if sig, ok := part["thoughtSignature"].(string); ok {
				out[id] = sig
			}
		}
	}
	return out
}

func TestGoogleSignedBatchAllOrNoneEndToEnd(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":300,"candidatesTokenCount":20,"thoughtsTokenCount":5,"cachedContentTokenCount":10}}`))
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "google-session",
		ProviderID: "prov-google",
		Agent:      "antigravity",
		Protocol:   "google",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	base, err := rt.BindURL(up.srv.URL, "google")
	if err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	body := googleRequestBody("task", testModel)
	start := time.Now().Add(-time.Second)
	resp, _ := doRequest(t, nil, http.MethodPost, base+"/v1beta/models/test-model:generateContent", body, map[string]string{"x-request-id": "g-1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("google status=%d", resp.StatusCode)
	}
	sent := up.last().Body
	respByID := googleResponsesByID(t, sent)
	// Signed batch A has a structured sibling response, so nothing in it may
	// be folded even though ga1 is large and text-only.
	if got, _ := respByID["ga1"]["result"].(string); got != longToolText("A", 150) {
		t.Fatalf("signed partial batch A was folded: %q", got[:min(len(got), 80)])
	}
	if got, _ := respByID["ga2"]["other"].(string); got != "x" {
		t.Fatalf("structured ga2 response changed: %v", respByID["ga2"])
	}
	// Unsigned batch B folds normally.
	if got, _ := respByID["gb1"]["result"].(string); !strings.HasPrefix(got, "[context-engine] Older tool output folded into ref=") {
		t.Fatalf("unsigned batch B not folded: %q", got)
	}
	// Signed batch C is text-only: both parallel responses fold together.
	var cRefs []string
	for _, id := range []string{"gc1", "gc2"} {
		got, _ := respByID[id]["result"].(string)
		if !strings.HasPrefix(got, "[context-engine] Older tool output folded into ref=") {
			t.Fatalf("signed batch C %s not folded: %q", id, got)
		}
		refs := refsIn([]byte(got))
		if len(refs) != 1 {
			t.Fatalf("signed batch C %s missing single ref: %q", id, got)
		}
		cRefs = append(cRefs, refs[0])
	}
	if cRefs[0] == cRefs[1] {
		t.Fatalf("signed batch C folded to the same ref: %v", cRefs)
	}
	sigs := googleSignatures(t, sent)
	for id, want := range map[string]string{"ga1": "sigA1", "ga2": "sigA2", "gc1": "sigC1", "gc2": "sigC2"} {
		if sigs[id] != want {
			t.Fatalf("signature for %s = %q, want %q", id, sigs[id], want)
		}
	}
	// Recent batches E/F are untouched; order is unchanged.
	contents := parseAnthropicBody(t, sent)["contents"].([]any)
	if len(contents) != 13 {
		t.Fatalf("google contents count=%d want 13", len(contents))
	}
	if got, _ := respByID["ge1"]["result"].(string); got != longToolText("E", 50) {
		t.Fatalf("recent E modified")
	}
	if got, _ := respByID["gf1"]["result"].(string); got != longToolText("F", 50) {
		t.Fatalf("recent F modified")
	}
	reading := waitUsage(t, e, usageQueryFor("google-session", "prov-google", start, time.Now().Add(time.Second)), 300, 25)
	if reading.Input != 300 || reading.Output != 25 {
		t.Fatalf("google usage=%+v want input=300 output=25", reading)
	}
}

const sseHead = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_sse\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"test-model\",\"content\":[],\"usage\":{\"input_tokens\":321,\"cache_read_input_tokens\":21,\"cache_creation_input_tokens\":10,\"output_tokens\":1}}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"

const sseTail = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":77}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

func TestSSEStreamingBytesAndUsage(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		fl, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, sseHead)
		fl.Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, sseTail)
		fl.Flush()
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "sse-session",
		ProviderID: "prov-sse",
		Agent:      "claude",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	body := []byte(`{"model":"test-model","max_tokens":100,"stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	req, err := http.NewRequest(http.MethodPost, base+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-request-id", "sse-1")
	client := &http.Client{Timeout: 10 * time.Second}
	start := time.Now().Add(-time.Second)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("sse request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sse status=%d", resp.StatusCode)
	}
	// The first event must reach the client before upstream sends the rest.
	type chunk struct {
		b   []byte
		err error
	}
	firstCh := make(chan chunk, 1)
	go func() {
		buf := make([]byte, len(sseHead))
		_, err := io.ReadFull(resp.Body, buf)
		firstCh <- chunk{buf, err}
	}()
	select {
	case c := <-firstCh:
		if c.err != nil {
			t.Fatalf("read first SSE chunk: %v", c.err)
		}
		if string(c.b) != sseHead {
			t.Fatalf("first SSE chunk mismatch:\n got %q\nwant %q", c.b, sseHead)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("first SSE event was buffered; streaming flush missing")
	}
	unblock()
	rest, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read rest SSE: %v", err)
	}
	if string(rest) != sseTail {
		t.Fatalf("SSE stream bytes changed:\n got %q\nwant %q", rest, sseTail)
	}
	reading := waitUsage(t, e, usageQueryFor("sse-session", "prov-sse", start, time.Now().Add(time.Second)), 352, 77)
	if reading.Input != 352 || reading.Output != 77 {
		t.Fatalf("sse usage=%+v want input=352 (321+21+10) output=77", reading)
	}
}

func TestSSECancelPropagatesToUpstream(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	started := make(chan struct{})
	upDone := make(chan struct{})
	var startOnce sync.Once
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		fl, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_cancel\",\"model\":\"test-model\",\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n")
		fl.Flush()
		startOnce.Do(func() { close(started) })
		<-r.Context().Done()
		close(upDone)
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "sse-cancel",
		ProviderID: "prov-cancel",
		Agent:      "claude",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	base, err := rt.BindURL(up.srv.URL, "anthropic")
	if err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	body := []byte(`{"model":"test-model","max_tokens":100,"stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	reqCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("cancel test request: %v", err)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		resp.Body.Close()
		t.Fatal("upstream never started streaming")
	}
	// Read at least one byte so the client request is fully attached to the
	// streaming response before cancelling.
	buf := make([]byte, 1)
	readCh := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(resp.Body, buf)
		readCh <- err
	}()
	select {
	case err := <-readCh:
		if err != nil {
			resp.Body.Close()
			t.Fatalf("read first byte: %v", err)
		}
	case <-time.After(4 * time.Second):
		resp.Body.Close()
		t.Fatal("no streaming data before cancel")
	}
	cancel()
	_ = resp.Body.Close()
	select {
	case <-upDone:
	case <-time.After(4 * time.Second):
		t.Fatal("cancel did not propagate to upstream request context")
	}
}

func TestMITMConnectAuthCAAndInnerRequest(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	// The fake upstream uses httptest's self-signed TLS certificate; the
	// engine's upstream client trusts it only in this test.
	e.httpClientOnce.Do(func() {
		e.httpClientVal = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	var mu sync.Mutex
	gotCount := 0
	gotPath := ""
	gotHost := ""
	var gotBody []byte
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotCount++
		gotPath = r.URL.Path
		gotHost = r.Host
		gotBody = b
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(anthropicResponse("application/json", `{"input_tokens":100,"output_tokens":20}`))
	}))
	t.Cleanup(tlsSrv.Close)

	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "mitm-session",
		ProviderID: "prov-mitm",
		Agent:      "codex",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	if _, err := rt.BindURL(tlsSrv.URL, "anthropic"); err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	origin, rootCA, combinedCA, ok := rt.MITMTarget()
	if !ok {
		t.Fatal("MITMTarget not available for codex route")
	}
	if !strings.HasPrefix(origin, "http://codebay-ctx:") {
		t.Fatalf("unexpected MITM origin: %s", origin)
	}
	// CA files must exist with account-only permissions.
	if fi, err := os.Stat(rootCA); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("rootCA stat=%v err=%v want 0600", fi, err)
	}
	if fi, err := os.Stat(combinedCA); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("combinedCA stat=%v err=%v want 0600", fi, err)
	}
	if fi, err := os.Stat(filepath.Dir(rootCA)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("CA dir stat=%v err=%v want 0700", fi, err)
	}
	rootPEM, err := os.ReadFile(rootCA)
	if err != nil {
		t.Fatalf("read root CA: %v", err)
	}
	comboPEM, err := os.ReadFile(combinedCA)
	if err != nil {
		t.Fatalf("read combined CA: %v", err)
	}
	if !bytes.Contains(comboPEM, rootPEM) {
		t.Fatal("combined CA bundle does not include the engine root CA")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rootPEM) {
		t.Fatal("root CA PEM is not a valid certificate")
	}
	// Non-MITM agents never receive proxy settings.
	plain, err := e.OpenRoute(ctx, RouteOptions{SessionID: "plain", Agent: "claude", Protocol: "anthropic", Model: testModel})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := plain.MITMTarget(); ok {
		t.Fatal("claude route should not offer a MITM target")
	}

	u, err := url.Parse(origin)
	if err != nil {
		t.Fatalf("parse origin: %v", err)
	}
	proxyAddr := u.Host
	token := rt.token
	hostport := tlsSrv.Listener.Addr().String()

	// Wrong token and disallowed hosts are rejected before TLS.
	for _, tc := range []struct {
		name, host, user, pass, want string
	}{
		{"bad token", hostport, "codebay-ctx", "wrong-token", "407"},
		{"wrong user", hostport, "other", token, "407"},
		{"disallowed host", "example.invalid:443", "codebay-ctx", token, "403"},
	} {
		conn, _, status := proxyConnect(t, proxyAddr, tc.host, tc.user, tc.pass)
		_ = conn.Close()
		if !strings.Contains(status, tc.want) {
			t.Fatalf("%s: CONNECT status=%q want %s", tc.name, status, tc.want)
		}
	}

	// Valid CONNECT: TLS handshake must chain to the engine root CA, and the
	// inner request must be forwarded to the TLS upstream with folding.
	body := anthropicBody("mitm first prompt", testModel, nil)
	conn, _, status := proxyConnect(t, proxyAddr, hostport, "codebay-ctx", token)
	if !strings.Contains(status, "200") {
		_ = conn.Close()
		t.Fatalf("valid CONNECT status=%q", status)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	tlsConn := tls.Client(conn, &tls.Config{
		RootCAs:    pool,
		ServerName: "127.0.0.1",
		MinVersion: tls.VersionTLS12,
	})
	if err := tlsConn.Handshake(); err != nil {
		_ = tlsConn.Close()
		t.Fatalf("inner TLS handshake: %v", err)
	}
	inner := fmt.Sprintf("POST /v1/messages HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", hostport, len(body))
	start := time.Now().Add(-time.Second)
	if _, err := io.WriteString(tlsConn, inner+string(body)); err != nil {
		_ = tlsConn.Close()
		t.Fatalf("write inner request: %v", err)
	}
	innerResp, err := http.ReadResponse(bufio.NewReader(tlsConn), &http.Request{Method: http.MethodPost})
	if err != nil {
		_ = tlsConn.Close()
		t.Fatalf("read inner response: %v", err)
	}
	respBody, _ := io.ReadAll(innerResp.Body)
	_ = innerResp.Body.Close()
	_ = tlsConn.Close()
	if innerResp.StatusCode != http.StatusOK {
		t.Fatalf("inner response status=%d body=%s", innerResp.StatusCode, respBody)
	}
	if !strings.Contains(string(respBody), `"msg_1"`) {
		t.Fatalf("inner response body unexpected: %s", respBody)
	}
	mu.Lock()
	countAfterOK := gotCount
	path, host, seenBody := gotPath, gotHost, append([]byte(nil), gotBody...)
	mu.Unlock()
	if countAfterOK != 1 {
		t.Fatalf("upstream TLS requests=%d want 1", countAfterOK)
	}
	if path != "/v1/messages" {
		t.Fatalf("upstream path=%q", path)
	}
	if !strings.EqualFold(host, hostport) {
		t.Fatalf("upstream Host=%q want %q", host, hostport)
	}
	if !bytes.Equal(seenBody, body) {
		t.Fatalf("small inner body should pass through unchanged\n got %s\nwant %s", seenBody, body)
	}
	reading := waitUsage(t, e, usageQueryFor("mitm-session", "prov-mitm", start, time.Now().Add(time.Second)), 100, 20)
	if reading.Input != 100 || reading.Output != 20 {
		t.Fatalf("mitm usage=%+v want input=100 output=20", reading)
	}

	// An inner Host that does not match the CONNECT target is rejected.
	conn2, _, status2 := proxyConnect(t, proxyAddr, hostport, "codebay-ctx", token)
	if !strings.Contains(status2, "200") {
		_ = conn2.Close()
		t.Fatalf("second CONNECT status=%q", status2)
	}
	_ = conn2.SetDeadline(time.Now().Add(10 * time.Second))
	tlsConn2 := tls.Client(conn2, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12})
	if err := tlsConn2.Handshake(); err != nil {
		_ = tlsConn2.Close()
		t.Fatalf("second TLS handshake: %v", err)
	}
	badInner := fmt.Sprintf("POST /v1/messages HTTP/1.1\r\nHost: other.example\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	if _, err := io.WriteString(tlsConn2, badInner); err != nil {
		_ = tlsConn2.Close()
		t.Fatalf("write bad inner request: %v", err)
	}
	badResp, err := http.ReadResponse(bufio.NewReader(tlsConn2), &http.Request{Method: http.MethodPost})
	if err != nil {
		_ = tlsConn2.Close()
		t.Fatalf("read mismatch response: %v", err)
	}
	_ = badResp.Body.Close()
	_ = tlsConn2.Close()
	if badResp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("inner Host mismatch status=%d want 421", badResp.StatusCode)
	}
	mu.Lock()
	finalCount := gotCount
	mu.Unlock()
	if finalCount != 1 {
		t.Fatalf("mismatched inner Host reached upstream: count=%d", finalCount)
	}
}
func TestMITMCodexOpenAIResponsesProtocolDetection(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	e.httpClientOnce.Do(func() {
		e.httpClientVal = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	var mu sync.Mutex
	gotCount := 0
	gotPath := ""
	var gotBody []byte
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotCount++
		gotPath = r.URL.Path
		gotBody = b
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_mitm_1","object":"response","model":"test-model","output":[],"usage":{"input_tokens":500,"output_tokens":25,"input_tokens_details":{"cached_tokens":40}}}`))
	}))
	t.Cleanup(tlsSrv.Close)

	// service.go currently opens builtin routes with Protocol "anthropic";
	// Codex MITM requests must still be detected as OpenAI from the path.
	rt, err := e.OpenRoute(ctx, RouteOptions{
		SessionID:  "mitm-openai-session",
		ProviderID: "prov-mitm-oai",
		Agent:      "codex",
		Protocol:   "anthropic",
		Model:      testModel,
		Tools:      true,
	})
	if err != nil {
		t.Fatalf("OpenRoute: %v", err)
	}
	if _, err := rt.BindURL(tlsSrv.URL, "openai"); err != nil {
		t.Fatalf("BindURL: %v", err)
	}
	origin, rootCA, _, ok := rt.MITMTarget()
	if !ok {
		t.Fatal("MITMTarget not available")
	}
	rootPEM, err := os.ReadFile(rootCA)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(rootPEM) {
		t.Fatal("invalid root CA")
	}
	u, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	hostport := tlsSrv.Listener.Addr().String()
	conn, _, status := proxyConnect(t, u.Host, hostport, "codebay-ctx", rt.token)
	if !strings.Contains(status, "200") {
		_ = conn.Close()
		t.Fatalf("CONNECT status=%q", status)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	tlsConn := tls.Client(conn, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12})
	if err := tlsConn.Handshake(); err != nil {
		_ = tlsConn.Close()
		t.Fatalf("handshake: %v", err)
	}
	tags := []string{"A", "B", "C", "D"}
	body := responsesBody("first prompt", testModel, tags, 80)
	start := time.Now().Add(-time.Second)
	inner := fmt.Sprintf("POST /v1/responses HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", hostport, len(body))
	if _, err := io.WriteString(tlsConn, inner+string(body)); err != nil {
		_ = tlsConn.Close()
		t.Fatalf("write inner: %v", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(tlsConn), &http.Request{Method: http.MethodPost})
	if err != nil {
		_ = tlsConn.Close()
		t.Fatalf("read inner response: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	_ = tlsConn.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("inner status=%d", resp.StatusCode)
	}
	mu.Lock()
	count := gotCount
	path := gotPath
	sent := append([]byte(nil), gotBody...)
	mu.Unlock()
	if count != 1 || path != "/v1/responses" {
		t.Fatalf("upstream count=%d path=%q", count, path)
	}
	if refs := refsIn(sent); len(refs) != 2 {
		t.Fatalf("Codex MITM responses folding refs=%d want 2", len(refs))
	}
	var root map[string]any
	if err := json.Unmarshal(sent, &root); err != nil {
		t.Fatalf("parse forwarded responses: %v", err)
	}
	items, _ := root["input"].([]any)
	outByCall := map[string]string{}
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["type"] == "function_call_output" {
			id, _ := m["call_id"].(string)
			out, _ := m["output"].(string)
			outByCall[id] = out
		}
	}
	for _, tag := range []string{"A", "B"} {
		if got := outByCall["resp-"+tag+"-1"]; !strings.HasPrefix(got, "[context-engine] Older tool output folded into ref=") {
			t.Fatalf("Codex MITM %s not folded: %q", tag, got[:min(len(got), 100)])
		}
	}
	for _, tag := range []string{"C", "D"} {
		if got := outByCall["resp-"+tag+"-1"]; got != longToolText(tag, 80) {
			t.Fatalf("Codex MITM recent %s modified", tag)
		}
	}
	waitUsage(t, e, usageQueryFor("mitm-openai-session", "prov-mitm-oai", start, time.Now().Add(time.Second)), 500, 25)
}
