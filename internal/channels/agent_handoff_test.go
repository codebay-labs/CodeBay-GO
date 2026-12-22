package channels

import (
	"context"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestAgentHandoffAfterSwitch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		prefs Collaboration
	}{
		{"shared", Collaboration{}},
		{"private", Collaboration{DisableSharedChat: true}},
		{"no-files", Collaboration{DisableSharedFiles: true}},
		{"no-workspace", Collaboration{DisableSharedWorkspace: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, d, c, top, a, _ := team(t)
			ctx := context.Background()
			c.Collaboration = tc.prefs
			if _, err := h.store.UpdateChannel(c); err != nil {
				t.Fatal(err)
			}
			setAgent := func(kind string) {
				t.Helper()
				a.AgentKind = kind
				var err error
				a, _, err = h.store.UpdateMember(a)
				if err != nil {
					t.Fatal(err)
				}
				h.NotifyMemberEndpointChanged(c.ID, a.ID)
			}
			send := func(text string) TurnRequest {
				t.Helper()
				if _, err := h.SendUserMessageWithMentions(ctx, c.ID, top.ID, text, []string{a.ID}, nil); err != nil {
					t.Fatal(err)
				}
				r, ok := d.pop()
				if !ok {
					t.Fatal("missing request")
				}
				return r
			}
			setAgent("deepSeek")
			send("迁移图片链接")
			h.OnSessionID(c.ID, top.ID, a.ID, "previous-provider")
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "已完成旧链接替换")
			prior := send("验证改动")
			h.OnPlanUpdate(c.ID, top.ID, a.ID, []acp.PlanItem{{Status: "completed", Content: "修改转换函数"}, {Status: "in_progress", Content: "验证兼容性"}})
			h.OnToolUpdate(c.ID, top.ID, a.ID, ToolSummary{Name: "bash", Command: "go test ./sender", Status: "failed", Output: "TOKEN=hidden-secret\n" + strings.Repeat("x", 3000) + "\nFAIL TestOldPrefix"})
			h.OnStreamText(c.ID, top.ID, a.ID, "剩余边界用例", true)
			h.FailAttempt(c.ID, top.ID, a.ID, prior.Attempt, "连接中断")
			setAgent("omp")
			h = NewHub(h.store, d, nil)
			next := send("继续")
			if next.ResumeSessionID != "" || !next.ResetSession {
				t.Error("old provider session reused")
			}
			check := func(want string, visible bool) {
				t.Helper()
				if strings.Contains(next.Prompt, want) != visible {
					t.Errorf("expected %q visible=%v", want, visible)
				}
			}
			chat := tc.prefs.SharedChatEnabled()
			for _, s := range []string{"迁移图片链接", "已完成旧链接替换", "剩余边界用例", "deepSeek → omp"} {
				check(s, chat)
			}
			details := chat && tc.prefs.SharedWorkspaceEnabled() && tc.prefs.SharedFilesEnabled()
			for _, s := range []string{"修改转换函数", "in_progress", "验证兼容性", "go test ./sender", "FAIL TestOldPrefix", "连接中断"} {
				check(s, details)
			}
			check("hidden-secret", false)
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "接管完毕")
			warm := send("下一步")
			if strings.Contains(warm.Prompt, "已完成旧链接替换") || strings.Contains(warm.Prompt, "deepSeek → omp") {
				t.Error("handoff repeated on warm session")
			}
		})
	}
}

func TestAgentHandoffInterruptedRetry(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "更新转换逻辑"); err != nil {
		t.Fatal(err)
	}
	first, _ := d.pop()
	h.OnStreamText(c.ID, top.ID, a.ID, "已保存 sender.go", true)
	h.OnPlanUpdate(c.ID, top.ID, a.ID, []acp.PlanItem{{Status: "pending", Content: "检查空值"}})
	h.OnToolUpdate(c.ID, top.ID, a.ID, ToolSummary{Name: "edit", Status: "completed", Output: "写入成功"})
	h.OnThoughtUpdate(c.ID, top.ID, a.ID, "private-thought")
	a.AgentKind = "omp"
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	h.NotifyMemberEndpointChanged(c.ID, a.ID)
	if err := h.ResendMessage(ctx, c.ID, top.ID, first.MessageID); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok || !next.ResetSession {
		t.Fatal("missing fresh session")
	}
	for _, s := range []string{"cancelled", "已保存 sender.go", "检查空值", "写入成功", "更新转换逻辑"} {
		if !strings.Contains(next.Prompt, s) {
			t.Errorf("missing %q", s)
		}
	}
	if strings.Contains(next.Prompt, "private-thought") {
		t.Fatal("exposed thought")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "已处理空值")
	h.OnSessionID(c.ID, top.ID, a.ID, "omp-session")
	h = NewHub(h.store, d, nil)
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "继续"); err != nil {
		t.Fatal(err)
	}
	resumed, ok := d.pop()
	if !ok || resumed.ResetSession || resumed.ResumeSessionID != "omp-session" {
		t.Error("restarted agent switch after retry")
	}
}

func TestAgentHandoffBoundsHistory(t *testing.T) {
	h, d, c, top, a, b := team(t)
	for i := 0; i < 45; i++ {
		if _, err := h.store.AppendMessage(Message{ChannelID: c.ID, TopicID: top.ID, SenderType: SenderUser, Text: strings.Repeat("甲", 5000) + "此前要求"}); err != nil {
			t.Fatal(err)
		}
	}
	other, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "他处"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []Message{
		{TopicID: other.ID, SenderID: a.ID, Text: "其他话题回复"},
		{TopicID: top.ID, SenderID: b.ID, Status: MessageError, Text: "他人失败记录"},
		{TopicID: top.ID, SenderID: a.ID, Text: "先前进度"},
	} {
		m.ChannelID = c.ID
		m.SenderType = SenderMember
		m.SenderKind = "deepSeek"
		if _, err := h.store.AppendMessage(m); err != nil {
			t.Fatal(err)
		}
	}
	body := strings.Repeat("乙", 3000) + "本轮要求"
	if _, err := h.SendUserMessage(context.Background(), c.ID, top.ID, body); err != nil {
		t.Fatal(err)
	}
	r, ok := d.pop()
	if !ok || !strings.Contains(r.Prompt, body) || !strings.Contains(r.Prompt, "先前进度") || !strings.Contains(r.Prompt, "此前要求") {
		t.Fatal("missing context")
	}
	if strings.Contains(r.Prompt, "其他话题回复") || strings.Contains(r.Prompt, "他人失败记录") {
		t.Fatal("unrelated history")
	}
	if strings.Count(r.Prompt, "甲") > 42000 {
		t.Error("unbounded replay")
	}
}
