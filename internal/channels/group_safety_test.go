package channels

import (
	"context"
	"strings"
	"testing"
)

func TestWorktreeTracksEffectiveEndpoint(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	c = workerChannel(t, h, c)
	top.IsolationMode = IsolationWorktree
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	iso := &fakeIsolator{}
	h.SetWorkspaceIsolator(iso)
	run := func(dir string, calls int) {
		t.Helper()
		if _, err := h.SendUserMessageWithMentions(context.Background(), c.ID, top.ID, "edit", []string{a.ID}, nil); err != nil {
			t.Fatal(err)
		}
		req, ok := d.pop()
		if !ok || !strings.HasPrefix(req.EffectiveWorkDir, dir+"/.codebay-worktrees/") || iso.calls != calls {
			t.Fatalf("dir=%q calls=%d, want worktree under %s with %d provisions", req.EffectiveWorkDir, iso.calls, dir, calls)
		}
		if calls >= 3 && (!req.ResetSession || req.ResumeSessionID != "") {
			t.Fatal("reused old endpoint session")
		}
		h.OnSessionID(c.ID, top.ID, a.ID, "session-id")
		h.OnTurnDone(context.Background(), c.ID, top.ID, a.ID, "done")
	}
	run(a.WorkDir, 1)
	run(a.WorkDir, 1)
	a.WorkDir = "/another-repo"
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	h.NotifyMemberEndpointChanged(c.ID, a.ID)
	run(a.WorkDir, 2)
	top.WorkDirOverrides = map[string]string{a.ID: "/override"}
	if _, err := h.store.UpdateTopic(top); err != nil {
		t.Fatal(err)
	}
	run("/override", 3)
	a.Remote = "another-host"
	if _, _, err := h.store.UpdateMember(a); err != nil {
		t.Fatal(err)
	}
	run("/override", 4)
	if len(iso.removed) != 0 {
		t.Fatal("old checkout may contain uncommitted changes")
	}
}

func TestChannelSharingThreadOrigin(t *testing.T) {
	h, d, c, _, _, b := team(t)
	main, _ := c.MainTopic()
	p, err := h.store.AppendMessage(Message{ChannelID: c.ID, TopicID: main.ID, SenderType: SenderUser, Text: "PRIVATE_TITLE " + strings.Repeat("x", 50) + " PRIVATE_BODY", Status: MessageDone})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := h.store.FindOrCreateMessageThread(c.ID, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, off := range []bool{false, true} {
		c.Collaboration.DisableSharedChat = off
		if _, err := h.store.UpdateChannel(c); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SendUserMessageWithMentions(context.Background(), c.ID, thread.ID, "current", []string{b.ID}, nil); err != nil {
			t.Fatal(err)
		}
		req, ok := d.pop()
		if !ok || !strings.Contains(req.Prompt, "current") {
			t.Fatal("missing turn")
		}
		if off && (!req.ResetSession || strings.Contains(req.Prompt, "PRIVATE_") || strings.Contains(req.Topic.Title, "PRIVATE_")) {
			t.Fatal("parent content leaked with chat sharing off")
		}
		if !off && !strings.Contains(req.Prompt, "PRIVATE_BODY") {
			t.Fatal("shared parent missing")
		}
		h.OnTurnDone(context.Background(), c.ID, thread.ID, b.ID, "done")
	}
}

func TestGroupHistoryBoundedAndRetrievable(t *testing.T) {
	h, d, c, _, _, b := team(t)
	top, _ := c.MainTopic()
	ctx := context.Background()
	var cited Message
	for i := 0; i < 100; i++ {
		text := strings.Repeat("文", 2000)
		switch i {
		case 1:
			text = "explicit-old-reference"
		case 2:
			text = "omitted-old-message"
		case 99:
			text = "most-recent"
		}
		msg, err := h.store.AppendMessage(Message{ChannelID: c.ID, TopicID: top.ID, SenderType: SenderUser, Text: text, Status: MessageDone})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			cited = msg
		}
	}
	body := strings.Repeat("本", 14000) + " END"
	if _, err := h.SendUserReply(ctx, c.ID, top.ID, body, []string{b.ID}, nil, false, cited.ID); err != nil {
		t.Fatal(err)
	}
	r, ok := d.pop()
	if !ok || !strings.Contains(r.Prompt, body) || !strings.Contains(r.Prompt, "most-recent") || !strings.Contains(r.Prompt, "explicit-old-reference") {
		t.Fatal("lost current turn, recent history or explicit citation")
	}
	if strings.Contains(r.Prompt, "omitted-old-message") || strings.Count(r.Prompt, "文") > 13000 {
		t.Fatalf("unbounded history: %d runes", len([]rune(r.Prompt)))
	}
	h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "done")
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "@qa continue"); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok || strings.Contains(next.Prompt, "most-recent") || strings.Contains(next.Prompt, body) {
		t.Fatal("old delta repeated")
	}
	if found, err := h.store.Search(top.ID, "omitted-old-message"); err != nil || !strings.Contains(found, "omitted-old-message") {
		t.Fatal("history must remain searchable", err)
	}
}

func TestGroupHistoryRetainsRelayRootOutsideWindow(t *testing.T) {
	h, d, c, top, a, b := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "goal"); err != nil {
		t.Fatal(err)
	}
	d.pop()
	original := strings.Repeat("甲", 13000) + " ROOT_END"
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, original); err != nil {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "first")
	d.pop()
	for range 40 {
		if _, err := h.store.AppendMessage(Message{ChannelID: c.ID, TopicID: top.ID, SenderType: SenderUser, Text: "short-history"}); err != nil {
			t.Fatal(err)
		}
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa check-it]]")
	r, ok := d.pop()
	if !ok || r.Member.ID != b.ID || !strings.Contains(r.Prompt, original) || !strings.Contains(r.Prompt, "check-it") || strings.Count(r.Prompt, "short-history") > 24 {
		t.Fatal("relay must retain the root and trigger with bounded history")
	}
}
