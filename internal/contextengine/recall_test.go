package contextengine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRecallExceptionalLines(t *testing.T) {
	noise := strings.Repeat("event 311 worker 25 passed\n", 20)
	raw := noise + "Revision: use port 9183 instead of 9000.\n归档校验码 MX-93TW，禁止覆盖。\n" + noise
	got := compactHistory("ctx-test", &foldUnit{Text: raw, Tokens: EstimateTokens(raw), Dialogue: true})
	if !strings.Contains(got, "9183") || !strings.Contains(got, "MX-93TW") || strings.Count(got, "worker") > 2 {
		t.Fatal(got)
	}
}

func TestRecallNumericIntersection(t *testing.T) {
	var units []*foldUnit
	applied := map[string]string{}
	for _, id := range []int{4, 40, 8} {
		k := fmt.Sprint(id)
		units = append(units, &foldUnit{Key: k, Text: fmt.Sprintf("第%d页记录\n设备17 数据 R%d\n设备170 数据 WRONG", id, id)})
		applied[k] = fmt.Sprintf("第%d页记录", id)
	}
	recoverRelevant("请查第4页的设备17数据", units, applied, 256)
	if !strings.Contains(applied["4"], "R4") || strings.Contains(applied["4"], "WRONG") || strings.Contains(applied["40"], "R40") || strings.Contains(applied["8"], "R8") {
		t.Fatal(applied)
	}
	before := applied["4"]
	recoverRelevant("设备170", units, applied, 1)
	if applied["4"] != before {
		t.Fatal("exceeded recall budget")
	}
}

func TestRecallOfferOnceAndFallback(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "offer", 10000)
	var m []any
	for i := 0; i < 4; i++ {
		m = append(m, map[string]any{"role": "user", "content": strings.Repeat("abc ", 1900) + fmt.Sprint(i)})
	}
	m = append(m, map[string]string{"role": "user", "content": "keep going"})
	body := map[string]any{"model": testModel, "messages": m, "tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "context_compress", "description": "Summarize"}}}}
	send := func() *prepareResult {
		return rt.prepare(marshalJSON(body), "openai", "/chat/completions", testModel, "p")
	}
	first := send()
	if first.Folding || !bytes.Contains(first.Body, []byte("maintenance is due")) || first.OverBudget {
		t.Fatalf("no early offer: %d trigger=%d", first.EstTokens, first.Trigger)
	}
	refs := rt.statusSnapshot().VisibleRefs
	if len(refs) != 4 || !bytes.Contains(first.Body, []byte(refs[0])) || !bytes.Contains(first.Body, []byte(refs[2])) {
		t.Fatal(refs)
	}
	var actual map[string]json.RawMessage
	if json.Unmarshal(first.Body, &actual) != nil || !bytes.Equal(actual["messages"], marshalJSON(m)) {
		t.Fatal("messages modified by tool hint")
	}
	second := send()
	if !second.Folding || bytes.Contains(second.Body, []byte("maintenance is due")) {
		t.Fatal("no fallback after ignored offer")
	}
	body["tool_choice"] = "none"
	rt = historyRoute(t, e, "disabled", 10000)
	if got := send(); !got.Folding || bytes.Contains(got.Body, []byte("maintenance is due")) {
		t.Fatal("disabled tool deferred folding")
	}
}
