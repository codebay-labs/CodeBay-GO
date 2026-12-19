package channels

import (
	"context"
	"testing"
)

func TestTurnLifecycleStops(t *testing.T) {
	for _, action := range []string{"cancel", "topic", "reset", "endpoint"} {
		t.Run(action, func(t *testing.T) {
			h, d, ch, top, m, _ := team(t)
			if _, err := h.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "test", []string{m.ID}, nil); err != nil {
				t.Fatal(err)
			}
			req, ok := d.pop()
			if !ok {
				t.Fatal("no turn")
			}
			h.OnStreamText(ch.ID, top.ID, m.ID, "partial", true)
			for range 51 {
				if _, err := h.store.AppendMessage(Message{ChannelID: ch.ID, TopicID: top.ID, SenderType: SenderUser, Text: "later", Status: MessageDone}); err != nil {
					t.Fatal(err)
				}
			}
			switch action {
			case "cancel":
				h.CancelMember(ch.ID, top.ID, m.ID)
			case "topic":
				h.CancelTopic(ch.ID, top.ID)
			case "reset":
				if err := h.ResetTopicMember(ch.ID, top.ID, m.ID); err != nil {
					t.Fatal(err)
				}
			case "endpoint":
				h.NotifyMemberEndpointChanged(ch.ID, m.ID)
			}
			if err := h.store.updateStream(req.MessageID, "late", nil); err != nil {
				t.Fatal(err)
			}
			msgs, err := h.store.ListTopicMessages(top.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			w, err := h.store.Workspace(top.ID)
			if err != nil || w.Running != 0 || h.MemberStatus(ch.ID, top.ID, m.ID).State != MemberIdle {
				t.Fatalf("live after stop: %d %v", w.Running, err)
			}
			for _, msg := range msgs {
				if msg.ID == req.MessageID {
					if msg.Status != MessageCancelled || msg.Text != "partial" {
						t.Fatal(msg)
					}
					return
				}
			}
			t.Fatal("lost original message")
		})
	}
}

func TestTurnLifecycleRetryRejectsLateCallbacks(t *testing.T) {
	h, d, ch, top, m, _ := team(t)
	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "original", []string{m.ID}, nil); err != nil {
		t.Fatal(err)
	}
	old, _ := d.pop()
	h.CancelMember(ch.ID, top.ID, m.ID)
	if err := h.ResendMessage(ctx, ch.ID, top.ID, old.MessageID); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok || old.Attempt == next.Attempt || next.MessageID != old.MessageID {
		t.Fatal("expected a distinct attempt on the original message")
	}
	h.FailAttempt(ch.ID, top.ID, m.ID, old.Attempt, "late failure")
	h.CompleteAttempt(ctx, ch.ID, top.ID, m.ID, old.Attempt, "stale reply", 0, nil)
	if !h.IsActiveAttempt(next.SessionKey, next.Attempt) {
		t.Fatal("stale callback closed retry")
	}
	h.CompleteAttempt(ctx, ch.ID, top.ID, m.ID, next.Attempt, "current reply", 0, nil)
	h.FailAttempt(ch.ID, top.ID, m.ID, next.Attempt, "duplicate terminal event")
	msgs, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil || len(msgs) != 2 || msgs[1].Text != "current reply" || msgs[1].Status != MessageDone {
		t.Fatal(err, msgs)
	}
}
