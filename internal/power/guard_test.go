package power

import (
	"sync"
	"testing"
	"time"
)

type fakeKeeper struct {
	mu       sync.Mutex
	acquires int
	releases int
	held     bool
	reasons  []string
}

func (f *fakeKeeper) Acquire(reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquires++
	f.held = true
	f.reasons = append(f.reasons, reason)
	return nil
}

func (f *fakeKeeper) Release() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases++
	f.held = false
	return nil
}

func (f *fakeKeeper) counts() (int, int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acquires, f.releases, f.held
}

func TestGuardMultiSourceAndDebounce(t *testing.T) {
	fk := &fakeKeeper{}
	g := NewGuardWithKeeper(fk, "test-reason", 40*time.Millisecond)
	defer g.Close()

	g.SetActive("acp", 1)
	if acq, rel, held := fk.counts(); acq != 1 || rel != 0 || !held {
		t.Fatalf("after acp=1: got acq=%d rel=%d held=%v", acq, rel, held)
	}

	g.SetActive("channels", 2)
	g.SetActive("acp", 0)
	// channels still active -> must remain held.
	if acq, rel, held := fk.counts(); acq != 1 || rel != 0 || !held {
		t.Fatalf("while channels=2: got acq=%d rel=%d held=%v", acq, rel, held)
	}

	// All sources idle -> still held during debounce window.
	g.SetActive("channels", 0)
	if _, rel, held := fk.counts(); rel != 0 || !held {
		t.Fatalf("immediately after idle: expected debounced hold, got rel=%d held=%v", rel, held)
	}

	// New work arrives before debounce expires -> timer cancelled, no extra acquire.
	time.Sleep(15 * time.Millisecond)
	g.SetActive("cron", 1)
	time.Sleep(45 * time.Millisecond)
	if acq, rel, held := fk.counts(); acq != 1 || rel != 0 || !held {
		t.Fatalf("re-activated inside debounce: got acq=%d rel=%d held=%v", acq, rel, held)
	}

	// Now go idle and let debounce fire.
	g.SetActive("cron", 0)
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, rel, held := fk.counts(); rel == 1 && !held {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if acq, rel, held := fk.counts(); acq != 1 || rel != 1 || held {
		t.Fatalf("after debounce expiry: got acq=%d rel=%d held=%v", acq, rel, held)
	}
}

func TestGuardDisableAndCloseReleaseImmediately(t *testing.T) {
	fk := &fakeKeeper{}
	g := NewGuardWithKeeper(fk, "test", time.Hour)
	g.SetActive("acp", 1)
	if st := g.Status(); !st.PreventingSleep || !st.Enabled || len(st.ActiveSources) != 1 {
		t.Fatalf("unexpected status: %+v", st)
	}

	// Disabling releases immediately without waiting for debounce.
	g.SetEnabled(false)
	if _, rel, held := fk.counts(); rel != 1 || held {
		t.Fatalf("expected immediate release on disable, got rel=%d held=%v", rel, held)
	}

	// Re-enabling while source is still active re-acquires immediately.
	g.SetEnabled(true)
	if acq, _, held := fk.counts(); acq != 2 || !held {
		t.Fatalf("expected re-acquire on enable, got acq=%d held=%v", acq, held)
	}

	// Close releases immediately.
	g.Close()
	if _, rel, held := fk.counts(); rel != 2 || held {
		t.Fatalf("expected immediate release on Close, got rel=%d held=%v", rel, held)
	}
}

func TestGuardStaleTimerDoesNotReleaseEarly(t *testing.T) {
	fk := &fakeKeeper{}
	g := NewGuardWithKeeper(fk, "test", 80*time.Millisecond)
	defer g.Close()

	g.SetActive("acp", 1)
	g.SetActive("acp", 0)
	g.mu.Lock()
	staleGen := g.relGen
	g.mu.Unlock()

	// Re-activate and go idle again, creating a newer debounce timer.
	g.SetActive("acp", 1)
	g.SetActive("acp", 0)

	// Stale callback from the first timer fires late and must be ignored.
	g.releaseIfIdle(staleGen)
	if acq, rel, held := fk.counts(); acq != 1 || rel != 0 || !held {
		t.Fatalf("stale timer released early: acq=%d rel=%d held=%v", acq, rel, held)
	}

	// The active debounce timer must still release once expired.
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if _, rel, held := fk.counts(); rel == 1 && !held {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if acq, rel, held := fk.counts(); acq != 1 || rel != 1 || held {
		t.Fatalf("expected release after active timer expiry, got acq=%d rel=%d held=%v", acq, rel, held)
	}
}
