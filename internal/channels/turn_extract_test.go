package channels

import (
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestExtractTurnTextAndToolPhase(t *testing.T) {
	entries := []acp.Entry{
		{Kind: acp.EntryUser, Text: "old turn"},
		{Kind: acp.EntryAgent, Text: "old answer"},
		{Kind: acp.EntryUser, Text: "refactor openuid"},
		{Kind: acp.EntryAgent, Text: "第一步：排查重复定义"},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "t1", Kind: "read", Title: "openuid.go"}},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "t2", Kind: "execute", Title: "rg ToOpenUID"}},
		{Kind: acp.EntryAgent, Text: "第二步：统一入口并跑测试"},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "t3", Kind: "execute", Title: "go test ./..."}},
		{Kind: acp.EntryAgent, Text: "已按要求改完，提交 6fa2b52。"},
	}

	if got := ExtractTurnText(entries, 3, false); got != "已按要求改完，提交 6fa2b52。" {
		t.Fatalf("streaming conclusion = %q", got)
	}
	if got := ExtractTurnText(entries, 3, true); got != "已按要求改完，提交 6fa2b52。" {
		t.Fatalf("final conclusion = %q", got)
	}
	p1, n1 := ExtractToolPhase(entries, 3, 4)
	p2, n2 := ExtractToolPhase(entries, 3, 5)
	p3, n3 := ExtractToolPhase(entries, 3, 7)
	if p1 != 1 || n1 != "第一步：排查重复定义" {
		t.Fatalf("tool1 phase = (%d, %q)", p1, n1)
	}
	if p2 != 1 || n2 != "第一步：排查重复定义" {
		t.Fatalf("tool2 phase = (%d, %q)", p2, n2)
	}
	if p3 != 2 || n3 != "第二步：统一入口并跑测试" {
		t.Fatalf("tool3 phase = (%d, %q)", p3, n3)
	}

	// Mid-turn right after a tool starts: streaming body clears, final falls back.
	mid := entries[:8]
	if got := ExtractTurnText(mid, 3, false); got != "" {
		t.Fatalf("expected empty streaming text right after tool, got %q", got)
	}
	if got := ExtractTurnText(mid, 3, true); got != "第二步：统一入口并跑测试" {
		t.Fatalf("expected final fallback to last narration, got %q", got)
	}

	// Leading tool without narration still forms phase 1 cleanly.
	leading := []acp.Entry{
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "a", Kind: "read", Title: "a.go"}},
		{Kind: acp.EntryAgent, Text: "读完准备修改"},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "b", Kind: "edit", Title: "a.go"}},
		{Kind: acp.EntryAgent, Text: "修改完成"},
	}
	if p, n := ExtractToolPhase(leading, 0, 0); p != 1 || n != "" {
		t.Fatalf("leading tool phase = (%d, %q)", p, n)
	}
	if p, n := ExtractToolPhase(leading, 0, 2); p != 2 || n != "读完准备修改" {
		t.Fatalf("second tool phase = (%d, %q)", p, n)
	}
	if got := ExtractTurnText(leading, 0, true); got != "修改完成" {
		t.Fatalf("leading final = %q", got)
	}

	// Pure text turn without tools keeps all agent paragraphs.
	textOnly := []acp.Entry{
		{Kind: acp.EntryAgent, Text: "第一段"},
		{Kind: acp.EntryAgent, Text: "第二段"},
	}
	if got := ExtractTurnText(textOnly, 0, true); got != "第一段\n\n第二段" {
		t.Fatalf("text-only = %q", got)
	}
}
