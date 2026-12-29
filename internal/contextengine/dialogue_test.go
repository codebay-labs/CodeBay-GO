package contextengine

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func historyRoute(t *testing.T, e *Engine, id string, window int) *Route {
	t.Helper()
	rt, err := e.OpenRoute(contextWithTimeout(t), RouteOptions{SessionID: id, ProviderID: "p", Model: testModel, Tools: true, Window: window, MaxOutput: 100})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func TestDialogueMillionRecovery(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "long", 32000)
	text := strings.Repeat("word", 1000000) + "最终决定"
	body := anthropicBody(text, testModel, nil)
	res := rt.prepare(body, "anthropic", "/v1/messages", testModel, "long")
	t.Logf("input estimate %d -> %d, budget %d", EstimateTokens(string(body)), res.EstTokens, res.Budget)
	if !res.Changed || res.OverBudget || !bytes.Contains(res.Body, []byte("please continue")) || !bytes.Contains(res.Body, []byte("You are a test assistant")) {
		t.Fatal("history budget or protected prompt")
	}
	refs := refsIn(res.Body)
	if len(refs) != 1 {
		t.Fatal(refs)
	}
	row, ok, err := e.store.getContent(refs[0], "long")
	if !ok || err != nil || row.Raw != text {
		t.Fatal("original missing", err)
	}
	got, bad := rt.toolRead(marshalJSON(map[string]any{"ref": refs[0], "char_offset": 4000001}))
	if bad || !strings.Contains(got, "最终决定") {
		t.Fatal("long-line recovery failed")
	}
}

func TestDialogueProtocols(t *testing.T) {
	e := newTestEngine(t, "", 0)
	for _, tc := range []struct{ protocol, path, field, content, role string }{
		{"anthropic", "/messages", "messages", "content", "assistant"},
		{"openai", "/chat/completions", "messages", "content", "assistant"},
		{"openai", "/responses", "input", "content", "assistant"},
		{"google", "/generateContent", "contents", "parts", "model"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rt := historyRoute(t, e, tc.path, 4000)
			msg := func(role, text string) map[string]any {
				block := map[string]any{"text": text}
				if tc.protocol != "google" {
					block["type"] = "text"
				}
				return map[string]any{"role": role, tc.content: []any{block}}
			}
			protected := msg(tc.role, "protected")
			protected[tc.content].([]any)[0].(map[string]any)["thoughtSignature"] = "sig"
			raw := marshalJSON(map[string]any{"model": testModel, tc.field: []any{msg("user", strings.Repeat("a", 18000)), msg(tc.role, strings.Repeat("b", 15000)), protected, msg("user", "latest")}})
			res := rt.prepare(raw, tc.protocol, tc.path, testModel, "first")
			if !res.Changed || res.OverBudget || len(refsIn(res.Body)) != 2 || !bytes.Contains(res.Body, []byte("latest")) || !bytes.Contains(res.Body, []byte("sig")) {
				t.Fatalf("changed=%v refs=%v reason=%s", res.Changed, refsIn(res.Body), res.Reason)
			}
		})
	}
}

func TestDialogueProactiveMerge(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "proactive", 32000)
	raw := marshalJSON(map[string]any{"model": testModel, "messages": []any{
		map[string]any{"role": "user", "content": strings.Repeat("first ", 800)},
		map[string]any{"role": "assistant", "content": strings.Repeat("second ", 800)},
		map[string]any{"role": "user", "content": strings.Repeat("third ", 800)},
		map[string]any{"role": "user", "content": "latest"},
	}})
	send := func() *prepareResult { return rt.prepare(raw, "anthropic", "/messages", testModel, "p") }
	if send().Changed || e.store.countContents("proactive") != 0 {
		t.Fatal("premature rewrite")
	}
	refs := rt.statusSnapshot().VisibleRefs
	if len(refs) != 3 {
		t.Fatal(refs)
	}
	if hit, bad := rt.toolSearch(marshalJSON(map[string]any{"query": "second"})); bad || !strings.Contains(hit, refs[1]) {
		t.Fatal("visible search missed candidate")
	}
	compress := func(ids []string, text string) bool {
		out, bad := rt.toolCompress(marshalJSON(map[string]any{"refs": ids, "summary": text}))
		t.Log(out)
		return !bad
	}
	if !compress(refs[:2], "decision one") || !bytes.Contains(send().Body, []byte("decision one")) {
		t.Fatal("proactive summary missing")
	}
	if compress(refs[1:], "partial") {
		t.Fatal("partial overlap")
	}
	if !compress(refs, "merged decision") || !bytes.Contains(send().Body, []byte("merged decision")) {
		t.Fatal("merged summary missing")
	}
	if hit, bad := rt.toolSearch(marshalJSON(map[string]any{"query": "merged decision"})); bad || !strings.Contains(hit, refs[0]) {
		t.Fatal("range summary search failed")
	}
	if e.store.countContents("proactive") != 3 {
		t.Fatal("missing originals")
	}
	edited := bytes.Replace(raw, []byte("second"), []byte("edited"), 1)
	if bytes.Contains(rt.prepare(edited, "anthropic", "/messages", testModel, "edited").Body, []byte("merged decision")) {
		t.Fatal("stale synthesis")
	}
}

func TestDialogueQuotaRetryAndCalibration(t *testing.T) {
	e := newTestEngine(t, "", 256<<10)
	first := historyRoute(t, e, "first", 4000)
	second := historyRoute(t, e, "second", 4000)
	big := anthropicBody(strings.Repeat("a", 140000), testModel, nil)
	small := anthropicBody(strings.Repeat("b", 20000), testModel, nil)
	if first.prepare(big, "anthropic", "/messages", testModel, "1").Changed || first.statusSnapshot().Storage != "paused" || e.store.countContents("first") != 0 {
		t.Fatal("expected atomic rollback")
	}
	for _, rt := range []*Route{second, first} {
		res := rt.prepare(small, "anthropic", "/messages", testModel, "2")
		if !res.Changed || rt.statusSnapshot().Storage != "ok" {
			t.Fatal("route failed to recover")
		}
		res.EstTokens = 1500
		rt.recordUsage(res, usageSample{input: 2100, found: true}, 0, time.Now())
		after := rt.prepare(small, "anthropic", "/messages", testModel, "3")
		if after.Trigger >= res.Trigger {
			t.Fatal("expected earlier fold after measured underestimate")
		}
	}
}
