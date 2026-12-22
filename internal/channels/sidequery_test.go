package channels

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestParseSideCommand(t *testing.T) {
	cases := []struct {
		text, kind, target, question string
		recognized, bad              bool
	}{
		{"/btw @打杂的 当前进度如何？", "progress", "打杂的", "", true, false},
		{"/BTW\t@dev\nwhy\nagain", "btw", "dev", "why\nagain", true, false},
		{"/progress", "progress", "", "", true, false},
		{`/btw @"Dev One" question`, "btw", "Dev One", "question", true, false},
		{"/btw @dev @other why", "btw", "dev", "", true, true},
		{"/btw", "btw", "", "", true, true},
		{"/progress run task", "progress", "", "run task", true, true},
		{" > /btw why", "", "", "", false, false},
		{"`/btw why`", "", "", "", false, false},
		{"/btwx why", "", "", "", false, false},
	}
	for _, c := range cases {
		got, ok, err := ParseSideCommand(c.text)
		if ok != c.recognized || (err != "") != c.bad || got.Kind != c.kind || got.Target != c.target || !c.bad && got.Question != c.question {
			t.Errorf("%q: %+v %v %q", c.text, got, ok, err)
		}
	}
}

func TestSideRuntimeTracksPlanThoughtToolsAndClears(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ch, err := store.CreateChannel(Channel{Name: "研发", ProjectKey: "p"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	m, err := store.AddMember(Member{ChannelID: ch.ID, Handle: "dev", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDriver{}
	hub := NewHub(store, d, nil)
	ctx := context.Background()
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "修复重试逻辑", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	hub.OnPlanUpdate(ch.ID, top.ID, m.ID, []acp.PlanItem{
		{Content: "读代码", Status: "completed"},
		{Content: "跑测试", Status: "in_progress"},
	})
	// Multi-byte UTF-8 thought longer than 2400 bytes should stay valid UTF-8.
	longThought := strings.Repeat("思考阶段进展", 300) + "最后一步检查边界"
	hub.OnThoughtUpdate(ch.ID, top.ID, m.ID, longThought)
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, ToolSummary{
		CallID: "t1", Name: "read", Kind: "read", Status: "completed",
		Detail: "a.go", Output: "ok output", StartedMs: 1000, EndedMs: 1200,
	})
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, ToolSummary{
		CallID: "t2", Name: "bash", Kind: "execute", Status: "failed",
		Command: "go test ./...", Output: strings.Repeat("line\n", 200) + "FAIL: boom", StartedMs: 1300, EndedMs: 2500,
	})
	rt := hub.SideRuntime(ch.ID, top.ID, m.ID)
	if len(rt.Plan) != 2 || rt.Plan[0].Content != "读代码" || rt.Plan[1].Status != "in_progress" {
		t.Fatalf("unexpected plan: %+v", rt.Plan)
	}
	if rt.LastEventAt.IsZero() {
		t.Fatal("expected LastEventAt to be set")
	}
	if !strings.HasSuffix(rt.Thought, "最后一步检查边界") || len(rt.Thought) > 2400 {
		t.Fatalf("thought tail invalid: len=%d suffix_ok=%v", len(rt.Thought), strings.HasSuffix(rt.Thought, "最后一步检查边界"))
	}
	if len(rt.Tools) != 2 || rt.Tools[0].Output != "" || !strings.Contains(rt.Tools[1].Output, "FAIL: boom") || len(rt.Tools[1].Output) > 600 {
		t.Fatalf("unexpected tool snapshots: %+v", rt.Tools)
	}
	if rt.Task != "修复重试逻辑" {
		t.Fatalf("expected task, got %q", rt.Task)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成")
	after := hub.SideRuntime(ch.ID, top.ID, m.ID)
	if len(after.Plan) != 0 || after.Thought != "" || !after.LastEventAt.IsZero() || len(after.Tools) != 0 {
		t.Fatalf("expected runtime cleared on completion, got %+v", after)
	}
	// Cancel path also clears.
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "第二次", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	hub.OnPlanUpdate(ch.ID, top.ID, m.ID, []acp.PlanItem{{Content: "step", Status: "pending"}})
	hub.OnThoughtUpdate(ch.ID, top.ID, m.ID, "thinking")
	hub.CancelMember(ch.ID, top.ID, m.ID)
	cancelled := hub.SideRuntime(ch.ID, top.ID, m.ID)
	if len(cancelled.Plan) != 0 || cancelled.Thought != "" || !cancelled.LastEventAt.IsZero() {
		t.Fatalf("expected runtime cleared on cancel, got %+v", cancelled)
	}
	// Fail path also clears.
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "第三次", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	hub.OnPlanUpdate(ch.ID, top.ID, m.ID, []acp.PlanItem{{Content: "step", Status: "pending"}})
	hub.OnThoughtUpdate(ch.ID, top.ID, m.ID, "thinking")
	hub.OnTurnError(ch.ID, top.ID, m.ID, "boom")
	failed := hub.SideRuntime(ch.ID, top.ID, m.ID)
	if len(failed.Plan) != 0 || failed.Thought != "" || !failed.LastEventAt.IsZero() {
		t.Fatalf("expected runtime cleared on fail, got %+v", failed)
	}
}
