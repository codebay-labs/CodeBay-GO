package acpservice

import (
	"github.com/codebay-labs/codebay-go/internal/acp"
	"time"
)

// PendingInput exposes only actionable queue heads, without the session timeline.
type PendingInput struct {
	ID, Attempt string
	RequestID   int64
	Expires     time.Time
	Permission  *acp.PermissionRequest
	Question    *acp.ElicitationRequest
}

func (s *Service) PendingInputs(id string) (out []PendingInput) {
	sess := s.session(id)
	if sess == nil {
		return
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.closed {
		return
	}
	if len(sess.requests) > 0 {
		p := sess.requests[0]
		if !p.answered && p.attempt == sess.channelAttempt && time.Now().Before(p.expires) {
			req := p.request
			out = append(out, PendingInput{id, p.attempt, p.id, p.expires, &req, nil})
		}
	}
	if len(sess.elicitations) > 0 {
		p := sess.elicitations[0]
		if !p.answered && p.attempt == sess.channelAttempt && time.Now().Before(p.expires) {
			req := p.request
			out = append(out, PendingInput{id, p.attempt, p.id, p.expires, nil, &req})
		}
	}
	return
}
