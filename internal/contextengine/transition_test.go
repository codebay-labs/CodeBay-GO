package contextengine

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTransitionCriticalExcerpts(t *testing.T) {
	raw := "func update() {\n" + strings.Repeat("  observe()\n", 250) +
		"mu.Lock()\ndefer mu.Unlock()\nif req.epoch != current {\n return ErrOld\n}\nif now >= deadline {\n return ErrLate\n}\nstate = next\n}"
	preview := sourcePreview("ctx-example", raw)
	for _, s := range []string{"mu.Lock()", "defer mu.Unlock()", "req.epoch != current", "return ErrOld", "now >= deadline", "return ErrLate", "state = next"} {
		if !strings.Contains(preview, s) {
			t.Fatalf("missing %q in %s", s, preview)
		}
	}
}
func TestTransitionFocus(t *testing.T) {
	tests := []struct {
		input string
		mask  constraints
	}{
		{"同时就绪的任务互斥，后续修订优先", timing | resources | precedence},
		{"任务已关闭时拒绝过期令牌", lifecycle | timing},
		{"compareAndSwap(state, next)", resources | lifecycle},
		{"render a page", 0},
	}
	for _, tc := range tests {
		if got := classifyConstraints(tc.input); got != tc.mask {
			t.Errorf("%q: %v want %v", tc.input, got, tc.mask)
		}
	}
}
func TestTransitionGuidanceBudget(t *testing.T) {
	raw := []byte(`{"tool_choice":"auto","tools":[{"type":"function","function":{"name":"context_read","description":"Recover"}},{"type":"function","function":{"name":"other","description":"untouched"}}]}`)
	p, err := newParsedRequest(raw, "openai")
	if err != nil {
		t.Fatal(err)
	}
	p.Query = "并发状态机"
	s := retrievalState{}
	s.begin("test", 1, p.Query, 12000)
	s.setHeadroom(2400)
	s.guide(p, map[string]string{"history": "[context-engine] Source excerpts\nL7 # timeout order"})
	var defs []struct{ Function struct{ Description string } }
	if err := json.Unmarshal(p.Root["tools"], &defs); err != nil {
		t.Fatal(err)
	}
	d := defs[0].Function.Description
	for _, term := range []string{"earliest relevant time", "interleavings", "guard failures", "revisions", "Recover"} {
		if !strings.Contains(d, term) {
			t.Fatalf("missing %q in %s", term, d)
		}
	}
	if strings.Contains(d, enoughEvidence) || defs[1].Function.Description != "untouched" || rawString(p.Root, "tool_choice") != "auto" {
		t.Fatal(string(p.Root["tools"]))
	}
	if EstimateTokens(d) > 320 {
		t.Fatal("guidance exceeds reserved space")
	}
}

func TestTransitionFieldLayout(t *testing.T) {
	if got := fieldOrder("initial (holder=nil, generation=0, deadline=None, disabled=False)"); got != "holder, generation, deadline, disabled" {
		t.Fatal(got)
	}
	for _, s := range []string{"(one,two,three)", "(x=1,y=2,x=3)", "(x=1,y=2,z=call())"} {
		if got := fieldOrder(s); got != "" {
			t.Fatal(got)
		}
	}
	if repeatedSource("func newJob() {}\nfunc nextJob() {}") {
		t.Fatal("ordinary methods")
	}
	if !repeatedSource("def task1():\ndef task2():\ndef task3():\ndef task4():\ndef task5():\ndef task6():") {
		t.Fatal("numbered declarations")
	}
}
