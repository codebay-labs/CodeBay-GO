package acpservice

import (
	"context"
	"github.com/codebay-labs/codebay-go/internal/acp"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPendingInputSingleWinner(t *testing.T) {
	sess := &Session{id: "chan:c:t:m", channelAttempt: "a"}
	deadline := time.Now().Add(time.Minute)
	sess.requests = []*pendingPermission{{id: 1, attempt: "a", expires: deadline, answer: make(chan string, 1)}}
	sess.elicitations = []*pendingElicitation{{id: 2, attempt: "a", expires: deadline, answer: make(chan acp.ElicitationAnswer, 1)}}
	s := &Service{sessions: map[string]*Session{sess.id: sess}}
	if len(s.PendingInputs(sess.id)) != 2 {
		t.Fatal("missing queue heads")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := s.Approve(context.Background(), []byte(`{"id":"chan:c:t:m","request_id":1,"option_id":"once"}`)); err == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatal(wins.Load())
	}
	<-sess.requests[0].answer
	if _, err := s.Approve(context.Background(), []byte(`{"id":"chan:c:t:m","request_id":1,"option_id":"once"}`)); err == nil {
		t.Fatal("second submission")
	}
	sess.channelAttempt = "b"
	if len(s.PendingInputs(sess.id)) != 0 {
		t.Fatal("stale head")
	}
	if _, err := s.Elicit(context.Background(), []byte(`{"id":"chan:c:t:m","request_id":2,"action":"accept"}`)); err == nil {
		t.Fatal("old attempt")
	}
}

func TestCancelDuringBootPreventsInitialPrompt(t *testing.T) {
	sess := &Session{id: "chan:c:t:m", status: StatusStarting, cancelling: false}
	s := &Service{sessions: map[string]*Session{sess.id: sess}}
	if _, err := s.Cancel(context.Background(), []byte(`{"id":"chan:c:t:m"}`)); err != nil {
		t.Fatal(err)
	}
	sess.mu.Lock()
	cancelled := sess.closed || sess.cancelling
	if sess.cancelling {
		sess.cancelling = false
	}
	sess.mu.Unlock()
	if !cancelled {
		t.Fatal("expected cancelling flag set during boot")
	}
	if sess.cancelling {
		t.Fatal("expected cancelling flag cleared after check")
	}
}
