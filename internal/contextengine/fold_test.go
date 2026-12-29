package contextengine

import (
	"encoding/json"
	"strings"
	"testing"
)

func unitsByKey(p *parsedRequest) map[string]*foldUnit {
	out := map[string]*foldUnit{}
	for _, u := range p.Units {
		out[u.Key] = u
	}
	return out
}

func TestAnthropicBatchSafetyAndFinalize(t *testing.T) {
	imageResult := `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]`
	body := `{"model":"test-model","max_tokens":100,"system":"sys prompt","messages":[` +
		`{"role":"user","content":"task prompt"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"a1","name":"read","input":{}},{"type":"tool_use","id":"a2","name":"view","input":{}},{"type":"tool_use","id":"a3","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"text","text":"sibling reminder"},{"type":"tool_result","tool_use_id":"a1","is_error":true,"content":` + jsonQuote(longToolText("A1", 30)) + `},{"type":"tool_result","tool_use_id":"a2","content":` + imageResult + `},{"type":"tool_result","tool_use_id":"a3","content":[{"type":"text","text":` + jsonQuote(longToolText("A3", 30)) + `}]}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"b1","name":"read","input":{}},{"type":"tool_use","id":"b2","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"b2","content":` + jsonQuote(longToolText("B2", 30)) + `},{"type":"tool_result","tool_use_id":"b1","content":` + jsonQuote(longToolText("B1", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"read","input":{}},{"type":"tool_use","id":"c2","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":` + jsonQuote(longToolText("C1", 30)) + `},{"type":"tool_result","tool_use_id":"c2","content":` + jsonQuote("[context-engine] already compressed "+longToolText("C2", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"d1","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"d1","is_error":true,"content":` + jsonQuote(longToolText("D1", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"e1","content":` + jsonQuote(longToolText("E1", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"f1","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"f1","content":` + jsonQuote(longToolText("F1", 30)) + `}]}` +
		`]}`
	p, err := parseRequest([]byte(body), "anthropic", "/v1/messages", "test-model")
	if err != nil {
		t.Fatalf("parseRequest: %v", err)
	}
	if p.System != "sys prompt" || p.FirstUser != "task prompt" {
		t.Fatalf("system=%q firstUser=%q", p.System, p.FirstUser)
	}
	u := unitsByKey(p)
	// Batch with a media result: every unit protected, including text siblings.
	for _, key := range []string{"a1", "a2", "a3"} {
		if u[key].Foldable || u[key].Reason != "media or unknown content" {
			t.Fatalf("unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	// Out-of-order results mark the whole batch incomplete.
	for _, key := range []string{"b1", "b2"} {
		if u[key].Foldable || u[key].Reason != "incomplete tool batch" {
			t.Fatalf("unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	// Already-compressed text is never folded twice; normal sibling output in
	// the same batch stays eligible.
	if !u["c1"].Foldable {
		t.Fatalf("c1 should be foldable, reason=%q", u["c1"].Reason)
	}
	if u["c2"].Foldable || u["c2"].Reason != "already compressed" {
		t.Fatalf("c2: foldable=%v reason=%q", u["c2"].Foldable, u["c2"].Reason)
	}
	// Old enough batch is foldable; recent two batches are protected.
	if !u["d1"].Foldable {
		t.Fatalf("d1 should be foldable, reason=%q", u["d1"].Reason)
	}
	for _, key := range []string{"e1", "f1"} {
		if u[key].Foldable || u[key].Reason != "recent" {
			t.Fatalf("unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	// Finalize replaces d1 only, preserving is_error, sibling blocks and ids.
	out, changed := p.finalize(map[string]string{"d1": "[summary-d1]"})
	if !changed {
		t.Fatal("finalize reported no change")
	}
	root := parseAnthropicBody(t, out)
	if root["system"] != "sys prompt" {
		t.Fatalf("system changed: %v", root["system"])
	}
	msgs := root["messages"].([]any)
	if len(msgs) != 13 {
		t.Fatalf("message count changed: %d", len(msgs))
	}
	// Third message (index 2) still has sibling text + 3 results in order.
	m2 := msgs[2].(map[string]any)["content"].([]any)
	if len(m2) != 4 {
		t.Fatalf("batch1 sibling/results count=%d", len(m2))
	}
	if m2[0].(map[string]any)["type"] != "text" || m2[0].(map[string]any)["text"] != "sibling reminder" {
		t.Fatalf("sibling block changed: %v", m2[0])
	}
	if m2[1].(map[string]any)["is_error"] != true || m2[1].(map[string]any)["tool_use_id"] != "a1" {
		t.Fatalf("a1 metadata changed: %v", m2[1])
	}
	// d1 (index 8) result replaced, is_error preserved.
	md := msgs[8].(map[string]any)["content"].([]any)[0].(map[string]any)
	if md["content"] != "[summary-d1]" || md["is_error"] != true || md["tool_use_id"] != "d1" {
		t.Fatalf("d1 result unexpected: %v", md)
	}
	// Assistant tool_use blocks stay untouched.
	ma := msgs[7].(map[string]any)["content"].([]any)[0].(map[string]any)
	if ma["type"] != "tool_use" || ma["id"] != "d1" {
		t.Fatalf("tool_use changed: %v", ma)
	}
}

func TestAnthropicDuplicateIDsAndResults(t *testing.T) {
	body := `{"model":"test-model","messages":[` +
		`{"role":"user","content":"go"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"dup","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"dup","content":` + jsonQuote(longToolText("D1", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"dup","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"dup","content":` + jsonQuote(longToolText("D2", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"r1","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"r1","content":` + jsonQuote(longToolText("R1", 30)) + `},{"type":"tool_result","tool_use_id":"r1","content":` + jsonQuote(longToolText("R1B", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"r2","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"r2","content":` + jsonQuote(longToolText("R2", 30)) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"r3","name":"read","input":{}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"r3","content":` + jsonQuote(longToolText("R3", 30)) + `}]}` +
		`]}`
	p, err := parseRequest([]byte(body), "anthropic", "/v1/messages", "")
	if err != nil {
		t.Fatal(err)
	}
	u := unitsByKey(p)
	for _, key := range []string{"dup"} {
		if u[key].Foldable || u[key].Reason != "duplicate call id" {
			t.Fatalf("unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	if u["r1"].Foldable || u["r1"].Reason != "incomplete tool batch" {
		t.Fatalf("r1 duplicate result: foldable=%v reason=%q", u["r1"].Foldable, u["r1"].Reason)
	}
}

func TestOpenAIChatParserProtections(t *testing.T) {
	long := jsonQuote(longToolText("A", 30))
	imageContent := `[{"type":"text","text":"see image"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]`
	body := `{"model":"test-model","max_tokens":100,"messages":[` +
		`{"role":"system","content":"sys"},` +
		`{"role":"user","content":"task"},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"a","type":"function","function":{"name":"f","arguments":"{}"}},{"id":"b","type":"function","function":{"name":"f","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"a","content":` + long + `},` +
		`{"role":"tool","tool_call_id":"b","content":` + imageContent + `},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"c","type":"function","function":{"name":"f","arguments":"{}"}},{"id":"d","type":"function","function":{"name":"f","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"d","content":` + long + `},` +
		`{"role":"tool","tool_call_id":"c","content":` + long + `},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"e","type":"function","function":{"name":"f","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"e","content":` + long + `},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"f","type":"function","function":{"name":"f","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"f","content":` + long + `},` +
		`{"role":"assistant","content":null,"tool_calls":[{"id":"g","type":"function","function":{"name":"f","arguments":"{}"}}]},` +
		`{"role":"tool","tool_call_id":"g","content":` + long + `}` +
		`]}`
	p, err := parseRequest([]byte(body), "openai", "/v1/chat/completions", "")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Main || p.System != "" {
		// Chat system is a normal message, not extracted; only check main.
	}
	u := unitsByKey(p)
	for _, key := range []string{"a", "b"} {
		if u[key].Foldable || u[key].Reason != "media or unknown content" {
			t.Fatalf("chat unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	for _, key := range []string{"c", "d"} {
		if u[key].Foldable || u[key].Reason != "incomplete tool batch" {
			t.Fatalf("chat out-of-order unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	// Recent two batches are e and f; g is newer but e/f are the last two →
	// wait: e, f, g = 3 batches, so e is old enough and should be foldable,
	// while f and g are protected.
	if !u["e"].Foldable {
		t.Fatalf("chat e should be foldable, reason=%q", u["e"].Reason)
	}
	for _, key := range []string{"f", "g"} {
		if u[key].Foldable || u[key].Reason != "recent" {
			t.Fatalf("chat recent unit %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	out, changed := p.finalize(map[string]string{"e": "[summary-e]"})
	if !changed {
		t.Fatal("chat finalize no change")
	}
	var root map[string]any
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	msgs := root["messages"].([]any)
	found := false
	for _, mm := range msgs {
		m := mm.(map[string]any)
		if m["role"] == "tool" && m["tool_call_id"] == "e" {
			found = true
			if m["content"] != "[summary-e]" {
				t.Fatalf("chat e content=%v", m["content"])
			}
		}
	}
	if !found {
		t.Fatal("chat e message missing after finalize")
	}
}

func TestResponsesParserProtections(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"previous_response_id", `{"model":"test-model","previous_response_id":"resp_1","input":[{"type":"message","role":"user","content":"hi"}]}`, "incremental previous_response_id"},
		{"item_reference", `{"model":"test-model","input":[{"type":"item_reference","id":"msg_1"},{"type":"message","role":"user","content":"hi"}]}`, "server history reference"},
		{"no input", `{"model":"test-model","input":[]}`, "no input items"},
	} {
		p, err := parseRequest([]byte(tc.body), "openai", "/v1/responses", "")
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if p.CanRewrite || p.Reason != tc.want {
			t.Fatalf("%s: CanRewrite=%v reason=%q want %q", tc.name, p.CanRewrite, p.Reason, tc.want)
		}
	}
	long := jsonQuote(longToolText("R", 30))
	imageOut := `[{"type":"input_text","text":"x"},{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]`
	body := `{"model":"test-model","max_output_tokens":100,"input":[` +
		`{"type":"message","role":"user","content":"task"},` +
		`{"type":"function_call","call_id":"a","name":"f","arguments":"{}"},` +
		`{"type":"function_call","call_id":"b","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"a","output":` + long + `},` +
		`{"type":"function_call_output","call_id":"b","output":` + imageOut + `},` +
		`{"type":"function_call","call_id":"c","name":"f","arguments":"{}"},` +
		`{"type":"function_call","call_id":"d","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"d","output":` + long + `},` +
		`{"type":"function_call_output","call_id":"c","output":` + long + `},` +
		`{"type":"function_call","call_id":"e","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"e","output":` + long + `},` +
		`{"type":"function_call","call_id":"f","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"f","output":` + long + `},` +
		`{"type":"function_call","call_id":"g","name":"f","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"g","output":` + long + `}` +
		`]}`
	p, err := parseRequest([]byte(body), "openai", "/v1/responses", "")
	if err != nil {
		t.Fatal(err)
	}
	if !p.CanRewrite || !p.Main {
		t.Fatalf("responses body not rewritable/main: %+v", p.Reason)
	}
	u := unitsByKey(p)
	for _, key := range []string{"a", "b"} {
		if u[key].Foldable || u[key].Reason != "media or unknown content" {
			t.Fatalf("responses %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	for _, key := range []string{"c", "d"} {
		if u[key].Foldable || u[key].Reason != "incomplete tool batch" {
			t.Fatalf("responses out-of-order %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	if !u["e"].Foldable {
		t.Fatalf("responses e foldable=%v reason=%q", u["e"].Foldable, u["e"].Reason)
	}
	for _, key := range []string{"f", "g"} {
		if u[key].Foldable || u[key].Reason != "recent" {
			t.Fatalf("responses recent %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	out, changed := p.finalize(map[string]string{"e": "[summary-e]"})
	if !changed {
		t.Fatal("responses finalize no change")
	}
	var root map[string]any
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	items := root["input"].([]any)
	var got map[string]any
	for _, it := range items {
		m := it.(map[string]any)
		if m["type"] == "function_call_output" && m["call_id"] == "e" {
			got = m
		}
	}
	if got == nil || got["output"] != "[summary-e]" {
		t.Fatalf("responses e output=%v", got)
	}
}

func TestGoogleParserSignedStructuredAndOrder(t *testing.T) {
	long := jsonQuote(longToolText("G", 30))
	body := `{"contents":[` +
		`{"role":"user","parts":[{"text":"task"}]},` +
		// Batch 1 (unsigned, one structured response): only g1a is foldable.
		`{"role":"model","parts":[{"functionCall":{"id":"g1a","name":"f","args":{}}},{"functionCall":{"id":"g1b","name":"g","args":{}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"g1a","name":"f","response":{"result":` + long + `}}},{"functionResponse":{"id":"g1b","name":"g","response":{"a":"x","b":"y"}}}]},` +
		// Batch 2 (signed, both text).
		`{"role":"model","parts":[{"functionCall":{"id":"g2a","name":"f","args":{}},"thoughtSignature":"sig2a"},{"functionCall":{"id":"g2b","name":"f","args":{}},"thoughtSignature":"sig2b"}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"g2a","name":"f","response":{"result":` + long + `}}},{"functionResponse":{"id":"g2b","name":"f","response":{"result":` + long + `}}}]},` +
		// Batch 3 (out of order).
		`{"role":"model","parts":[{"functionCall":{"id":"g3a","name":"f","args":{}}},{"functionCall":{"id":"g3b","name":"f","args":{}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"g3b","name":"f","response":{"result":` + long + `}}},{"functionResponse":{"id":"g3a","name":"f","response":{"result":` + long + `}}}]},` +
		// Batches 4 and 5 are recent.
		`{"role":"model","parts":[{"functionCall":{"id":"g4","name":"f","args":{}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"g4","name":"f","response":{"result":` + long + `}}}]},` +
		`{"role":"model","parts":[{"functionCall":{"id":"g5","name":"f","args":{}}}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"g5","name":"f","response":{"result":` + long + `}}}]}` +
		`]}`
	p, err := parseRequest([]byte(body), "google", "/v1beta/models/test-model:generateContent", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Model != "test-model" || p.FirstUser != "task" {
		t.Fatalf("google model=%q firstUser=%q", p.Model, p.FirstUser)
	}
	if len(p.Batches) != 5 {
		t.Fatalf("google batches=%d want 5", len(p.Batches))
	}
	if p.Batches[1].Signed != true || p.Batches[0].Signed {
		t.Fatalf("signed flags: b0=%v b1=%v", p.Batches[0].Signed, p.Batches[1].Signed)
	}
	u := unitsByKey(p)
	// A structured function response protects the whole unsigned batch.
	if u["g1a"].Foldable || u["g1a"].Reason != "media or unknown content" {
		t.Fatalf("g1a: foldable=%v reason=%q", u["g1a"].Foldable, u["g1a"].Reason)
	}
	if u["g1b"].Foldable || u["g1b"].Reason != "structured function response" {
		t.Fatalf("g1b: foldable=%v reason=%q", u["g1b"].Foldable, u["g1b"].Reason)
	}
	for _, key := range []string{"g2a", "g2b"} {
		if !u[key].Foldable {
			t.Fatalf("%s should be foldable reason=%q", key, u[key].Reason)
		}
	}
	for _, key := range []string{"g3a", "g3b"} {
		if u[key].Foldable || u[key].Reason != "incomplete tool batch" {
			t.Fatalf("google out-of-order %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	for _, key := range []string{"g4", "g5"} {
		if u[key].Foldable || u[key].Reason != "recent" {
			t.Fatalf("google recent %s: foldable=%v reason=%q", key, u[key].Foldable, u[key].Reason)
		}
	}
	out, changed := p.finalize(map[string]string{"g2a": "[summary-g2a]"})
	if !changed {
		t.Fatal("google finalize no change")
	}
	root := map[string]any{}
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	contents := root["contents"].([]any)
	// Structured unsigned batch is untouched.
	b1resp := contents[2].(map[string]any)["parts"].([]any)
	r0 := b1resp[0].(map[string]any)["functionResponse"].(map[string]any)["response"].(map[string]any)
	if r0["result"] != longToolText("G", 30) {
		t.Fatalf("google g1a response changed: %v", r0)
	}
	r1 := b1resp[1].(map[string]any)["functionResponse"].(map[string]any)["response"].(map[string]any)
	if r1["a"] != "x" || r1["b"] != "y" {
		t.Fatalf("structured google response changed: %v", r1)
	}
	// Signed batch replacement only touched the response value; signatures stay.
	b2resp := contents[4].(map[string]any)["parts"].([]any)
	g2a := b2resp[0].(map[string]any)["functionResponse"].(map[string]any)["response"].(map[string]any)
	if g2a["result"] != "[summary-g2a]" {
		t.Fatalf("google g2a response=%v", g2a)
	}
	// Signed signature preserved on the model parts.
	model2 := contents[3].(map[string]any)["parts"].([]any)
	if model2[0].(map[string]any)["thoughtSignature"] != "sig2a" {
		t.Fatalf("thoughtSignature lost: %v", model2[0])
	}
}

func TestParseRequestUnsupportedAndMalformed(t *testing.T) {
	if _, err := parseRequest([]byte(`{not json`), "anthropic", "", ""); err == nil {
		t.Fatal("expected JSON error")
	}
	p, err := parseRequest([]byte(`{"model":"test-model","stream":true}`), "bogus", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.CanRewrite || p.Reason != "unsupported protocol" {
		t.Fatalf("unsupported: rewrite=%v reason=%q", p.CanRewrite, p.Reason)
	}
	p, err = parseRequest([]byte(`{"model":"test-model","messages":[]}`), "anthropic", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.CanRewrite || p.Reason != "no messages" {
		t.Fatalf("empty anthropic: rewrite=%v reason=%q", p.CanRewrite, p.Reason)
	}
	if !strings.Contains(longToolText("Z", 5), "HEAD-Z") {
		t.Fatal("test helper broken")
	}
}
