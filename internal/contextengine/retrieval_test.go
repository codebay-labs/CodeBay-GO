package contextengine

import (
	"bytes"
	"strings"
	"testing"
)

func TestRetrievalScopeAndResume(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "shared", 4000)
	a := anthropicBody("same task", testModel, fourLargeBatches())
	b := bytes.ReplaceAll(a, []byte("MARKER-A"), []byte("MARKER-NEW"))
	run := func(body []byte) []string {
		return refsIn(rt.prepare(body, "anthropic", "/messages", testModel, "probe").Body)
	}
	ids := run(a)
	if len(ids) != 2 {
		t.Fatal(ids)
	}
	read := marshalJSON(map[string]any{"ref": ids[0], "offset": 26, "limit": 1})
	search := marshalJSON(map[string]any{"query": "MIDDLE-MARKER-A"})
	checkHidden := func() {
		t.Helper()
		if out, bad := rt.toolRead(read); !bad || strings.Contains(out, "MARKER-A") {
			t.Fatal(out)
		}
		if out, _ := rt.toolSearch(search); strings.Contains(out, ids[0]) {
			t.Fatal(out)
		}
	}
	if err := rt.update(RouteUpdate{ProviderID: "other"}); err != nil {
		t.Fatal(err)
	}
	checkHidden()
	run(b)
	checkHidden()
	if err := rt.update(RouteUpdate{ProviderID: "p"}); err != nil {
		t.Fatal(err)
	}
	run(a)
	if out, bad := rt.toolRead(read); bad || !strings.Contains(out, "MARKER-A") {
		t.Fatal(out)
	}
	run(bytes.Replace(b, []byte("same task"), []byte("fork"), 1))
	checkHidden()
}

func TestRetrievalDuplicateStallAndReset(t *testing.T) {
	rt := historyRoute(t, newTestEngine(t, "", 0), "task", 4000)
	body := anthropicBody("start", testModel, fourLargeBatches())
	send := func() []string { return refsIn(rt.prepare(body, "anthropic", "/messages", testModel, "task").Body) }
	ids := send()
	lookup := func(i, n int) string {
		out, bad := rt.toolRead(marshalJSON(map[string]any{"ref": ids[0], "offset": i, "limit": n}))
		if bad {
			t.Fatal(out)
		}
		return out
	}
	if out := lookup(25, 5); !strings.Contains(out, "MARKER-A") {
		t.Fatal(out)
	}
	send()
	if out := lookup(26, 2); out != enoughEvidence {
		t.Fatal(out)
	}
	send()
	if out := lookup(25, 5); out != enoughEvidence {
		t.Fatal(out)
	}
	send()
	if !rt.retrieval.paused() {
		t.Fatal("two rounds without evidence must pause retrieval")
	}
	body = bytes.Replace(body, []byte("please continue"), []byte("new request"), 1)
	send()
	if out := lookup(26, 2); !strings.Contains(out, "MARKER-A") {
		t.Fatal(out)
	}
}

func TestRetrievalBudgetAndNovelty(t *testing.T) {
	var r retrievalState
	r.begin("thread", 1, "question", 60000)
	r.setHeadroom(30000)
	if r.remaining() != 10000 {
		t.Fatal(r.remaining())
	}
	r.setHeadroom(4000)
	if r.remaining() != 2000 {
		t.Fatal(r.remaining())
	}
	if !r.start("a") || r.start("a") {
		t.Fatal("bad deduplication")
	}
	h := searchHit{ContentID: "one", Line: 1, Kind: "content"}
	r.recordHit(h)
	r.begin("thread", 1, "question", 60000)
	r.start("b")
	r.recordHit(h)
	r.begin("thread", 1, "question", 60000)
	if r.stale != 1 {
		t.Fatal("equivalent search returned the same line")
	}
	r.charge(strings.Repeat("文", 1900))
	if !r.paused() {
		t.Fatal("headroom not enforced")
	}
	r.begin("thread", 2, "question", 60000)
	r.setHeadroom(30000)
	if r.paused() || r.spent != 0 {
		t.Fatal("new turn inherited retrieval limits")
	}
}

func TestSourceNotesPreserveRevisions(t *testing.T) {
	raw := "# module: backend/api/items.py\nfrom data import read\ndef apply(items):\n" + strings.Repeat("    items = read(items)\n", 80) + "# Revision: input must remain unchanged\n"
	got := sourcePreview("ctx-test", raw)
	for _, want := range []string{"backend/api/items.py", "from data import read", "def apply(items)", "L84 # Revision"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	p := &parsedRequest{Units: []*foldUnit{{Key: "a"}, {Key: "b"}}}
	apply := map[string]string{"a": got, "b": strings.ReplaceAll(got, "input must remain unchanged", "never remove empty entries")}
	sourceNotes(p, apply, 512)
	tail := strings.Split(apply["b"], "Distinct source notes")
	if len(tail) != 2 || !strings.Contains(tail[1], "L84") || strings.Index(tail[1], "unchanged") < 0 || strings.Index(tail[1], "unchanged") > strings.Index(tail[1], "never remove") {
		t.Fatal(apply)
	}
}

func TestSourceNamesAndToolChoice(t *testing.T) {
	p := &parsedRequest{}
	p.sourceName("one", marshalJSON(map[string]any{"file_path": "backend/api/order.go"}))
	p.sourceName("two", marshalJSON(`{"path":"frontend/web/items.ts"}`))
	if p.sources["one"] != "order.go" || p.sources["two"] != "items.ts" {
		t.Fatal(p.sources)
	}
	rt := historyRoute(t, newTestEngine(t, "", 0), "tools", 4000)
	var messages []any
	for _, id := range []string{"one", "two", "three", "four"} {
		messages = append(messages, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "function": map[string]any{"arguments": `{"path":"backend/api/order.go"}`}}}}, map[string]any{"role": "tool", "tool_call_id": id, "content": "def update(items):\n    # Never mutate the original collection.\n" + strings.Repeat("    x = items.copy()\n", 200)})
	}
	messages = append(messages, map[string]any{"role": "user", "content": "check the implementation"})
	root := map[string]any{"model": testModel, "messages": messages, "tool_choice": "auto", "tools": []any{
		map[string]any{"type": "function", "function": map[string]any{"name": "read_file", "description": "Read a file"}},
		map[string]any{"type": "function", "function": map[string]any{"name": "context_read", "description": "Read an excerpt"}},
	}}
	sent := rt.prepare(marshalJSON(root), "openai", "/chat/completions", testModel, "one")
	if bytes.Contains(sent.Body, []byte(enoughEvidence)) {
		t.Fatal("fresh turn received a stop hint")
	}
	for _, want := range []string{"order.go", "Never mutate", "read_file", "Read a file", `"tool_choice":"auto"`, "context_read", "Before submitting code"} {
		if !bytes.Contains(sent.Body, []byte(want)) {
			t.Fatalf("missing %q", want)
		}
	}
}
