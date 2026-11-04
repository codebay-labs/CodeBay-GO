package daemon

import (
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

// workingDetector is a session the detector has already seen mid-turn, which is
// the gate for ever raising a finished notice.
func workingDetector() attention.Detector {
	var d attention.Detector
	d.Observe(true, true, attention.ActivityWorking, 0, 8*time.Second)
	return d
}

func TestTickerRaisesAttentionOnce(t *testing.T) {
	s := &Session{Spec: Spec{Agent: "claude"}, Detector: workingDetector(), Activity: attention.ActivityIdle}
	var got []attention.Signal
	notify := func(sig attention.Signal) { got = append(got, sig) }

	tickOne(s, 10*time.Second, 8*time.Second, notify)
	tickOne(s, 20*time.Second, 8*time.Second, notify)
	if len(got) != 1 || got[0].Kind != attention.SignalNeedsAttention {
		t.Fatalf("got %+v", got)
	}
	if got[0].Reason != attention.ReasonFinished {
		t.Fatalf("reason = %q, want finished", got[0].Reason)
	}
}

func TestTickerRetiresWhenTheAgentWorksAgain(t *testing.T) {
	s := &Session{Spec: Spec{Agent: "claude"}, Detector: workingDetector(), Activity: attention.ActivityIdle}
	var got []attention.Signal
	notify := func(sig attention.Signal) { got = append(got, sig) }

	tickOne(s, 10*time.Second, 8*time.Second, notify)
	s.Activity = attention.ActivityWorking
	tickOne(s, 0, 8*time.Second, notify)
	if len(got) != 2 || got[1].Kind != attention.SignalRetired {
		t.Fatalf("got %+v", got)
	}
}

func TestPlainShellNeverAsksForAttention(t *testing.T) {
	s := &Session{Detector: workingDetector(), Activity: attention.ActivityIdle}
	var got []attention.Signal
	notify := func(sig attention.Signal) { got = append(got, sig) }
	tickOne(s, time.Hour, 8*time.Second, notify)
	tickOne(s, time.Hour, 8*time.Second, notify)
	if len(got) != 0 {
		t.Fatalf("plain shell raised %+v", got)
	}
}
