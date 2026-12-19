package channels

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestStreamThrottleCoalescesAndFlushesCleanly(t *testing.T) {
	h, d, ch, top, a, b := team(t)
	c, err := h.store.AddMember(Member{
		ChannelID: ch.ID, Handle: "ops", AgentKind: "codex", WorkDir: "/tmp/c", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	deltaCount := 0
	h.SetOnEvent(func(ev ChangeEvent) {
		if ev.Kind == ChangeStreamDelta {
			mu.Lock()
			deltaCount++
			mu.Unlock()
		}
	})

	ctx := context.Background()
	if _, err := h.SendUserMessageWithMentions(ctx, ch.ID, top.ID, "parallel stream", []string{a.ID, b.ID, c.ID}, nil); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		d.pop()
	}

	// Emit 100 chunks per member concurrently.
	var wg sync.WaitGroup
	for _, m := range []Member{a, b, c} {
		wg.Add(1)
		go func(mem Member) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				h.OnStreamText(ch.ID, top.ID, mem.ID, fmt.Sprintf("%d,", i), false)
			}
			h.OnToolUpdate(ch.ID, top.ID, mem.ID, ToolSummary{CallID: "t1", Name: "grep", Status: "running"})
		}(m)
	}
	wg.Wait()

	mu.Lock()
	gotDeltas := deltaCount
	mu.Unlock()
	if gotDeltas != 303 {
		t.Fatalf("expected 303 stream delta events, got %d", gotDeltas)
	}

	// Wait past one flush window and verify the coalesced DB snapshot has all chunks.
	time.Sleep(streamFlushInterval + 80*time.Millisecond)
	msgs, err := h.store.ListTopicMessages(top.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	streamed := 0
	for _, msg := range msgs {
		if msg.SenderType == SenderMember && msg.Status == MessageStreaming {
			streamed++
			if len(msg.Text) == 0 || msg.Text[len(msg.Text)-1] != ',' {
				t.Fatalf("flushed text truncated for %s: %q", msg.SenderHandle, msg.Text)
			}
			if len(msg.Tools) != 1 || msg.Tools[0].CallID != "t1" {
				t.Fatalf("flushed tools missing for %s: %+v", msg.SenderHandle, msg.Tools)
			}
		}
	}
	if streamed != 3 {
		t.Fatalf("expected 3 streaming messages, got %d", streamed)
	}

	// Cancel member c, finish a & b, and verify terminal status is not overwritten.
	h.CancelMember(ch.ID, top.ID, c.ID)
	h.OnTurnDone(ctx, ch.ID, top.ID, a.ID, "final-a")
	h.OnTurnDone(ctx, ch.ID, top.ID, b.ID, "final-b")
	time.Sleep(streamFlushInterval + 60*time.Millisecond)

	msgs, err = h.store.ListTopicMessages(top.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		switch msg.SenderID {
		case c.ID:
			if msg.Status != MessageCancelled {
				t.Fatalf("cancelled member status = %s, want cancelled", msg.Status)
			}
		case a.ID:
			if msg.Status != MessageDone || msg.Text != "final-a" {
				t.Fatalf("member a = (%s, %q), want (done, final-a)", msg.Status, msg.Text)
			}
		case b.ID:
			if msg.Status != MessageDone || msg.Text != "final-b" {
				t.Fatalf("member b = (%s, %q), want (done, final-b)", msg.Status, msg.Text)
			}
		}
	}
}
