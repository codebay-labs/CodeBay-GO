package daemon

import (
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// DefaultQuiet is how long a session must print nothing before a finished turn
// is called done. It mirrors the app's default quiet threshold.
const DefaultQuiet = 8 * time.Second

// The client exposes 3–60 seconds; the daemon clamps to the same range so a
// hand-written request cannot make every session notify on every pause.
const (
	MinQuiet = 3 * time.Second
	MaxQuiet = 60 * time.Second
)

// Tick observes every session once and raises whatever needs the user. Each
// session carries its own threshold, so one client's setting does not decide
// when another session is called finished.
func Tick(sessions []*Session, now time.Time, fallback time.Duration) {
	for _, s := range sessions {
		threshold := s.Threshold() // no lock: a field read, see Session.Threshold
		if threshold <= 0 {
			threshold = fallback
		}
		tickOne(s, s.Quiet(now), threshold, s.Raise)
	}
}

// tickOne observes a session once. quiet is passed in rather than measured so
// the rule can be tested without a clock.
func tickOne(s *Session, quiet, threshold time.Duration, notify func(attention.Signal)) {
	sig := s.Detector.Observe(true, s.Spec.Agent != "", s.activityNow(), quiet, threshold)
	if sig.Kind != attention.SignalNone {
		notify(sig)
	}
}
