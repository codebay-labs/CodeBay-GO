package acp

import (
	"encoding/json"
	"testing"
)

func TestParseConfigOptionsFlatAndGrouped(t *testing.T) {
	flat := json.RawMessage(`[
		{"id":"model","name":"Model","category":"model","type":"select","currentValue":"a",
		 "options":[{"value":"a","name":"Alpha"},{"value":"b","name":"Beta"}]},
		{"id":"fast","name":"Fast","category":"model_config","type":"boolean","currentValue":true}
	]`)
	opts := ParseConfigOptions(flat)
	if len(opts) != 2 {
		t.Fatalf("opts %d", len(opts))
	}
	if opts[0].Category != "model" || len(opts[0].Options) != 2 || opts[0].CurrentValue != `"a"` {
		t.Fatalf("model %+v", opts[0])
	}
	if opts[0].Options[0].Value != `"a"` {
		t.Fatalf("option value %+v", opts[0].Options[0])
	}
	if opts[1].Type != "boolean" || opts[1].CurrentValue != "true" {
		t.Fatalf("boolean %+v", opts[1])
	}

	grouped := json.RawMessage(`[
		{"id":"model","name":"Model","category":"model","currentValue":"x",
		 "options":[{"group":"G1","name":"Provider One","options":[{"value":"x","name":"X"}]},
		           {"group":"G2","name":"Provider Two","options":[{"value":"y","name":"Y"}]}]}
	]`)
	g := ParseConfigOptions(grouped)
	if len(g) != 1 || len(g[0].Options) != 2 {
		t.Fatalf("grouped %+v", g)
	}
	if g[0].Options[0].Group != "G1" || g[0].Options[0].GroupName != "Provider One" {
		t.Fatalf("grouped value lost its provider bucket: %+v", g[0].Options[0])
	}
}

func TestMergeConfigOptions(t *testing.T) {
	current := []ConfigOption{{ID: "model", CurrentValue: "a"}, {ID: "gone", CurrentValue: "z"}}
	fresh := []ConfigOption{{ID: "model", CurrentValue: "b"}, {ID: "effort", CurrentValue: "high"}}
	merged := MergeConfigOptions(current, fresh)
	if len(merged) != 2 {
		t.Fatalf("merged %d", len(merged))
	}
	if merged[0].ID != "model" || merged[0].CurrentValue != "b" {
		t.Fatalf("model %+v", merged[0])
	}
	if merged[1].ID != "effort" {
		t.Fatalf("second %+v", merged[1])
	}
}

func TestFindConfig(t *testing.T) {
	opts := []ConfigOption{{ID: "m", Category: "model"}, {ID: "e", Category: "thought_level"}}
	if o, ok := FindConfig(opts, "thought_level"); !ok || o.ID != "e" {
		t.Fatalf("find %+v %v", o, ok)
	}
	if _, ok := FindConfig(opts, "nope"); ok {
		t.Fatal("found a category that is not there")
	}
}

func TestLineStats(t *testing.T) {
	added, removed := lineStats("a\nb\nc\n", "a\nb\nx\nc\n")
	if added != 1 || removed != 0 {
		t.Fatalf("added=%d removed=%d", added, removed)
	}
	added, removed = lineStats("", "new\nfile\n")
	if added != 2 || removed != 0 {
		t.Fatalf("new file added=%d removed=%d", added, removed)
	}
}

func TestToolContentParsesDiffAndImages(t *testing.T) {
	raw := json.RawMessage(`[
		{"type":"content","content":{"type":"text","text":"ok"}},
		{"type":"diff","path":"/x.go","oldText":"a\nb\n","newText":"a\nb\nc\n"},
		{"type":"content","content":{"type":"image","mimeType":"image/png","data":"AAAA"}}
	]`)
	text, diffs, images := toolContent(raw)
	if text != "ok" {
		t.Fatalf("text %q", text)
	}
	if len(diffs) != 1 || diffs[0].Path != "/x.go" || diffs[0].Added != 1 {
		t.Fatalf("diffs %+v", diffs)
	}
	if len(images) != 1 || images[0].MimeType != "image/png" {
		t.Fatalf("images %+v", images)
	}
}

func TestTimelineThoughtTimingAndToolDiffs(t *testing.T) {
	tl := NewTimeline()
	tl.Apply(Update{SessionUpdate: "agent_thought_chunk", Content: json.RawMessage(`{"type":"text","text":"thinking"}`)})
	if tl.Entries[0].StartedMs == 0 {
		t.Fatal("thought has no start time")
	}
	tl.Apply(Update{SessionUpdate: "agent_message_chunk", Content: json.RawMessage(`{"type":"text","text":"done"}`)})
	if tl.Entries[0].EndedMs == 0 {
		t.Fatal("thought was not closed when the answer began")
	}
	tl.Apply(Update{SessionUpdate: "tool_call", ToolCallID: "t", Kind: "edit", Status: "completed",
		Content: json.RawMessage(`[{"type":"diff","path":"/f.go","oldText":"a\n","newText":"a\nb\n"}]`)})
	tool := tl.Entries[len(tl.Entries)-1].Tool
	if tool == nil || len(tool.Diffs) != 1 || tool.Diffs[0].Added != 1 {
		t.Fatalf("tool %+v", tool)
	}
	if len(tool.Locations) != 1 || tool.Locations[0] != "/f.go" {
		t.Fatalf("locations %+v", tool.Locations)
	}
}

func TestTimelineReplaysUserChunks(t *testing.T) {
	tl := NewTimeline()
	tl.Apply(Update{SessionUpdate: "user_message_chunk", Content: json.RawMessage(`{"type":"text","text":"hello"}`)})
	tl.Apply(Update{SessionUpdate: "agent_message_chunk", Content: json.RawMessage(`{"type":"text","text":"hi"}`)})
	if len(tl.Entries) != 2 {
		t.Fatalf("entries %d", len(tl.Entries))
	}
	if tl.Entries[0].Kind != EntryUser || tl.Entries[0].Text != "hello" {
		t.Fatalf("user entry %+v", tl.Entries[0])
	}
	if tl.Entries[1].Kind != EntryAgent || tl.Entries[1].Text != "hi" {
		t.Fatalf("agent entry %+v", tl.Entries[1])
	}
}
