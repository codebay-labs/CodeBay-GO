package daemon

import "testing"

func TestFlowControlPausesAtHighWatermark(t *testing.T) {
	f := NewFlow(256<<10, 32<<10)
	if f.ShouldPause(200 << 10) {
		t.Fatal("paused below the high watermark")
	}
	if !f.ShouldPause(300 << 10) {
		t.Fatal("did not pause above the high watermark")
	}
	if f.ShouldResume(100 << 10) {
		t.Fatal("resumed above the low watermark")
	}
	if !f.ShouldResume(1 << 10) {
		t.Fatal("did not resume below the low watermark")
	}
}
