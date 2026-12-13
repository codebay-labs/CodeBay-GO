package acpservice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/klauspost/compress/zstd"
)

// TestDSHHistoryFoldsTranscript checks the resume fallback: user text, thought,
// reply and a completed tool with its output; injected context stays out.
func TestDSHHistoryFoldsTranscript(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".dsh", "sessions", "proj", "s-1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	events := []string{
		`{"type":"session","version":4}`,
		`{"type":"user/message","data":{"source":{"kind":"user"},"content":[{"type":"text","text":"hello"}]}}`,
		`{"type":"user/message","data":{"source":{"kind":"runtime-context"},"content":[{"type":"text","text":"injected"}]}}`,
		`{"type":"assistant/message","data":{"message":{"content":[{"type":"reasoning","text":"thinking"},{"type":"text","text":"hi there"}]}}}`,
		`{"type":"tool/call","data":{"callId":"c1","name":"bash","arguments":"{\"command\":\"ls\"}"}}`,
		`{"type":"tool/result","data":{"toolCallId":"c1","content":[{"type":"text","text":"file.go"}]}}`,
		`{"type":"model/selection","data":{"provider":"magpie","model":"xiaoduo/old"}}`,
		`{"type":"model/selection","data":{"provider":"xiaoduo","model":"qwen4-max","reasoningEffort":"high"}}`,
	}
	f, err := os.Create(filepath.Join(dir, "session.v4.jsonl.zstd"))
	if err != nil {
		t.Fatal(err)
	}
	zw, err := zstd.NewWriter(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if _, err := zw.Write([]byte(e + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	tl := acp.NewTimeline()
	updates, sel := dshHistory(home, "s-1")
	for _, u := range updates {
		tl.Apply(u)
	}
	// The last selection is the model the conversation ran on, not the first.
	if sel.Provider != "xiaoduo" || sel.Model != "qwen4-max" || sel.Effort != "high" {
		t.Fatalf("model selection = %+v, want xiaoduo/qwen4-max at high effort", sel)
	}
	if len(tl.Entries) != 4 {
		t.Fatalf("entries = %d, want 4 (user, thought, agent, tool): %+v", len(tl.Entries), tl.Entries)
	}
	want := []struct{ kind, text string }{
		{acp.EntryUser, "hello"},
		{acp.EntryThought, "thinking"},
		{acp.EntryAgent, "hi there"},
	}
	for i, w := range want {
		if tl.Entries[i].Kind != w.kind || tl.Entries[i].Text != w.text {
			t.Errorf("entry %d = %s %q, want %s %q", i, tl.Entries[i].Kind, tl.Entries[i].Text, w.kind, w.text)
		}
	}
	tool := tl.Entries[3].Tool
	if tool == nil || tool.Status != "completed" || tool.Output != "file.go" || tool.Command != "ls" {
		t.Fatalf("tool = %+v, want completed with output and command", tool)
	}
	for _, e := range tl.Entries {
		if strings.Contains(e.Text, "injected") {
			t.Fatal("injected context leaked into the history")
		}
	}
}
