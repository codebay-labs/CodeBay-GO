package app

import (
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestChannelPhasedToolsAndConclusionOnly(tst *testing.T) {
	a, ch, _, mac := policyTestApp(tst, nil)
	top := ch.Topics[0]
	now := time.Now().Add(-time.Minute)

	msg, err := daemonFor(tst, a).store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember,
		SenderID: mac.ID, SenderName: mac.Label(),
		Text: "最终结论：提交 6fa2b52 已验证通过",
		Tools: []channels.ToolSummary{
			{CallID: "t1", Name: "read openuid.go", Kind: "read", Status: "completed", PhaseIdx: 1, Phase: "阶段一旁白：排查重复定义", StartedMs: now.UnixMilli(), EndedMs: now.Add(2 * time.Second).UnixMilli()},
			{CallID: "t2", Name: "edit service.go", Kind: "edit", Status: "completed", PhaseIdx: 2, Phase: "阶段二旁白：统一入口并测试", StartedMs: now.Add(3 * time.Second).UnixMilli(), EndedMs: now.Add(8 * time.Second).UnixMilli()},
		},
		Status: channels.MessageDone, CreatedAt: now,
	})
	if err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.refreshChannelsCache(ch.ID, top.ID)

	tt := ui.NewTester(a.View, 1280, 860)
	tt.Frame()

	joined := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(joined, "查看工作过程") {
		tst.Fatalf("expected quiet work disclosure; texts = %v", tt.Texts())
	}
	if !strings.Contains(joined, "最终结论：提交 6fa2b52 已验证通过") {
		tst.Fatalf("expected final conclusion visible; texts = %v", tt.Texts())
	}
	if strings.Contains(joined, "阶段一旁白") || strings.Contains(joined, "阶段二旁白") || strings.Contains(joined, "read openuid.go") || strings.Contains(joined, "edit service.go") {
		tst.Fatalf("finished reply should only show its conclusion with default details closed: %v", tt.Texts())
	}

	// Expand outer drawer to reveal both phases.
	if err := tt.Click("查看工作过程"); err != nil {
		tst.Fatalf("expand summary failed: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("阶段一旁白：排查重复定义") || !tt.HasText("阶段二旁白：统一入口并测试") {
		tst.Fatalf("expected both phase narrations after expand; texts=%v", tt.Texts())
	}
	if !tt.HasText("read openuid.go") || !tt.HasText("edit service.go") {
		tst.Fatalf("expected tools under phases; texts=%v", tt.Texts())
	}

	// Collapse only phase 1 independently.
	if err := tt.Click("阶段一旁白：排查重复定义"); err != nil {
		tst.Fatalf("collapse phase 1 failed: %v", err)
	}
	tt.Frame()
	if tt.HasText("read openuid.go") || !tt.HasText("edit service.go") {
		tst.Fatalf("expected phase 1 collapsed and phase 2 open; texts=%v", tt.Texts())
	}

	// Cmd+F searches phase narration text and auto-expands the tool drawer.
	a.channels.expandedTools[msg.ID] = false
	a.redrawChannelTimeline(0)
	tt.Frame()
	a.openChannelFind()
	a.channels.findQuery = "阶段一旁白"
	a.onChannelFindQueryChanged(top.ID, "阶段一旁白")
	tt.Frame()
	if a.channels.highlightMsgID != msg.ID || !a.channels.expandedTools[msg.ID] {
		tst.Fatalf("expected find on phase narration to highlight & auto-expand msg #%d; highlight=%d expanded=%v", msg.ID, a.channels.highlightMsgID, a.channels.expandedTools[msg.ID])
	}
}

func TestAgentTimelinePhasedProcessAndConclusionOnly(tst *testing.T) {
	a := homeTestApp(tst)
	tab := a.runs.OpenAgent("p", tst.TempDir(), "codex", "Codex", "Codex")
	tab.agentStatus = acpservice.StatusReady
	tab.agentEntries = []acp.Entry{
		{Kind: acp.EntryUser, Text: "请统一 OpenUID"},
		{Kind: acp.EntryAgent, Text: "step 1: scan duplicate defs"},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "t1", Kind: "read", Status: "completed", Title: "openuid.go"}},
		{Kind: acp.EntryAgent, Text: "step 2: edit and test"},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "t2", Kind: "edit", Status: "completed", Title: "service.go"}},
		{Kind: acp.EntryAgent, Text: "final conclusion: all tests passed"},
	}

	items := agentTimelineItems(tab.agentEntries)
	if len(items) != 3 {
		tst.Fatalf("expected 3 timeline items [User, Process, Conclusion], got %+v", items)
	}
	if items[0].grouped || !items[1].grouped || items[1].start != 1 || items[1].end != 5 || items[2].grouped || items[2].start != 5 {
		tst.Fatalf("unexpected timeline grouping: %+v", items)
	}
	phases, phased := agentBuildProcessPhases(tab.agentEntries[items[1].start:items[1].end])
	if !phased || len(phases) != 2 {
		tst.Fatalf("expected 2 phases, got phased=%v phases=%+v", phased, phases)
	}
	if phases[0].narration != "step 1: scan duplicate defs" || phases[1].narration != "step 2: edit and test" {
		tst.Fatalf("unexpected phase narrations: %+v", phases)
	}

	tt := ui.NewTester(bindTestView(a, func() {
		a.agentTranscript(tab)
	}), 1000, 760)
	tt.Frame()
	tt.Frame()

	joined := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(joined, "2 个阶段") {
		tst.Fatalf("expected '2 个阶段' summary in agent transcript; texts = %v", tt.Texts())
	}
	if !strings.Contains(joined, "final conclusion: all tests passed") {
		tst.Fatalf("expected final conclusion visible; texts = %v", tt.Texts())
	}
	if strings.Contains(joined, "step 1: scan duplicate defs") {
		tst.Fatalf("expected intermediate narration tucked inside collapsed process group; texts = %v", tt.Texts())
	}

	if err := tt.Click("2 个阶段 · 读 1 · 改 1"); err != nil {
		tst.Fatalf("click process group failed: %v; texts=%v", err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("step 1: scan duplicate defs") || !tt.HasText("step 2: edit and test") {
		tst.Fatalf("expected both phase narrations after expand; texts=%v", tt.Texts())
	}
}

func TestChannelCompressionHistory(tst *testing.T) {
	a, ch, _, m := policyTestApp(tst, nil)
	top := ch.Topics[0]
	const note = "📦 [ACP] Compressed m001–m003, m006–m009 → 2 block(s), ~39581 tokens saved. Excluded 1 protected message(s) m004.] folded at 2026-12-27 10:32:14"
	msg, err := daemonFor(tst, a).store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: channels.SenderMember, SenderID: m.ID, SenderName: m.Label(), Status: channels.MessageDone, Text: "完成", Tools: []channels.ToolSummary{
		{Name: "read a.go", PhaseIdx: 1, Phase: "核查实现"},
		{Name: "read b.go", PhaseIdx: 2, Phase: note},
		{Name: "read c.go", PhaseIdx: 2, Phase: note},
		{Name: "read d.go", PhaseIdx: 3, Phase: "验证结果"},
	}})
	if err != nil {
		tst.Fatal(err)
	}
	a.selectTopic(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.refreshChannelsCache(ch.ID, top.ID)
	a.channels.expandedTools = map[int64]bool{msg.ID: true}
	tt := ui.NewTester(a.View, 1280, 860)
	tt.Frame()
	if tt.HasText("[ACP]") || !tt.HasText(t("2 个阶段", "2 phases")) || !tt.HasText("核查实现") || !tt.HasText("验证结果") || countText(tt, t("已压缩上下文，节省约 39.6K tokens", "Context compressed · ~39.6K tokens saved")) != 1 {
		tst.Fatalf("unexpected timeline: %v", tt.Texts())
	}
}

func TestStudioLiveProgressDefaultsToClosedAndReplacesNarration(tst *testing.T) {
	a := homeTestApp(tst)
	tab := a.runs.OpenAgent("p", tst.TempDir(), "codex", "Codex", "Codex")
	tab.agentStatus = acpservice.StatusRunning
	tab.agentEntries = []acp.Entry{
		{Kind: acp.EntryUser, Text: "检查代码"},
		{Kind: acp.EntryAgent, Text: "第一阶段开始"},
		{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "a", Kind: "execute", Title: "RAW_COMMAND_A", Status: "running"}},
	}
	tt := ui.NewTester(bindTestView(a, func() { a.agentTranscript(tab) }), 1000, 760)
	tt.Frame()
	if !tt.HasText("第一阶段开始") || tt.HasText("RAW_COMMAND_A") {
		tst.Fatalf("default transcript: %v", tt.Texts())
	}
	tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: acp.EntryAgent, Text: "第二阶段开始"})
	waitForCondition(tst, tt, func() bool {
		return tt.HasText("第二阶段开始") && !tt.HasText("第一阶段开始")
	}, "studio next stage streaming")
	tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: acp.EntryTool, Tool: &acp.Tool{ID: "b", Kind: "execute", Title: "RAW_COMMAND_B", Status: "completed"}})
	waitForCondition(tst, tt, func() bool {
		return tt.HasText("第二阶段开始") && !tt.HasText("RAW_COMMAND_B") && !tt.HasText("第一阶段开始")
	}, "studio retained stage")
	tab.agentEntries = append(tab.agentEntries, acp.Entry{Kind: acp.EntryAgent, Text: "最终结果已确认"})
	tab.agentStatus = acpservice.StatusReady
	waitForCondition(tst, tt, func() bool {
		return tt.HasText("最终结果已确认") && !tt.HasText("第二阶段开始")
	}, "studio final result")
}
