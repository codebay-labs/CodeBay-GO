package hostrouter

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestComponentStageMetadataDistinguishesMissingAndStaleSize(t *testing.T) {
	missing, err := parseComponentStageSample("CODEBAY_STAGE MISSING\nCODEBAY_STAGE_DONE\n")
	if err != nil || missing.exists {
		t.Fatalf("missing=%+v err=%v", missing, err)
	}
	a, err := parseComponentStageSample("CODEBAY_STAGE 4407296 9000 2026-12-31 19:42:31.000000000 +0800\nCODEBAY_STAGE_DONE\n")
	b, e := parseComponentStageSample("CODEBAY_STAGE 4407296 9000 2026-12-31 19:42:32.000000000 +0800\nCODEBAY_STAGE_DONE\n")
	if err != nil || e != nil || a == b || a.bytes != b.bytes {
		t.Fatalf("mtime change must be visible independently of old size: %+v %+v", a, b)
	}
	for _, s := range []string{"", "CODEBAY_STAGE -1 0 bad", "CODEBAY_STAGE 3 nope bad"} {
		if _, err := parseComponentStageSample(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
}

func TestComponentUploadMonitorDoesNotAbortSlowProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var polls, updates atomic.Int64
	err := monitorComponentUpload(ctx, 5*time.Millisecond, 25*time.Millisecond,
		func(c context.Context) error {
			select {
			case <-time.After(85 * time.Millisecond):
				return nil
			case <-c.Done():
				return c.Err()
			}
		},
		func(context.Context) (componentStageSample, error) {
			n := polls.Add(1)
			return componentStageSample{exists: true, bytes: 100, modified: time.Unix(n, 0).String()}, nil
		},
		func(componentStageSample) { updates.Add(1) })
	if err != nil || updates.Load() < 2 {
		t.Fatalf("slow progress canceled or not reported: err=%v updates=%d", err, updates.Load())
	}
}

func TestComponentUploadMonitorStallCancelsAndWaits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stopped := make(chan struct{})
	err := monitorComponentUpload(ctx, 5*time.Millisecond, 30*time.Millisecond,
		func(c context.Context) error { <-c.Done(); close(stopped); return c.Err() },
		func(context.Context) (componentStageSample, error) {
			return componentStageSample{exists: true, bytes: 4407296, modified: "old"}, nil
		}, nil)
	if !errors.Is(err, errComponentUploadStalled) {
		t.Fatalf("err=%v", err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("transfer left running")
	}
}

func TestComponentUploadMonitorErrorsDisarmInactivityAndStopPolling(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var polls atomic.Int64
	err := monitorComponentUpload(ctx, 5*time.Millisecond, 15*time.Millisecond,
		func(c context.Context) error {
			select {
			case <-time.After(70 * time.Millisecond):
				return nil
			case <-c.Done():
				return c.Err()
			}
		},
		func(context.Context) (componentStageSample, error) {
			if polls.Add(1) == 1 {
				return componentStageSample{exists: true, bytes: 100}, nil
			}
			return componentStageSample{}, errors.New("fixture probe unavailable")
		}, nil)
	if err != nil || polls.Load() != 4 {
		t.Fatalf("failed samples must not abort transfer or spam: %v polls=%d", err, polls.Load())
	}
}

func TestComponentUploadMonitorAbsoluteDeadlineEvenWithProgress(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Millisecond)
	defer cancel()
	var polls atomic.Int64
	err := monitorComponentUpload(ctx, 5*time.Millisecond, 20*time.Millisecond,
		func(c context.Context) error { <-c.Done(); return c.Err() },
		func(context.Context) (componentStageSample, error) {
			return componentStageSample{exists: true, bytes: polls.Add(1)}, nil
		}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("progress extended absolute deadline: %v", err)
	}
}
