package acpservice

import "time"

const channelIdleTimeout = 5 * time.Minute

// ChannelIdleError is persisted with the failed message for localized retry UI.
const ChannelIdleError = "Model timed out after 5 minutes without output or tool progress. The turn was stopped."

func (sess *Session) noteProgressLocked() {
	if sess.idleTimer != nil {
		sess.lastProgress = time.Now()
	}
}

func (sess *Session) stopIdleTimerLocked() {
	if sess.idleTimer != nil {
		sess.idleTimer.Stop()
		sess.idleTimer = nil
	}
}

// Check the deadline lazily so streaming tokens do not reschedule a timer.
// A callback already queued at completion must never affect a retried turn.
func (s *Service) watchChannelPromptLocked(sess *Session) {
	if sess.channelAttempt == "" || sess.closed || sess.cancelling {
		return
	}
	sess.lastProgress = time.Now()
	var timer *time.Timer
	timer = time.AfterFunc(channelIdleTimeout, func() {
		sess.mu.Lock()
		if sess.idleTimer != timer || sess.closed || sess.cancelling {
			sess.mu.Unlock()
			return
		}
		if sess.status == StatusNeedsInput {
			timer.Reset(channelIdleTimeout)
			sess.mu.Unlock()
			return
		}
		if left := channelIdleTimeout - time.Since(sess.lastProgress); left > 0 {
			timer.Reset(left)
			sess.mu.Unlock()
			return
		}
		s.failLocked(sess, ChannelIdleError)
	})
	sess.idleTimer = timer
}
