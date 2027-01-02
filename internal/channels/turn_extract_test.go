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

func TestCompressionDoesNotSplitToolPhase(t *testing.T) {
	const note = "📦 [ACP] Compressed m01266–m01504 → 1 block(s), ~39581 tokens saved.] folded at 2026-12-27 10:32:14"
	entries := []acp.Entry{{Kind: acp.EntryAgent, Text: "检查代码"}, {Kind: acp.EntryTool}, {Kind: acp.EntryAgent, Text: note}, {Kind: acp.EntryTool}, {Kind: acp.EntryTool}}
	if phase, title, saved := ExtractToolPhaseDetails(entries, 0, 3); phase != 1 || title != "检查代码" || saved != 39581 {
		t.Fatalf("unexpected compression %d %q %d", phase, title, saved)
	}
	if _, _, saved := ExtractToolPhaseDetails(entries, 0, 4); saved != 0 {
		t.Fatal("repeated compression notice")
	}
	if text, saved := splitCompression(note + "\n\n正常进度"); text != "正常进度" || saved != 39581 {
		t.Fatalf("mixed narration: %q %d", text, saved)
	}
	if text, saved := splitCompression("示例：" + note); text != "示例："+note || saved != 0 {
		t.Fatal("stripped quoted notice")
	}
	if phase, title := ExtractToolPhase(entries, 0, 4); phase != 1 || title != "检查代码" {
		t.Fatalf("phase=%d title=%q", phase, title)
	}
	if got := ExtractTurnText(entries, 0, true); got != "检查代码" {
		t.Fatal(got)
	}
	if got := ExtractTurnText(entries[:3], 0, false); got != "" {
		t.Fatal(got)
	}
}

func TestLatestNarrationReplacesPreviousAndNeverReadsToolOutput(t *testing.T) {
	msg := Message{Status: MessageStreaming}
	msg.Tools = []ToolSummary{
		{Name: "read", PhaseIdx: 1, Phase: "第一步检查代码", Output: "不可展示的原始工具输出"},
		{Name: "edit", PhaseIdx: 2, Phase: "[[topic:feature|统一接口]]\n第二步修改实现"},
		{Name: "late update", PhaseIdx: 1, Phase: "过期第一步"}, // out of order tool update
		{Name: "silent", PhaseIdx: 3, Output: "raw terminal output"},
	}
	if got := TurnReadingText(msg); got != "第二步修改实现" {
		t.Fatalf("fallback: %q", got)
	}
	msg.Text = "第三步跑测试"
	if got := TurnReadingText(msg); got != msg.Text {
		t.Fatalf("new output: %q", got)
	}
	msg.Status = MessageDone
	msg.Text = "最终结果"
	if got := TurnReadingText(msg); got != "最终结果" {
		t.Fatalf("final: %q", got)
	}
	msg.Text = ""
	if got := TurnReadingText(msg); got != "" {
		t.Fatalf("terminal narration leaked: %q", got)
	}
}
