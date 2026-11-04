package attention

import (
	"testing"
	"time"
)

func tick(d *Detector, activity Activity, quiet time.Duration) Signal {
	return d.Observe(true, true, activity, quiet, 8*time.Second)
}

func tickShell(d *Detector, activity Activity, quiet time.Duration) Signal {
	return d.Observe(true, false, activity, quiet, 8*time.Second)
}

func tickEnded(d *Detector, quiet time.Duration) Signal {
	return d.Observe(false, true, ActivityUnknown, quiet, 8*time.Second)
}

func TestIdleSessionNeverNotifies(t *testing.T) {
	var d Detector
	for second := 0.0; second <= 600; second += 30 {
		if sig := tick(&d, ActivityIdle, time.Duration(second)*time.Second); sig.Kind != SignalNone {
			t.Fatalf("quiet %.0fs: got %+v", second, sig)
		}
	}
	if d.IsPending {
		t.Fatal("idle session went pending")
	}
}

func TestUnreportedStateNeverNotifies(t *testing.T) {
	var d Detector
	if sig := tick(&d, ActivityUnknown, 0); sig.Kind != SignalNone {
		t.Fatalf("got %+v", sig)
	}
	for second := 0.0; second <= 120; second += 15 {
		if sig := tick(&d, ActivityUnknown, time.Duration(second)*time.Second); sig.Kind != SignalNone {
			t.Fatalf("quiet %.0fs: got %+v", second, sig)
		}
	}
}

func TestShellNeverNotifies(t *testing.T) {
	var d Detector
	if sig := tickShell(&d, ActivityUnknown, 600*time.Second); sig.Kind != SignalNone {
		t.Fatalf("unknown: got %+v", sig)
	}
	if sig := tickShell(&d, ActivityIdle, 600*time.Second); sig.Kind != SignalNone {
		t.Fatalf("idle: got %+v", sig)
	}
	if sig := tickShell(&d, ActivityWaiting, 600*time.Second); sig.Kind != SignalNone {
		t.Fatalf("waiting: got %+v", sig)
	}
	if d.IsPending {
		t.Fatal("shell went pending")
	}
}

func TestWorkingIsNeverNotifiedFor(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	if sig := tick(&d, ActivityWorking, 300*time.Second); sig.Kind != SignalNone {
		t.Fatalf("got %+v", sig)
	}
	if d.IsPending {
		t.Fatal("working session went pending")
	}
}

func TestShortQuietWindowDoesNotFire(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	if sig := d.Observe(true, true, ActivityIdle, 7900*time.Millisecond, 8*time.Second); sig.Kind != SignalNone {
		t.Fatalf("below threshold fired: %+v", sig)
	}
	sig := d.Observe(true, true, ActivityIdle, 8*time.Second, 8*time.Second)
	if sig.Kind != SignalNeedsAttention || sig.Reason != ReasonFinished {
		t.Fatalf("at threshold: got %+v", sig)
	}
}

func TestNoticeIsRaisedOnce(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	if sig := tick(&d, ActivityIdle, 30*time.Second); sig.Kind != SignalNeedsAttention || sig.Reason != ReasonFinished {
		t.Fatalf("first: got %+v", sig)
	}
	if sig := tick(&d, ActivityIdle, 31*time.Second); sig.Kind != SignalNone {
		t.Fatalf("second: got %+v", sig)
	}
	if sig := tick(&d, ActivityIdle, 3600*time.Second); sig.Kind != SignalNone {
		t.Fatalf("third: got %+v", sig)
	}
	if !d.IsPending {
		t.Fatal("notice not outstanding")
	}
}

func TestDeclaredWaitingFiresImmediately(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	sig := tick(&d, ActivityWaiting, 0)
	if sig.Kind != SignalNeedsAttention || sig.Reason != ReasonWaiting {
		t.Fatalf("got %+v", sig)
	}
	if !d.IsPending {
		t.Fatal("notice not outstanding")
	}
}

func TestDeclaredWaitingDoesNotNeedAPriorTurn(t *testing.T) {
	var d Detector
	if sig := tick(&d, ActivityWaiting, 0); sig.Kind != SignalNeedsAttention || sig.Reason != ReasonWaiting {
		t.Fatalf("got %+v", sig)
	}
}

func TestDeclaredWaitingFiresOnce(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	_ = tick(&d, ActivityWaiting, 0)
	for i := 0; i < 60; i++ {
		if sig := tick(&d, ActivityWaiting, 0); sig.Kind != SignalNone {
			t.Fatalf("iteration %d: got %+v", i, sig)
		}
	}
	if !d.IsPending {
		t.Fatal("notice not outstanding")
	}
}

func TestWorkingAgainRearms(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	_ = tick(&d, ActivityIdle, 30*time.Second)
	if sig := tick(&d, ActivityWorking, 0); sig.Kind != SignalRetired {
		t.Fatalf("retire: got %+v", sig)
	}
	if d.IsPending {
		t.Fatal("still pending after retiring")
	}
	if sig := tick(&d, ActivityWorking, 600*time.Second); sig.Kind != SignalNone {
		t.Fatalf("still working: got %+v", sig)
	}
	if sig := tick(&d, ActivityIdle, 8*time.Second); sig.Kind != SignalNeedsAttention || sig.Reason != ReasonFinished {
		t.Fatalf("new silence: got %+v", sig)
	}
}

func TestAnsweringABlockArmsTheNextStop(t *testing.T) {
	var d Detector
	if sig := tick(&d, ActivityWaiting, 0); sig.Kind != SignalNeedsAttention {
		t.Fatalf("waiting: got %+v", sig)
	}
	if sig := tick(&d, ActivityWorking, 0); sig.Kind != SignalRetired {
		t.Fatalf("retire: got %+v", sig)
	}
	if sig := tick(&d, ActivityIdle, 8*time.Second); sig.Kind != SignalNeedsAttention || sig.Reason != ReasonFinished {
		t.Fatalf("next stop: got %+v", sig)
	}
}

func TestRetiringWithoutANoticeIsSilent(t *testing.T) {
	var d Detector
	if sig := tick(&d, ActivityIdle, 0); sig.Kind != SignalNone {
		t.Fatalf("idle: got %+v", sig)
	}
	if sig := tick(&d, ActivityWorking, 0); sig.Kind != SignalNone {
		t.Fatalf("working: got %+v", sig)
	}
}

func TestEndingRetires(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	_ = tick(&d, ActivityIdle, 30*time.Second)
	if sig := tickEnded(&d, 30*time.Second); sig.Kind != SignalRetired {
		t.Fatalf("ended: got %+v", sig)
	}
	if d.IsPending {
		t.Fatal("still pending after ending")
	}
	if sig := tick(&d, ActivityIdle, 30*time.Second); sig.Kind != SignalNone {
		t.Fatalf("new session: got %+v", sig)
	}
}

func TestEndingWithoutANoticeIsSilent(t *testing.T) {
	var d Detector
	if sig := tickEnded(&d, 0); sig.Kind != SignalNone {
		t.Fatalf("got %+v", sig)
	}
}

func TestResetForgetsThePreviousTurn(t *testing.T) {
	var d Detector
	_ = tick(&d, ActivityWorking, 500*time.Millisecond)
	d.Reset()
	if d.HasWorked {
		t.Fatal("HasWorked survived Reset")
	}
	if sig := tick(&d, ActivityIdle, 600*time.Second); sig.Kind != SignalNone {
		t.Fatalf("got %+v", sig)
	}
}
