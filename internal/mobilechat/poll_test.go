package mobilechat

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	interval := 2 * time.Second
	max := 16 * time.Second
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, 2 * time.Second},
		{1, 2 * time.Second},
		{2, 4 * time.Second},
		{3, 8 * time.Second},
		{4, 16 * time.Second},
		{5, 16 * time.Second},
		{100, 16 * time.Second},
	}
	for _, tc := range cases {
		if got := Backoff(interval, max, tc.failures); got != tc.want {
			t.Fatalf("Backoff(%d) = %v, want %v", tc.failures, got, tc.want)
		}
	}
	if got := Backoff(0, 0, 2); got != DefaultPollInterval*2 {
		t.Fatalf("Backoff defaults = %v", got)
	}
	if got := Backoff(10*time.Second, time.Second, 3); got != 10*time.Second {
		t.Fatalf("Backoff with max < interval = %v", got)
	}
}

func TestRunPollBacksOffThenRecovers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var delays []time.Duration
	var results []error
	fetches := 0
	boom := errors.New("offline")

	opts := PollOptions{
		Interval:   10 * time.Millisecond,
		MaxBackoff: 40 * time.Millisecond,
		Wait: func(ctx context.Context, d time.Duration) bool {
			mu.Lock()
			delays = append(delays, d)
			n := len(delays)
			mu.Unlock()
			if n == 4 {
				cancel()
				return false
			}
			return true
		},
	}
	fetch := func(ctx context.Context) error {
		fetches++
		switch fetches {
		case 1, 2:
			return boom // two failures: 10ms, 20ms backoff
		default:
			return nil // success resets backoff
		}
	}
	report := func(err error) {
		mu.Lock()
		results = append(results, err)
		mu.Unlock()
	}
	RunPoll(ctx, opts, fetch, report)

	mu.Lock()
	defer mu.Unlock()
	if fetches != 4 {
		t.Fatalf("fetches = %d, want 4", fetches)
	}
	wantDelays := []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}
	if len(delays) != len(wantDelays) {
		t.Fatalf("delays = %v, want %v", delays, wantDelays)
	}
	for i := range wantDelays {
		if delays[i] != wantDelays[i] {
			t.Fatalf("delays = %v, want %v", delays, wantDelays)
		}
	}
	if len(results) != 4 || !errors.Is(results[0], boom) || !errors.Is(results[1], boom) || results[2] != nil || results[3] != nil {
		t.Fatalf("results = %v", results)
	}
}

func TestRunPollStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fetches := 0
	reported := 0
	RunPoll(ctx, PollOptions{
		Interval: time.Millisecond,
		Wait: func(ctx context.Context, d time.Duration) bool {
			cancel()
			return false
		},
	}, func(ctx context.Context) error {
		fetches++
		return nil
	}, func(err error) {
		reported++
	})
	if fetches != 1 || reported != 1 {
		t.Fatalf("fetches=%d reported=%d, want 1/1", fetches, reported)
	}
}

func TestRunPollSkipsReportAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reported := 0
	RunPoll(ctx, PollOptions{Interval: time.Millisecond}, func(ctx context.Context) error {
		cancel()
		return ctx.Err()
	}, func(err error) {
		reported++
	})
	if reported != 0 {
		t.Fatalf("reported = %d, want 0 after cancellation", reported)
	}
}
