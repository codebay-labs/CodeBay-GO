package acpservice

import (
	"crypto/sha256"
	"fmt"
	"log"
	"time"
)

type channelStartupTrace struct {
	turn                  int64
	session               string
	managed               bool
	cold                  bool
	began                 time.Time
	base, checkpoint      time.Duration
	sent                  time.Time
	firstEvent, firstText bool
}

func traceSessionID(id string) string {
	digest := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%x", digest[:6])
}
func (t *channelStartupTrace) report(stage string, elapsed time.Duration) {
	if t == nil {
		return
	}
	// No prompts, paths, headers, raw identifiers, or error strings.
	log.Printf("channel startup timing: session=%s turn=%d managed=%t cold=%t stage=%s elapsed_ms=%d prepare_ms=%d base_ms=%d checkpoint_ms=%d", t.session, t.turn, t.managed, t.cold, stage, elapsed.Milliseconds(), t.sent.Sub(t.began).Milliseconds(), t.base.Milliseconds(), t.checkpoint.Milliseconds())
}
func (t *channelStartupTrace) markEvent(visible bool) (firstAny, firstText bool) {
	if t == nil || t.sent.IsZero() {
		return
	}
	if !t.firstEvent {
		t.firstEvent = true
		firstAny = true
	}
	if visible && !t.firstText {
		t.firstText = true
		firstText = true
	}
	return
}
func (t *channelStartupTrace) finish(outcome string) {
	if t == nil || t.sent.IsZero() {
		return
	}
	t.report(outcome, time.Since(t.sent))
}
func logChannelSessionStart(id string, turn int64, managed, resume bool, stage string, total, engine, initialized, loaded time.Duration) {
	if turn <= 0 {
		return
	}
	log.Printf("channel session timing: session=%s turn=%d managed_requested=%t resume_requested=%t stage=%s total_ms=%d engine_ms=%d initialized_at_ms=%d loaded_at_ms=%d", traceSessionID(id), turn, managed, resume, stage, total.Milliseconds(), engine.Milliseconds(), initialized.Milliseconds(), loaded.Milliseconds())
}
