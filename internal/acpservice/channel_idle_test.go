package acpservice

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

func TestChannelIdleProgressAndApproval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var failed []StatusEvent
		s := &Service{emit: func(_ string, payload any) {
			if e, ok := payload.(StatusEvent); ok && e.Status == StatusFailed {
				failed = append(failed, e)
			}
		}}
		sess := &Session{status: StatusRunning, channelAttempt: "first", timeline: acp.NewTimeline()}
		s.watchChannelPromptLocked(sess)
		for _, update := range []acp.Update{
			{SessionUpdate: "agent_message_chunk", Content: []byte(`{"type":"text","text":"hello"}`)},
			{SessionUpdate: "agent_thought_chunk", Content: []byte(`{"type":"text","text":"thinking"}`)},
			{SessionUpdate: "tool_call", ToolCallID: "one", Title: "read", Status: "in_progress"},
		} {
			time.Sleep(4 * time.Minute)
			s.onUpdate(sess, update)
		}
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		if sess.closed {
			t.Fatal("timed out while making progress")
		}
		sess.mu.Lock()
		sess.status = StatusNeedsInput
		sess.mu.Unlock()
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		if sess.closed {
			t.Fatal("timed out during approval")
		}
		sess.mu.Lock()
		sess.status = StatusRunning
		sess.noteProgressLocked()
		sess.mu.Unlock()
		time.Sleep(channelIdleTimeout - time.Second)
		s.onUpdate(sess, acp.Update{SessionUpdate: "usage_update"})
		synctest.Wait()
		sess.mu.Lock()
		closed := sess.closed
		sess.mu.Unlock()
		if closed {
			t.Fatal("early timeout")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if !sess.closed || sess.idleTimer != nil || len(failed) != 1 || failed[0].Error != ChannelIdleError || failed[0].ChannelAttempt != "first" {
			t.Fatalf("missing timeout: %+v", failed)
		}
	})
}

func TestChannelIdleStopAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Service{emit: func(string, any) {}}
		sess := &Session{status: StatusRunning, timeline: acp.NewTimeline()}
		s.watchChannelPromptLocked(sess)
		if sess.idleTimer != nil {
			t.Fatal("ordinary prompt got channel timeout")
		}
		sess.channelAttempt = "first"
		s.watchChannelPromptLocked(sess)
		time.Sleep(4 * time.Minute)
		sess.mu.Lock()
		sess.stopIdleTimerLocked()
		sess.channelAttempt = "retry"
		s.watchChannelPromptLocked(sess)
		sess.mu.Unlock()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if sess.closed {
			t.Fatal("old timer closed retry")
		}
		sess.mu.Lock()
		sess.stopIdleTimerLocked()
		sess.mu.Unlock()
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		if sess.closed {
			t.Fatal("stopped timer failed the turn")
		}
	})
}
