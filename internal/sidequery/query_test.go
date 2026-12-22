package sidequery

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

type fakeDriver struct{ started, cancelled int }

func (d *fakeDriver) SendTurn(context.Context, channels.TurnRequest) error { d.started++; return nil }
func (d *fakeDriver) CancelMember(string, string, string)                  { d.cancelled++ }
func (d *fakeDriver) CloseMember(string, string, string)                   {}
func fixture(t *testing.T) (*Engine, *channels.Store, *channels.Hub, *fakeDriver, channels.Channel, channels.Topic, channels.Member) {
	t.Helper()
	store, err := channels.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ch, err := store.CreateChannel(channels.Channel{Name: "研发", ProjectKey: "project"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := store.CreateTopic(channels.Topic{ChannelID: ch.ID, Title: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "打杂的", AgentKind: "claudeCode", WorkDir: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDriver{}
	hub := channels.NewHub(store, d, nil)
	e := New(store, hub, nil)
	e.enabled = func() bool { return true }
	return e, store, hub, d, ch, top, m
}
func TestSideQueryDoesNotInterruptOrQueue(t *testing.T) {
	e, store, hub, d, ch, top, m := fixture(t)
	ctx := context.Background()
	for _, task := range []string{"准备测试", "排队任务"} {
		if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, task, []string{m.ID}, nil); err != nil {
			t.Fatal(err)
		}
	}
	before := hub.MemberStatus(ch.ID, top.ID, m.ID)
	messages, _ := store.ListTopicMessages(top.ID, 0)
	e.model = func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "准备测试") || strings.Contains(prompt, "排队任务") {
			t.Errorf("wrong evidence: %s", prompt)
		}
		return "当前任务是准备测试 [1]", nil
	}
	principal := Principal{Key: "desktop"}
	r := Request{RequestID: "progress", ChannelID: ch.ID, TopicID: top.ID, Target: "打杂的", Kind: "progress"}
	result, err := e.Query(ctx, principal, r)
	if err != nil || len(result.Members) != 1 || *result.Members[0].Queue != 1 || result.Members[0].State != channels.MemberRunning {
		t.Fatalf("%+v %v", result, err)
	}
	r.Kind = "btw"
	r.Question = "为什么？"
	r.RequestID = "ask"
	result, err = e.Query(ctx, principal, r)
	if err != nil || result.Answer == "" {
		t.Fatalf("%+v %v", result, err)
	}
	r.Previous = &FollowUp{MemberID: m.ID, SnapshotID: result.Members[0].SnapshotID, Question: "上轮提问", Answer: "之前的回答 [7]"}
	for _, same := range []bool{true, false} {
		r.RequestID += "x"
		if !same {
			r.Previous.SnapshotID++
		}
		e.model = func(_ context.Context, prompt string) (string, error) {
			if strings.Contains(prompt, "之前的回答") != same || strings.Contains(prompt, "[7]") {
				t.Fatalf("unexpected follow-up context: %s", prompt)
			}
			return "继续测试 [1]", nil
		}
		if _, err := e.Query(ctx, principal, r); err != nil {
			t.Fatal(err)
		}
	}
	after := hub.MemberStatus(ch.ID, top.ID, m.ID)
	now, _ := store.ListTopicMessages(top.ID, 0)
	if !reflect.DeepEqual(before, after) || len(messages) != len(now) || d.started != 1 || d.cancelled != 0 {
		t.Fatalf("task changed before=%+v after=%+v, calls=%+v", before, after, d)
	}
	if _, err := hub.SendUserMessageWithOptions(ctx, ch.ID, top.ID, "/btw 为什么", []string{m.ID}, nil, true); err == nil {
		t.Fatal("side command reached task handler")
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成")
	if d.started != 2 || d.cancelled != 0 {
		t.Fatalf("queued task did not run exactly once: %+v", d)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成排队任务")
}
func TestSideQueryGroupOnlyDeliveredEvidence(t *testing.T) {
	e, store, _, _, ch, top, m := fixture(t)
	ctx := context.Background()
	msg, err := store.AppendMessage(channels.Message{ChannelID: ch.ID, TopicID: top.ID, SenderID: m.ID, SenderType: channels.SenderMember, Text: "私密未同步全文", Status: channels.MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	e.model = func(_ context.Context, prompt string) (string, error) {
		calls++
		if strings.Contains(prompt, "私密未同步全文") || strings.Contains(prompt, "sk-secret") || strings.Contains(prompt, "/Users/wu/") {
			t.Errorf("private/secret evidence: %s", prompt)
		}
		if !strings.Contains(prompt, "公开结果") {
			t.Errorf("missing evidence: %s", prompt)
		}
		return "公开结果 [1]", nil
	}
	r := Request{RequestID: "q", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "结果如何"}
	p := Principal{Key: "group", Group: true, Public: func(string) []Reference {
		return []Reference{{msg.ID, "公开结果\napi_key=sk-secret\n/Users/wu/project"}}
	}}
	res, err := e.Query(ctx, p, r)
	if err != nil || res.Degraded == "" || calls != 0 {
		t.Fatalf("disabled %+v %v", res, err)
	}
	p.GroupAI = true
	res, err = e.Query(ctx, p, r)
	if err != nil || res.Answer == "" || calls != 1 || res.Members[0].Queue != nil {
		t.Fatalf("group %+v %v", res, err)
	}
	res, err = e.Query(ctx, p, r)
	if err != nil || res.Degraded == "" || calls != 1 {
		t.Fatalf("duplicate %+v %v", res, err)
	}
}
func TestSideQueryRevocationAndNewTurnDiscard(t *testing.T) {
	e, _, hub, _, ch, top, m := fixture(t)
	ctx := context.Background()
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "task", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	var allowed atomic.Bool
	allowed.Store(true)
	p := Principal{Key: "desktop", Authorize: allowed.Load}
	r := Request{RequestID: "revoked", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "why"}
	e.model = func(context.Context, string) (string, error) { allowed.Store(false); return "result [1]", nil }
	res, err := e.Query(ctx, p, r)
	if err == nil || res.Answer != "" || len(res.Members) != 0 {
		t.Fatalf("revoked result %+v %v", res, err)
	}
	allowed.Store(true)
	r.RequestID = "changed"
	e.model = func(context.Context, string) (string, error) {
		hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
		if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "next", []string{m.ID}, nil); err != nil {
			t.Fatal(err)
		}
		return "old [1]", nil
	}
	res, err = e.Query(ctx, p, r)
	if err != nil || !res.Changed || res.Answer != "" {
		t.Fatalf("old result %+v %v", res, err)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
}

func TestSideQueryRichProgressAndGroupPrivacy(t *testing.T) {
	e, _, hub, _, ch, top, m := fixture(t)
	ctx := context.Background()
	workDir := m.WorkDir
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "修复登录重试逻辑", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	hub.OnPlanUpdate(ch.ID, top.ID, m.ID, []acp.PlanItem{
		{Content: "分析 " + workDir + "/internal/auth/retry.go", Status: "completed"},
		{Content: "补充单元测试", Status: "in_progress"},
		{Content: "提交检查", Status: "pending"},
	})
	hub.OnThoughtUpdate(ch.ID, top.ID, m.ID, "已定位重试计数器问题，准备补用例。\nAPI_KEY=sk-secret")
	nowMs := time.Now().UnixMilli()
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, channels.ToolSummary{
		CallID: "t1", Name: workDir + "/internal/auth/retry.go", Kind: "read", Status: "completed",
		StartedMs: nowMs - 5000, EndedMs: nowMs - 4700,
	})
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, channels.ToolSummary{
		CallID: "t2", Name: "read .env.local", Kind: "read", Status: "completed",
		StartedMs: nowMs - 4600, EndedMs: nowMs - 4500,
	})
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, channels.ToolSummary{
		CallID: "t3", Name: "cat /etc/passwd", Kind: "read", Status: "completed",
		StartedMs: nowMs - 4400, EndedMs: nowMs - 4300,
	})
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, channels.ToolSummary{
		CallID: "t4", Name: "bash", Kind: "execute", Status: "failed",
		Command: "go test ./internal/auth/", Output: "ok setup\nFAIL: TestRetry timeout",
		StartedMs: nowMs - 4200, EndedMs: nowMs - 3000,
	})
	hub.OnToolUpdate(ch.ID, top.ID, m.ID, channels.ToolSummary{
		CallID: "t5", Name: "bash", Kind: "execute", Status: "running",
		Command: "go test ./internal/sidequery/", StartedMs: nowMs - 3000,
	})

	// Desktop / non-group: full sanitized progress.
	res, err := e.Query(ctx, Principal{Key: "desktop"}, Request{RequestID: "rich", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "progress"})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Text()
	for _, want := range []string{
		"任务：修复登录重试逻辑",
		"当前阶段：正在执行 go test ./internal/sidequery/",
		"计划进度（1/3）：",
		"✓ 分析 internal/auth/retry.go",
		"▶ 补充单元测试",
		"○ 提交检查",
		"本轮步骤（读 3 · 执行 2 · 1 失败）：",
		"✓ 读取 internal/auth/retry.go",
		"✗ 执行 go test ./internal/auth/",
		"报错：FAIL: TestRetry timeout",
		"▶ 执行 go test ./internal/sidequery/",
		"最近思考：已定位重试计数器问题",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("desktop progress missing %q in:\n%s", want, text)
		}
	}
	for _, forbid := range []string{workDir, ".env.local", "/etc/passwd", "sk-secret"} {
		if strings.Contains(text, forbid) {
			t.Errorf("desktop progress leaked %q in:\n%s", forbid, text)
		}
	}

	// Group chat: strict privacy — no task, plan, steps, thought, queue, or commands/paths.
	gres, err := e.Query(ctx, Principal{Key: "group", Group: true}, Request{RequestID: "grp", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "progress"})
	if err != nil {
		t.Fatal(err)
	}
	gtext := gres.Text()
	if !strings.Contains(gtext, "工具分布：读 3 · 执行 2 · 1 失败") {
		t.Errorf("group progress missing safe tool breakdown:\n%s", gtext)
	}
	for _, forbid := range []string{"修复登录重试逻辑", "补充单元测试", "internal/auth/retry.go", "go test", "TestRetry timeout", "已定位重试计数器问题", "排队"} {
		if strings.Contains(gtext, forbid) {
			t.Errorf("group progress leaked %q in:\n%s", forbid, gtext)
		}
	}

	// Direction 2: /btw with NO visible assistant text yet still gets plan, thought, and steps.
	e.model = func(_ context.Context, prompt string) (string, error) {
		for _, want := range []string{
			"任务：修复登录重试逻辑",
			"计划进度（1/3）：",
			"最近思考：已定位重试计数器问题",
			"步骤 #1 [completed] 读取 internal/auth/retry.go",
			"步骤 #4 [failed] 执行 go test ./internal/auth/",
			"错误：FAIL: TestRetry timeout",
			"步骤 #5 [running] 执行 go test ./internal/sidequery/",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("model prompt missing %q:\n%s", want, prompt)
			}
		}
		for _, forbid := range []string{workDir, ".env.local", "/etc/passwd", "sk-secret"} {
			if strings.Contains(prompt, forbid) {
				t.Errorf("model prompt leaked %q:\n%s", forbid, prompt)
			}
		}
		return "已完成读取并定位问题 [1][2]，测试出现超时报错 [6]，正在重跑 [7]。", nil
	}
	ares, err := e.Query(ctx, Principal{Key: "desktop"}, Request{RequestID: "ai-prog", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "现在到哪一步了？"})
	if err != nil {
		t.Fatal(err)
	}
	if ares.Answer == "" || ares.Degraded != "" {
		t.Fatalf("expected AI answer without degradation: %+v", ares)
	}
	atext := ares.Text()
	headerPart, _, found := strings.Cut(atext, ares.Answer)
	if !found {
		t.Fatalf("AI reply text missing answer:\n%s", atext)
	}
	if strings.Contains(headerPart, "本轮步骤（") || strings.Contains(headerPart, "计划进度（") {
		t.Errorf("AI reply member header should not duplicate full plan/steps:\n%s", headerPart)
	}
	if !strings.Contains(headerPart, "当前阶段：正在执行 go test ./internal/sidequery/") {
		t.Errorf("AI reply text missing phase:\n%s", atext)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
}
func TestSideJobsCancelIndependentQuery(t *testing.T) {
	e, _, hub, _, ch, top, m := fixture(t)
	ctx := context.Background()
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "task", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	entered, done := make(chan struct{}), make(chan struct{})
	e.model = func(ctx context.Context, _ string) (string, error) {
		close(entered)
		<-ctx.Done()
		close(done)
		return "", ctx.Err()
	}
	j := NewJobs(e)
	defer j.Close()
	p := Principal{Key: "desktop"}
	r := Request{RequestID: "job", ChannelID: ch.ID, TopicID: top.ID, MemberID: m.ID, Kind: "btw", Question: "why"}
	if err := j.Start(p, r); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("model did not start")
	}
	j.Cancel(Principal{Key: "other"}, r.RequestID)
	select {
	case <-done:
		t.Fatal("other actor cancelled")
	default:
	}
	j.Cancel(p, r.RequestID)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("model not cancelled")
	}
	status, err := j.Poll(p, r.RequestID)
	if err != nil || !status.Done || status.Error != "cancelled" || hub.MemberStatus(ch.ID, top.ID, m.ID).State != channels.MemberRunning {
		t.Fatalf("%+v %v", status, err)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")
}
