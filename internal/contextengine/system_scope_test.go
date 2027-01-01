package contextengine

import (
	"bytes"
	"strings"
	"testing"
)

func TestSystemScopeCanonical(t *testing.T) {
	for _, tc := range []struct {
		name, protocol, path, baseline, equivalent string
		changes                                    []string
	}{
		{"chat", "openai", "/v1/chat/completions",
			`{"messages":[{"role":"system","content":[{"type":"text","text":"A"}]},{"role":"developer","content":"B"},{"role":"user","content":"same"}]}`,
			`{"temperature":0.3,"messages":[{"content":[{"text":"A","type":"text"}],"role":"system","id":"transport-only"},{"content":"B","role":"developer"},{"content":"same","role":"user"},{"role":"assistant","content":"new"}]}`,
			[]string{
				`{"messages":[{"role":"system","content":[{"type":"text","text":"changed"}]},{"role":"developer","content":"B"},{"role":"user","content":"same"}]}`,
				`{"messages":[{"role":"system","content":[{"type":"text","text":"A"}]},{"role":"developer","content":"changed"},{"role":"user","content":"same"}]}`,
				`{"messages":[{"role":"developer","content":"B"},{"role":"system","content":[{"type":"text","text":"A"}]},{"role":"user","content":"same"}]}`,
			}},
		{"responses", "openai", "/v1/responses",
			`{"instructions":"A","input":[{"role":"developer","content":[{"type":"input_text","text":"B"}]},{"type":"message","role":"user","content":"same"}]}`,
			`{"metadata":{"unrelated":"true"},"input":[{"status":"completed","type":"message","id":"transient","content":[{"text":"B","type":"input_text"}],"role":"developer"},{"type":"message","role":"user","content":"same"}],"instructions":"A"}`,
			[]string{
				`{"instructions":"changed","input":[{"role":"developer","content":[{"type":"input_text","text":"B"}]},{"type":"message","role":"user","content":"same"}]}`,
				`{"instructions":"A","input":[{"role":"developer","content":[{"type":"input_text","text":"changed"}]},{"type":"message","role":"user","content":"same"}]}`,
				`{"instructions":"A","input":[{"role":"system","content":[{"type":"input_text","text":"B"}]},{"type":"message","role":"user","content":"same"}]}`,
			}},
		{"google", "google", "/generateContent",
			`{"systemInstruction":{"role":"user","parts":[{"text":"A"},{"text":"B"}]},"contents":[{"role":"user","parts":[{"text":"same"}]}]}`,
			`{"generationConfig":{"temperature":0.1},"contents":[{"parts":[{"text":"same"}],"role":"user"}],"system_instruction":{"parts":[{"text":"A"},{"text":"B"}],"role":"user"}}`,
			[]string{
				`{"systemInstruction":{"role":"user","parts":[{"text":"changed"},{"text":"B"}]},"contents":[{"role":"user","parts":[{"text":"same"}]}]}`,
				`{"systemInstruction":{"role":"user","parts":[{"text":"B"},{"text":"A"}]},"contents":[{"role":"user","parts":[{"text":"same"}]}]}`,
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := func(raw string) *parsedRequest {
				t.Helper()
				p, err := parseRequest([]byte(raw), tc.protocol, tc.path, testModel)
				if err != nil || !p.CanRewrite || p.FirstUser != "same" {
					t.Fatalf("parse: %v %#v", err, p)
				}
				got, changed := p.finalize(nil)
				if changed || !bytes.Equal(got, []byte(raw)) {
					t.Fatal("unfolded request must remain byte identical")
				}
				return p
			}
			a, b := parse(tc.baseline), parse(tc.equivalent)
			if a.System == "" || a.System != b.System {
				t.Fatalf("equivalent scope changed: %q vs %q", a.System, b.System)
			}
			for _, change := range tc.changes {
				if a.System == parse(change).System {
					t.Fatal("system instruction change did not change scope")
				}
			}
		})
	}
}

func TestSystemScopeRouteIsolation(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "system-scope", 4000)
	body := func(system, history string) []byte {
		return marshalJSON(map[string]any{"model": testModel, "messages": []any{
			map[string]any{"role": "system", "content": system},
			map[string]any{"role": "user", "content": "same first user"},
			map[string]any{"role": "assistant", "content": history},
			map[string]any{"role": "user", "content": "same latest"},
		}})
	}
	prepare := func(raw []byte) *prepareResult {
		return rt.prepare(raw, "openai", "/v1/chat/completions", testModel, "scope")
	}
	a := body("instruction A", strings.Repeat("OLD_ONLY ", 4000))
	first := prepare(a)
	refs := refsIn(first.Body)
	if !first.Changed || len(refs) == 0 || first.Conversation == "" || !bytes.Contains(first.Body, []byte("instruction A")) {
		t.Fatalf("missing fold: %+v", first)
	}
	if got, bad := rt.toolRead(marshalJSON(map[string]any{"ref": refs[0]})); bad || !strings.Contains(got, "OLD_ONLY") {
		t.Fatal("old ref unavailable in originating scope")
	}
	same := prepare(a)
	if same.Conversation != first.Conversation {
		t.Fatal("unchanged scope changed route")
	}
	changed := prepare(body("instruction B", strings.Repeat("NEW_ONLY ", 4000)))
	if changed.Conversation == "" || changed.Conversation == first.Conversation || !changed.Changed || !bytes.Contains(changed.Body, []byte("instruction B")) {
		t.Fatal("new instruction did not isolate conversation")
	}
	if got, bad := rt.toolRead(marshalJSON(map[string]any{"ref": refs[0]})); !bad {
		t.Fatalf("old ref accessible in different scope: %.80s", got)
	}
}

func TestSystemScopeLegacy(t *testing.T) {
	for _, tc := range []struct{ protocol, path, body, schema string }{
		{"anthropic", "/messages", `{"model":"test-model","system":"legacy","messages":[{"role":"user","content":"same"}]}`, "legacy"},
		{"openai", "/chat/completions", `{"messages":[{"role":"user","content":"same"}]}`, ""},
		{"openai", "/responses", `{"input":[{"type":"message","role":"user","content":"same"}]}`, ""},
		{"google", "/generateContent", `{"contents":[{"role":"user","parts":[{"text":"same"}]}]}`, ""},
		{"openai", "/chat/completions", `{"model":"side-worker","messages":[{"role":"system","content":"aux"}]}`, ""},
	} {
		p, err := parseRequest([]byte(tc.body), tc.protocol, tc.path, testModel)
		if err != nil || p.System != tc.schema {
			t.Fatalf("legacy scope changed: %v %#v", err, p)
		}
	}
}

// Exact originals can intentionally deduplicate across scopes, but a model's
// contextual range synthesis must never be reused under another instruction.
func TestSystemScopeSameOriginalsDoNotReuseSynthesis(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "same-originals", 32000)
	raw := func(system string) []byte {
		return marshalJSON(map[string]any{"model": testModel, "messages": []any{
			map[string]any{"role": "system", "content": system},
			map[string]any{"role": "user", "content": strings.Repeat("first ", 800)},
			map[string]any{"role": "assistant", "content": strings.Repeat("second ", 800)},
			map[string]any{"role": "user", "content": strings.Repeat("third ", 800)},
			map[string]any{"role": "user", "content": "latest"},
		}})
	}
	prepare := func(system string) *prepareResult {
		return rt.prepare(raw(system), "openai", "/v1/chat/completions", testModel, "same")
	}
	before := prepare("scope-A")
	refs := rt.statusSnapshot().VisibleRefs
	if len(refs) < 2 {
		t.Fatalf("expected candidates, got %v", refs)
	}
	const synthesis = "SCOPE_A_PRIVATE_SYNTHESIS"
	if out, bad := rt.toolCompress(marshalJSON(map[string]any{"refs": refs[:2], "summary": synthesis})); bad {
		t.Fatalf("compress: %s", out)
	}
	if out := prepare("scope-A"); !bytes.Contains(out.Body, []byte(synthesis)) {
		t.Fatal("origin scope lost synthesis")
	}
	after := prepare("scope-B")
	if after.Conversation == before.Conversation || bytes.Contains(after.Body, []byte(synthesis)) {
		t.Fatal("cross-scope synthesis reuse")
	}
	if out, bad := rt.toolSearch(marshalJSON(map[string]any{"query": synthesis})); !bad && strings.Contains(out, synthesis) {
		// The search reply can echo its own query; only a returned reference hit
		// would indicate that another scope's synthesis was indexed as content.
		if strings.Contains(out, refs[0]) || strings.Contains(out, refs[1]) {
			t.Fatal("cross-scope synthesis indexed as original")
		}
	}
}
