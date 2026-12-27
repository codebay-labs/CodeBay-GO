package channels

import (
	"context"
	"sync"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestChangeEventReasons(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()

	var mu sync.Mutex
	var events []ChangeEvent
	h.SetOnEvent(func(ev ChangeEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	popReasons := func() []protocol.EventReason {
		mu.Lock()
		defer mu.Unlock()
		out := make([]protocol.EventReason, 0, len(events))
		for _, ev := range events {
			if ev.Reason != "" {
				out = append(out, ev.Reason)
			}
		}
		events = nil
		return out
	}
	hasReason := func(list []protocol.EventReason, want protocol.EventReason) bool {
		for _, r := range list {
			if r == want {
				return true
			}
		}
		return false
	}

	// Normal turn completion emits ReasonTurnComplete.
	msg, err := h.SendUserMessage(ctx, c.ID, top.ID, "完成这个任务")
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	_ = popReasons()
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "已完成")
	if got := popReasons(); !hasReason(got, protocol.ReasonTurnComplete) {
		t.Fatalf("expected %q on turn done, got %v", protocol.ReasonTurnComplete, got)
	}

	// Turn failure emits ReasonTurnFailed.
	_, err = h.SendUserMessage(ctx, c.ID, top.ID, "触发失败")
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	_ = popReasons()
	h.OnTurnError(c.ID, top.ID, a.ID, "boom")
	if got := popReasons(); !hasReason(got, protocol.ReasonTurnFailed) {
		t.Fatalf("expected %q on turn error, got %v", protocol.ReasonTurnFailed, got)
	}

	// Cancel emits ReasonTurnCancelled.
	_, err = h.SendUserMessage(ctx, c.ID, top.ID, "触发取消")
	if err != nil {
		t.Fatal(err)
	}
	d.pop()
	_ = popReasons()
	h.CancelTopic(c.ID, top.ID)
	if got := popReasons(); !hasReason(got, protocol.ReasonTurnCancelled) {
		t.Fatalf("expected %q on cancel, got %v", protocol.ReasonTurnCancelled, got)
	}

	// ResetTopicMember emits ReasonReset (a state-sync reason, not a turn transition).
	_ = popReasons()
	if err := h.ResetTopicMember(c.ID, top.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if got := popReasons(); !hasReason(got, protocol.ReasonReset) {
		t.Fatalf("expected %q on reset, got %v", protocol.ReasonReset, got)
	}

	// EditAndRerun emits ReasonRewind (a state-sync reason).
	_ = popReasons()
	_, last, err := h.store.EditPreview(top.ID, msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.EditAndRerun(ctx, EditRequest{
		ChannelID:        c.ID,
		TopicID:          top.ID,
		MessageID:        msg.ID,
		Original:         msg.Text,
		Text:             "修改后的任务",
		ConfirmedThrough: last,
	}); err != nil {
		t.Fatal(err)
	}
	if got := popReasons(); !hasReason(got, protocol.ReasonRewind) {
		t.Fatalf("expected %q on edit-and-rerun, got %v", protocol.ReasonRewind, got)
	}

	// Verify semantic classification helpers.
	if !protocol.IsTurnTransition(protocol.ReasonTurnComplete) || !protocol.IsTurnTransition(protocol.ReasonTurnFailed) {
		t.Fatal("expected turn completion/failure to be turn transitions")
	}
	if protocol.IsTurnTransition(protocol.ReasonTurnCancelled) {
		t.Fatal("expected turn cancel to not trigger completion-style turn transition side effects")
	}
	if protocol.IsTurnTransition(protocol.ReasonReset) || protocol.IsTurnTransition(protocol.ReasonRewind) || protocol.IsTurnTransition(protocol.ReasonReconnectSync) {
		t.Fatal("state-sync reasons must not be classified as turn transitions")
	}
	if !protocol.IsStateSync(protocol.ReasonReset) || !protocol.IsStateSync(protocol.ReasonRewind) || !protocol.IsStateSync(protocol.ReasonReconnectSync) {
		t.Fatal("expected reset/rewind/reconnect_sync to be classified as state-sync")
	}
}
