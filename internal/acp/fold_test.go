package acp

import (
	"encoding/json"
	"testing"
)

// DSH never sends a plan update: its todo list arrives as a todo_write tool
// call. The fold must turn that input into the same single plan card a native
// plan uses, replacing it in place on every later write.
func TestTodoWriteFoldsIntoPlan(t *testing.T) {
	timeline := NewTimeline()
	write := func(id, todos string) []Change {
		return timeline.Apply(Update{SessionUpdate: "tool_call", ToolCallID: id, Title: "todo_write",
			Kind: "other", Status: "in_progress", RawInput: json.RawMessage(todos)})
	}
	changes := write("w1", `{"todos":[{"content":"读代码","status":"in_progress"},{"content":"补测试","status":"pending"}]}`)
	if len(changes) != 2 {
		t.Fatalf("todo_write produced %d changes, want the tool line and a plan", len(changes))
	}
	plan := changes[1].Index
	if e := timeline.Entries[plan]; e.Kind != EntryPlan || len(e.Plan) != 2 || e.Plan[0].Content != "读代码" {
		t.Fatalf("plan entry = %+v", e)
	}
	n := len(timeline.Entries)
	changes = write("w2", `{"todos":[{"content":"读代码","status":"completed"},{"content":"补测试","status":"in_progress"}]}`)
	if len(timeline.Entries) != n+1 {
		t.Fatalf("entries = %d, want only one new tool line (%d)", len(timeline.Entries), n+1)
	}
	if changes[len(changes)-1].Index != plan {
		t.Fatalf("plan moved to %d, want it replaced at %d", changes[len(changes)-1].Index, plan)
	}
	if timeline.Entries[plan].Plan[0].Status != "completed" {
		t.Fatalf("plan not replaced: %+v", timeline.Entries[plan].Plan)
	}
	// The result update carries no input; it must leave the plan alone.
	timeline.Apply(Update{SessionUpdate: "tool_call_update", ToolCallID: "w2", Status: "completed",
		Content: json.RawMessage(`[{"type":"content","content":{"type":"text","text":"Updated todo list: 0 pending, 1 in progress, 1 completed."}}]`)})
	if p := timeline.Entries[plan].Plan; len(p) != 2 || p[0].Status != "completed" {
		t.Fatalf("result update disturbed the plan: %+v", p)
	}
	// A malformed todo list stays an ordinary tool line, no plan card.
	if changes := write("w3", `{"todos":[{"content":"","status":"pending"}]}`); len(changes) != 1 {
		t.Fatalf("empty todo content produced %d changes, want 1", len(changes))
	}
}

func TestCommandExitStatus(t *testing.T) {
	for _, tc := range []struct{ kind, text, want string }{
		{"execute", "Command exited with code 1.\n\nCommand output:\n404", "failed"},
		{"execute", "Command exited with code 0.\nCommand exited with code 1.", "completed"},
		{"read", "Command exited with code 1.", "completed"},
	} {
		tl := NewTimeline()
		raw, _ := json.Marshal(map[string]string{"type": "text", "text": tc.text})
		tl.Apply(Update{SessionUpdate: "tool_call", ToolCallID: "a", Kind: tc.kind, Content: raw})
		tl.Apply(Update{SessionUpdate: "tool_call_update", ToolCallID: "a", Status: "completed"})
		if got := tl.Entries[0].Tool.Status; got != tc.want {
			t.Errorf("%+v: got %s", tc, got)
		}
	}
}
