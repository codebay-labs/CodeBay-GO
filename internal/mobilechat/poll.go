package mobilechat

import (
	"context"
	"time"
)

// Polling defaults. The chat is refreshed about every 2 seconds while it is
// on screen and the app is in the foreground; failures back off up to 16s.
const (
	DefaultPollInterval = 2 * time.Second
	DefaultMaxBackoff   = 16 * time.Second
)

// PollOptions tunes RunPoll. Wait is a test hook; nil uses a timer.
type PollOptions struct {
	Interval   time.Duration
	MaxBackoff time.Duration
	Wait       func(ctx context.Context, d time.Duration) bool
}

func (o PollOptions) normalized() PollOptions {
	if o.Interval <= 0 {
		o.Interval = DefaultPollInterval
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultMaxBackoff
	}
	if o.MaxBackoff < o.Interval {
		o.MaxBackoff = o.Interval
	}
	if o.Wait == nil {
		o.Wait = waitTimer
	}
	return o
}

func waitTimer(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Backoff returns the delay before the next read attempt after the given
// number of consecutive failures: interval, 2x, 4x, ... capped at max.
func Backoff(interval, max time.Duration, failures int) time.Duration {
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	if max <= 0 {
		max = DefaultMaxBackoff
	}
	if max < interval {
		max = interval
	}
	if failures <= 1 {
		return interval
	}
	d := interval
	for i := 1; i < failures; i++ {
		if d >= max/2 {
			return max
		}
		d *= 2
	}
	if d > max {
		d = max
	}
	return d
}

// RunPoll fetches once immediately, reports the outcome, then waits and
// repeats until ctx is canceled. Attempts never overlap. On failures it
// backs off; on the first success after failures it returns to Interval.
// Writes are not part of RunPoll: reads retry, writes never do.
func RunPoll(ctx context.Context, opts PollOptions, fetch func(context.Context) error, report func(error)) {
	o := opts.normalized()
	failures := 0
	for {
		if ctx.Err() != nil {
			return
		}
		err := fetch(ctx)
		if ctx.Err() != nil {
			return
		}
		if report != nil {
			report(err)
		}
		delay := o.Interval
		if err != nil {
			failures++
			delay = Backoff(o.Interval, o.MaxBackoff, failures)
		} else {
			failures = 0
		}
		if !o.Wait(ctx, delay) {
			return
		}
	}
}
