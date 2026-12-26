package channels

import (
	"context"
	"strings"
	"testing"
)

func TestQueuedFollowUpsRunFIFOAndSupportPromoteRemoveImmediate(t *testing.T) {
	ctx := context.Background()
	hub, drv, ch, top, m := imagesTestHub(t)
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "第一轮", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if req, ok := drv.pop(); !ok || !strings.Contains(req.Prompt, "第一轮") {
		t.Fatalf("first turn missing: %+v (ok=%v)", req, ok)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "等待 A", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "等待 B", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	rt := hub.MemberStatus(ch.ID, top.ID, m.ID)
	if rt.Queued != 2 || len(rt.Queue) != 2 || rt.Queue[0].Text != "等待 A" || rt.Queue[1].Text != "等待 B" {
		t.Fatalf("queue snapshot = %+v", rt)
	}
	// Promote the second item: it moves to the front and interrupts the current turn.
	hub.PromoteQueued(ch.ID, top.ID, m.ID, rt.Queue[1].ID)
	if len(drv.canceled) != 1 {
		t.Fatalf("canceled = %v, want one interrupt", drv.canceled)
	}
	rt = hub.MemberStatus(ch.ID, top.ID, m.ID)
	if len(rt.Queue) != 2 || rt.Queue[0].Text != "等待 B" || rt.Queue[1].Text != "等待 A" {
		t.Fatalf("promoted queue = %+v", rt.Queue)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成 1")
	req, ok := drv.pop()
	if !ok || !strings.Contains(req.Prompt, "等待 B") || strings.Contains(req.Prompt, "等待 A") {
		t.Fatalf("promoted turn prompt = %q (ok=%v)", req.Prompt, ok)
	}
	// Removing the remaining queued follow-up must prevent it from replaying later.
	rt = hub.MemberStatus(ch.ID, top.ID, m.ID)
	if len(rt.Queue) != 1 || rt.Queue[0].Text != "等待 A" {
		t.Fatalf("queue after drain = %+v", rt.Queue)
	}
	hub.RemoveQueued(ch.ID, top.ID, m.ID, rt.Queue[0].ID)
	if rt = hub.MemberStatus(ch.ID, top.ID, m.ID); rt.Queued != 0 {
		t.Fatalf("queue after remove = %+v", rt)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成 B")
	if req, ok := drv.pop(); ok {
		t.Fatalf("removed queued message still ran: %q", req.Prompt)
	}
	// Immediate send while busy interrupts and runs before earlier waiting items.
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "当前轮", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := drv.pop(); !ok {
		t.Fatal("current turn missing")
	}
	if _, err := hub.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "等待 D", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.SendUserMessageWithOptions(ctx, ch.ID, top.ID, "立即 E", []string{m.ID}, nil, true); err != nil {
		t.Fatal(err)
	}
	if len(drv.canceled) != 2 {
		t.Fatalf("canceled = %v, want immediate interrupt", drv.canceled)
	}
	rt = hub.MemberStatus(ch.ID, top.ID, m.ID)
	if len(rt.Queue) != 2 || rt.Queue[0].Text != "立即 E" || rt.Queue[1].Text != "等待 D" {
		t.Fatalf("immediate queue = %+v", rt.Queue)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成当前")
	req, ok = drv.pop()
	if !ok || !strings.Contains(req.Prompt, "立即 E") || strings.Contains(req.Prompt, "等待 D") {
		t.Fatalf("immediate turn prompt = %q (ok=%v)", req.Prompt, ok)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成立即")
	req, ok = drv.pop()
	if !ok || !strings.Contains(req.Prompt, "等待 D") {
		t.Fatalf("waiting turn prompt = %q (ok=%v)", req.Prompt, ok)
	}
	hub.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "完成等待")
}

func TestQueueContinuesHumanFollowupsAfterFailure(t *testing.T) {
	h, d, c, top, a := imagesTestHub(t)
	ctx := context.Background()
	for _, s := range []string{"original", "followup-one", "followup-two"} {
		if _, err := h.SendUserMessage(ctx, c.ID, top.ID, s); err != nil {
			t.Fatal(err)
		}
	}
	first, _ := d.pop()
	h.OnTurnError(c.ID, top.ID, a.ID, "connection reset by peer")
	m, err := h.store.GetMessage(first.MessageID)
	if err != nil || m.Status != MessageError {
		t.Fatal("missing original failure", err)
	}
	next, ok := d.pop()
	if !ok || !strings.Contains(next.Prompt, "followup-one") || strings.Contains(next.Prompt, "followup-two") {
		t.Fatal("first follow-up lost or merged")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	last, ok := d.pop()
	if !ok || !strings.Contains(last.Prompt, "followup-two") {
		t.Fatal("second follow-up lost")
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	if _, ok := d.pop(); ok {
		t.Fatal("unexpected replay")
	}
}

func TestLeaseRelayChecksPolicyOnWake(t *testing.T) {
	for _, policy := range []string{"paused", "resolved", "direct"} {
		t.Run(policy, func(t *testing.T) {
			h, d, c, top, a, b := team(t)
			ctx := context.Background()
			other, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "other"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SendUserMessage(ctx, c.ID, other.ID, "@qa hold"); err != nil {
				t.Fatal(err)
			}
			d.pop()
			if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "start"); err != nil {
				t.Fatal(err)
			}
			d.pop()
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "[[请求:@qa 核对变更]]")
			if h.MemberStatus(c.ID, top.ID, b.ID).State != MemberWaitingLock {
				t.Fatal("relay not waiting")
			}
			// A blocked relay must not starve the next unrelated writer.
			third, err := h.store.CreateTopic(Topic{ChannelID: c.ID, Title: "third"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.SendUserMessage(ctx, c.ID, third.ID, "@qa another task"); err != nil {
				t.Fatal(err)
			}
			switch policy {
			case "paused":
				h.SetTopicPaused(c.ID, top.ID, true)
			case "resolved":
				top.Status = TopicResolved
				_, err = h.store.UpdateTopic(top)
			case "direct":
				err = h.store.SetStopMode(top.ID, "direct")
			}
			if err != nil {
				t.Fatal(err)
			}
			h.OnTurnDone(ctx, c.ID, other.ID, b.ID, "done")
			req, ok := d.pop()
			if !ok || req.Topic.ID != third.ID || h.MemberStatus(c.ID, top.ID, b.ID).State != MemberIdle {
				t.Fatalf("wrong wakeup: %q, want %q", req.Topic.ID, third.ID)
			}
		})
	}
}

func TestLeaseImmediateBeforeWaitingTurn(t *testing.T) {
	for _, mode := range []string{"send", "promote"} {
		t.Run(mode, func(t *testing.T) {
			h, d, c, top, a, b := team(t)
			b.WorkDir = a.WorkDir
			if _, _, err := h.store.UpdateMember(b); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "@dev hold"); err != nil {
				t.Fatal(err)
			}
			d.pop()
			if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "@qa original-task"); err != nil {
				t.Fatal(err)
			}
			if h.MemberStatus(c.ID, top.ID, b.ID).State != MemberWaitingLock {
				t.Fatal("not waiting")
			}
			if _, err := h.SendUserMessageWithOptions(ctx, c.ID, top.ID, "priority-task", []string{b.ID}, nil, mode == "send"); err != nil {
				t.Fatal(err)
			}
			if mode == "promote" {
				q := h.MemberStatus(c.ID, top.ID, b.ID).Queue
				if len(q) != 1 {
					t.Fatal(q)
				}
				h.PromoteQueued(c.ID, top.ID, b.ID, q[0].ID)
			}
			if len(d.canceled) != 0 {
				t.Error("interrupted a turn that hasn't started")
			}
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
			for _, want := range []string{"priority-task", "original-task"} {
				r, ok := d.pop()
				if !ok || !strings.Contains(r.Prompt, want) || want == "priority-task" && strings.Contains(r.Prompt, "original-task") {
					t.Fatalf("wrong turn, expected %s", want)
				}
				h.OnTurnDone(ctx, c.ID, top.ID, b.ID, "finished")
				m, err := h.store.GetMessage(r.MessageID)
				if err != nil || m.Status != MessageDone {
					t.Fatalf("status=%s err=%v", m.Status, err)
				}
			}
		})
	}
}
