package contextengine

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

const cloudCodePath = "/v1internal:streamGenerateContent"

// Shape verified from the actual native AGY ACP against a local Cloud Code
// simulator: model and requestType are on the envelope, contents, tools,
// generationConfig, systemInstruction and sessionId are in request.
func cloudCodeBody(t *testing.T, kind, system string) []byte {
	t.Helper()
	var inner map[string]json.RawMessage
	if err := json.Unmarshal(googleRequestBody("fixture task", testModel), &inner); err != nil {
		t.Fatal(err)
	}
	delete(inner, "model")
	inner["systemInstruction"] = marshalJSON(map[string]any{"parts": []any{map[string]any{"text": system}}})
	inner["tools"] = json.RawMessage(`[{"functionDeclarations":[{"name":"context_read"}]}]`)
	inner["labels"] = json.RawMessage(`{"purpose":"synthetic"}`)
	inner["sessionId"] = json.RawMessage(`"fixture-session"`)
	inner["unknownNested"] = json.RawMessage(`[1,{"keep":true}]`)
	return marshalJSON(map[string]any{"project": "fixture-project", "requestId": "fixture-request", "model": testModel, "userAgent": "fixture-client", "requestType": kind, "unknownOuter": map[string]any{"keep": "unchanged"}, "request": inner})
}

func cloudCodeNested(t *testing.T, body []byte) (map[string]json.RawMessage, map[string]json.RawMessage) {
	t.Helper()
	var outer, inner map[string]json.RawMessage
	if err := json.Unmarshal(body, &outer); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(outer["request"], &inner); err != nil {
		t.Fatal(err)
	}
	return outer, inner
}

func TestGoogleCloudCodeEnvelopeFoldAndUsage(t *testing.T) {
	ctx := contextWithTimeout(t)
	e := newTestEngine(t, "", 0)
	up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		outer, _ := cloudCodeNested(t, body)
		w.Header().Set("Content-Type", "text/event-stream")
		if rawString(outer, "requestType") == "checkpoint" {
			_, _ = w.Write([]byte("data: {\"response\":{\"usageMetadata\":{\"promptTokenCount\":19,\"candidatesTokenCount\":8}}}\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"fixture\"}]}}],\"usageMetadata\":{\"promptTokenCount\":300,\"candidatesTokenCount\":20,\"thoughtsTokenCount\":5,\"cachedContentTokenCount\":10}}}\n\n"))
	})
	rt, err := e.OpenRoute(ctx, RouteOptions{SessionID: "fixture-google-cloud", ProviderID: "fixture-provider", Agent: "antigravity", Protocol: "google", Model: testModel, Tools: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := rt.BindURL(up.srv.URL, "google")
	if err != nil {
		t.Fatal(err)
	}
	original := cloudCodeBody(t, "agent", "synthetic role policy")
	beforeOuter, beforeInner := cloudCodeNested(t, original)
	start := time.Now().Add(-time.Second)
	resp, _ := doRequest(t, nil, http.MethodPost, base+cloudCodePath, original, map[string]string{"x-request-id": "fixture-agent"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("native envelope status=%d", resp.StatusCode)
	}
	sent := up.last().Body
	afterOuter, afterInner := cloudCodeNested(t, sent)
	if _, exists := afterOuter["contents"]; exists {
		t.Fatal("nested contents incorrectly moved to envelope root")
	}
	delete(beforeOuter, "request")
	delete(afterOuter, "request")
	if !reflect.DeepEqual(beforeOuter, afterOuter) {
		t.Fatal("native wrapper fields changed")
	}
	beforeContents := beforeInner["contents"]
	afterContents := afterInner["contents"]
	delete(beforeInner, "contents")
	delete(afterInner, "contents")
	if !reflect.DeepEqual(beforeInner, afterInner) {
		t.Fatal("nested metadata fields changed")
	}
	if bytes.Equal(beforeContents, afterContents) {
		t.Fatal("native nested history was not folded")
	}
	beforeFlat := marshalJSON(map[string]json.RawMessage{"contents": beforeContents})
	afterFlat := marshalJSON(map[string]json.RawMessage{"contents": afterContents})
	sigsBefore, sigsAfter := googleSignatures(t, beforeFlat), googleSignatures(t, afterFlat)
	if !reflect.DeepEqual(sigsBefore, sigsAfter) {
		t.Fatal("thought signatures changed")
	}
	responses := googleResponsesByID(t, afterFlat)
	for _, key := range []string{"gb1", "gc1", "gc2"} {
		v, _ := responses[key]["result"].(string)
		if !strings.HasPrefix(v, "[context-engine] Older tool output folded into ref=") {
			t.Fatalf("eligible batch %s not folded", key)
		}
	}
	for _, key := range []string{"ga1", "ga2", "ge1", "gf1"} {
		if !reflect.DeepEqual(responses[key], googleResponsesByID(t, beforeFlat)[key]) {
			t.Fatalf("protected batch %s changed", key)
		}
	}
	reading := waitUsage(t, e, usageQueryFor("fixture-google-cloud", "fixture-provider", start, time.Now().Add(time.Second)), 300, 25)
	if reading.Window != 4000 || reading.ProxyUsage != "measured" || reading.Folds == 0 || reading.Reason == "unsupported_request" {
		t.Fatalf("native envelope status=%+v", reading)
	}
	checkpoint := cloudCodeBody(t, "checkpoint", "auxiliary")
	resp, _ = doRequest(t, nil, http.MethodPost, base+cloudCodePath, checkpoint, map[string]string{"x-request-id": "fixture-checkpoint"})
	if resp.StatusCode != http.StatusOK || !bytes.Equal(up.last().Body, checkpoint) {
		t.Fatal("same-model checkpoint was changed")
	}
	// An auxiliary checkpoint must not supersede main-turn usage.
	reading = waitUsage(t, e, usageQueryFor("fixture-google-cloud", "fixture-provider", start, time.Now().Add(time.Second)), 300, 25)
	if reading.Window != 4000 || reading.Input != 300 || reading.Output != 25 || reading.Folds == 0 {
		t.Fatalf("checkpoint changed main reading=%+v", reading)
	}
}

func TestGoogleCloudCodeEnvelopeStrictScope(t *testing.T) {
	raw := cloudCodeBody(t, "agent", "policy one")
	p, err := parseGoogle(raw, cloudCodePath, testModel)
	if err != nil || !p.CanRewrite || !p.Main || p.FirstUser != "fixture task" || p.Model != testModel || requestMaxOutput("google", p.Root) != 100 {
		t.Fatalf("native parsed metadata invalid: %v", err)
	}
	same, err := parseGoogle(raw, "/v1internal:generateContent", testModel)
	if err != nil || same.System != p.System {
		t.Fatal("native stream and nonstream scope changed")
	}
	changed, err := parseGoogle(cloudCodeBody(t, "agent", "policy two"), cloudCodePath, testModel)
	if err != nil || changed.System == p.System {
		t.Fatal("nested system scope not isolated")
	}
	outer, inner := cloudCodeNested(t, raw)
	inner["sessionId"] = json.RawMessage(`"different-fixture"`)
	outer["request"] = marshalJSON(inner)
	changed, err = parseGoogle(marshalJSON(outer), cloudCodePath, testModel)
	if err != nil || changed.System == p.System {
		t.Fatal("native session scope not isolated")
	}
	if body, changed := p.finalize(nil); changed || !bytes.Equal(body, raw) {
		t.Fatal("unmodified request was reserialized")
	}
	for _, tc := range []struct{ name, path, body string }{
		{"non-native-path", "/v1beta/models/test-model:generateContent", string(raw)},
		{"ambiguous-flat", cloudCodePath, `{"model":"test-model","requestType":"agent","contents":[{}],"request":{"contents":[{}]}}`},
		{"duplicate-request", cloudCodePath, `{"model":"test-model","requestType":"agent","request":{"contents":[{}]},"request":{"contents":[{}]}}`},
		{"duplicate-contents", cloudCodePath, `{"model":"test-model","requestType":"agent","request":{"contents":[{}],"contents":[{}]}}`},
		{"nested-model", cloudCodePath, `{"model":"test-model","requestType":"agent","request":{"model":"another-model","contents":[{}]}}`},
		{"unknown-type", cloudCodePath, `{"model":"test-model","requestType":"unknown","request":{"contents":[{}]}}`},
		{"missing-type", cloudCodePath, `{"model":"test-model","request":{"contents":[{}]}}`},
		{"missing-model", cloudCodePath, `{"requestType":"agent","request":{"contents":[{}]}}`},
		{"null-request", cloudCodePath, `{"model":"test-model","requestType":"agent","request":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := parseGoogle([]byte(tc.body), tc.path, testModel)
			if err != nil || p.CanRewrite {
				t.Fatalf("ambiguous request not protected: %v", err)
			}
			if (tc.name == "duplicate-request" || tc.name == "unknown-type" || tc.name == "missing-type" || tc.name == "missing-model") && p.Main {
				t.Fatal("unknown native request type occupied main meter")
			}
			if out, changed := p.finalize(map[string]string{"fixture": "unsafe"}); changed || len(out) != 0 {
				t.Fatal("ambiguous request rewritten")
			}
		})
	}
}

func TestGoogleCloudCodeToolIdentitySafety(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(callA, callB, responseA, responseB map[string]any)
		blocked bool
	}{
		{"unknown-explicit-id", func(_, _, a, _ map[string]any) { a["functionResponse"].(map[string]any)["id"] = "unrecognized-id" }, true},
		{"id-name-conflict", func(_, _, a, _ map[string]any) { a["functionResponse"].(map[string]any)["name"] = "another_tool" }, true},
		{"response-thought-signature", func(_, _, a, _ map[string]any) { a["thoughtSignature"] = "response-side-signature" }, true},
		{"nested-response-thought-signature", func(_, _, a, _ map[string]any) {
			a["functionResponse"].(map[string]any)["thought_signature"] = "response-side-signature"
		}, true},
		{"no-id-use-name-in-order", func(c1, c2, r1, r2 map[string]any) {
			delete(c1["functionCall"].(map[string]any), "id")
			delete(c2["functionCall"].(map[string]any), "id")
			delete(r1["functionResponse"].(map[string]any), "id")
			delete(r2["functionResponse"].(map[string]any), "id")
		}, false},
		{"known-id-then-no-id", func(_, _, _, b map[string]any) { delete(b["functionResponse"].(map[string]any), "id") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var outer map[string]any
			if err := json.Unmarshal(cloudCodeBody(t, "agent", "fixture system"), &outer); err != nil {
				t.Fatal(err)
			}
			inner := outer["request"].(map[string]any)
			contents := inner["contents"].([]any)
			// Signed old batch C (the last two tool batches are E and F).
			modelParts := contents[5].(map[string]any)["parts"].([]any)
			responseParts := contents[6].(map[string]any)["parts"].([]any)
			tc.change(modelParts[0].(map[string]any), modelParts[1].(map[string]any), responseParts[0].(map[string]any), responseParts[1].(map[string]any))
			raw := marshalJSON(outer)
			p, err := parseGoogle(raw, cloudCodePath, testModel)
			if err != nil || !p.CanRewrite || !p.Main {
				t.Fatalf("native parser failed: %v", err)
			}
			u := unitsByKey(p)
			if !u["gb1"].Foldable {
				t.Fatal("unrelated safe old batch lost")
			}
			if tc.blocked {
				for _, key := range []string{"gc1", "gc2"} {
					if u[key] != nil && u[key].Foldable {
						t.Fatalf("ambiguous/signed response %s is foldable", key)
					}
				}
				if out, changed := p.finalize(map[string]string{"gc1": "unsafe", "gc2": "unsafe"}); changed || !bytes.Equal(out, raw) {
					t.Fatal("protected batch modified")
				}
			} else {
				// For clients omitting ids, the parser uses deterministic per-batch
				// keys; mixed explicit/implicit ids must not consume an answered call.
				keys := []string{"gc1", "gc2"}
				if tc.name == "no-id-use-name-in-order" {
					keys = []string{"g:3:0:f", "g:3:1:f"}
				}
				for _, key := range keys {
					if u[key] == nil || !u[key].Foldable {
						t.Fatalf("ordered unambiguous response %s not foldable", key)
					}
				}
			}
		})
	}
}

func TestGoogleCloudCodeExplicitAgentOverridesWorkerName(t *testing.T) {
	outer, _ := cloudCodeNested(t, cloudCodeBody(t, "agent", "fixture"))
	outer["model"] = json.RawMessage(`"gemini-fixture-worker"`)
	p, err := parseGoogle(marshalJSON(outer), cloudCodePath, testModel)
	if err != nil || !p.Main || !p.CanRewrite {
		t.Fatal("explicit native agent classified as auxiliary by name")
	}
	direct := googleRequestBody("fixture", "gemini-fixture-worker")
	p, err = parseGoogle(direct, "/v1beta/models/gemini-fixture-worker:generateContent", testModel)
	if err != nil || p.Main {
		t.Fatal("direct API worker classification changed")
	}
}
