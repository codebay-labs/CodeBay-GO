package channels

import (
	"context"
	"strings"
	"testing"
	"time"
)

const quotaWarning = "⚠️ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 2h10m32s."

func quotaTeam(t *testing.T) (*Hub, *fakeDriver, Channel, Topic, Member, Member) {
	t.Helper()
	h, d, ch, top, a := imagesTestHub(t)
	b, err := h.store.AddMember(Member{ChannelID: ch.ID, Handle: "backup", DisplayName: "备用开发", AgentKind: "codex", WorkDir: a.WorkDir, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ch, err = h.store.GetChannel(ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	return h, d, ch, top, a, b
}

func TestQuotaWarningFailoverContinuesOriginalTask(t *testing.T) {
	h, d, ch, top, a, b := quotaTeam(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	root, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "实现任务，保留现有改动", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, ok := d.pop()
	if !ok {
		t.Fatal("missing original turn")
	}
	h.OnToolUpdate(ch.ID, top.ID, a.ID, ToolSummary{CallID: "edit", Name: "修改文件", Status: "completed"})
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, first.Attempt, "已修改 main.go\n"+quotaWarning, 0, nil)
	next, ok := d.pop()
	if !ok || next.Member.ID != b.ID || next.EffectiveWorkDir != first.EffectiveWorkDir {
		t.Fatalf("missing safe takeover: %+v", next)
	}
	for _, part := range []string{"实现任务，保留现有改动", "main.go", "修改文件", "Automatic takeover"} {
		if !strings.Contains(next.Prompt, part) {
			t.Fatalf("missing %q in handoff prompt: %s", part, next.Prompt)
		}
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || w.Turn(first.MessageID).Status != MessageError || w.Turn(next.MessageID).Root != root.ID {
		t.Fatalf("wrong root or terminal state: %+v %v", w, err)
	}
	rt := h.MemberStatus(ch.ID, top.ID, a.ID)
	if rt.State != MemberQuota || time.Until(rt.UnavailableUntil) < 2*time.Hour {
		t.Fatalf("incorrect cooldown: %+v", rt)
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, first.Attempt, quotaWarning, 0, nil)
	if _, ok := d.pop(); ok {
		t.Fatal("late completion repeated takeover")
	}
}

func TestQuotaFailoverDoesNotTreatQuotedWarningAsFailure(t *testing.T) {
	h, d, ch, top, a, _ := quotaTeam(t)
	ctx := context.Background()
	_, _ = h.SendUserMessage(ctx, ch.ID, top.ID, "解释错误")
	first, _ := d.pop()
	h.CompleteAttempt(ctx, ch.ID, top.ID, a.ID, first.Attempt, "错误示例：\n```text\n"+quotaWarning+"\n```", 0, nil)
	if _, ok := d.pop(); ok {
		t.Fatal("quoted warning triggered failover")
	}
	if rt := h.MemberStatus(ch.ID, top.ID, a.ID); rt.State != MemberIdle {
		t.Fatal(rt)
	}
}

func TestQuotaFailoverHonorsDirectMode(t *testing.T) {
	h, d, ch, top, a, _ := quotaTeam(t)
	ch.Collaboration.Mode = "direct"
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	_, _ = h.SendUserMessage(context.Background(), ch.ID, top.ID, "任务")
	first, _ := d.pop()
	h.FailAttempt(ch.ID, top.ID, a.ID, first.Attempt, "insufficient_quota")
	if _, ok := d.pop(); ok {
		t.Fatal("direct mode started automatic takeover")
	}
}

func TestQuotaFailoverAvoidsRedeliveryAcrossTopics(t *testing.T) {
	h, d, ch, top, a, b := quotaTeam(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	_, _ = h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "任务一", []string{a.ID}, nil)
	first, _ := d.pop()
	h.FailAttempt(ch.ID, top.ID, a.ID, first.Attempt, "insufficient_quota")
	next, ok := d.pop()
	if !ok || next.Member.ID != b.ID {
		t.Fatal("no takeover")
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, b.ID, next.Attempt, "已完成", 0, nil)
	other, err := h.store.CreateTopic(Topic{ChannelID: ch.ID, Title: "另一任务"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.SendUserMessageWithMentions(ctx, ch.ID, other.ID, "任务二", []string{a.ID}, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, ok := d.pop()
	if !ok || second.Member.ID != b.ID || second.Topic.ID != other.ID {
		t.Fatalf("cooling member got another task: %+v", second)
	}
}

func TestQuotaFailoverQueueAndCompletion(t *testing.T) {
	h, d, ch, top, a, b := quotaTeam(t)
	ch = workerChannel(t, h, ch)
	ctx := context.Background()
	root, _ := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "修复第一处", []string{a.ID}, nil)
	first, _ := d.pop()
	follow, _ := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "修复第二处", []string{a.ID}, nil)
	h.FailAttempt(ch.ID, top.ID, a.ID, first.Attempt, "insufficient_quota")
	next, ok := d.pop()
	if !ok || next.Member.ID != b.ID || h.MemberStatus(ch.ID, top.ID, b.ID).Queued != 1 {
		t.Fatal("queued request lost on quota failure")
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, b.ID, next.Attempt, "[[完成:修复第一处]]", 0, nil)
	later, ok := d.pop()
	if !ok || later.Member.ID != b.ID || !strings.Contains(later.Prompt, "修复第二处") {
		t.Fatal("queued task did not continue")
	}
	w, err := h.store.Workspace(top.ID)
	if err != nil || w.Turn(later.MessageID).Root != follow.ID {
		t.Fatal(err, w.Turn(later.MessageID))
	}
	for _, rel := range w.TaskRelations() {
		if rel.RootID == root.ID && rel.Status != "完成" {
			t.Fatal("replaced failure still controls task status", rel)
		}
	}
	if err := h.ResendMessage(ctx, ch.ID, top.ID, first.MessageID); err == nil {
		t.Fatal("accepted duplicate retry of handed-off task")
	}
}

func TestQuotaFailoverNoUnsafeWorktreeTakeover(t *testing.T) {
	h, d, ch, top, a, _ := quotaTeam(t)
	ch.IsolationMode = IsolationWorktree
	if _, err := h.store.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}
	h.SetWorkspaceIsolator(&fakeIsolator{})
	ctx := context.Background()
	_, _ = h.SendUserMessage(ctx, ch.ID, top.ID, "修复任务")
	first, _ := d.pop()
	h.FailAttempt(ch.ID, top.ID, a.ID, first.Attempt, "insufficient_quota")
	if _, ok := d.pop(); ok {
		t.Fatal("unsafe forced-worktree takeover")
	}
	restarted := NewHub(h.store, d, nil)
	if rt := restarted.MemberStatus(ch.ID, top.ID, a.ID); rt.State != MemberQuota {
		t.Fatal("cooldown not persisted", rt)
	}
}

func TestQuotaFailoverPreservesReadOnly(t *testing.T) {
	h, d, ch, top, a, _ := quotaTeam(t)
	ch = workerChannel(t, h, ch)
	top.ExecMode = "read_only"
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	_, _ = h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "检查日志", []string{a.ID}, nil)
	first, _ := d.pop()
	if !first.ReadOnly {
		t.Fatal("original read-only task not recognized")
	}
	h.FailAttempt(ch.ID, top.ID, a.ID, first.Attempt, "insufficient_quota")
	next, ok := d.pop()
	if !ok || !next.ReadOnly {
		t.Fatal("takeover widened task scope")
	}
}

func TestQuotaFailureRequiresProviderDiagnostic(t *testing.T) {
	for _, message := range []string{"disk quota exceeded", "429 too many requests", "connection refused"} {
		if quotaFailure(message) {
			t.Fatalf("non-billing error classified as quota: %s", message)
		}
	}
	if quotaReplyError("partial\n⚠️ Individual quota reached.\nResets in 2h10m32s.") == "" {
		t.Fatal("split warning not recognized")
	}
}
