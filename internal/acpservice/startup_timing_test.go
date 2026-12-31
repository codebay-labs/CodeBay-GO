package acpservice

import (
	"bytes"
	"github.com/codebay-labs/codebay-go/internal/acp"
	"log"
	"strings"
	"testing"
	"time"
)

func TestChannelStartupTimingOnceAndNoPayload(t *testing.T) {
	var logBuffer bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logBuffer)
	defer log.SetOutput(previous)
	now := time.Now()
	trace := &channelStartupTrace{turn: 42, session: traceSessionID("private-session-id"), cold: true, managed: true, began: now.Add(-time.Second), sent: now}
	sess := &Session{status: StatusRunning, timeline: acp.NewTimeline(), startupTrace: trace}
	s := &Service{emit: func(string, any) {}}
	s.onUpdate(sess, acp.Update{SessionUpdate: "usage_update"})
	s.onUpdate(sess, acp.Update{SessionUpdate: "agent_message_chunk", Content: []byte(`{"type":"text","text":"private fixture text"}`)})
	s.onUpdate(sess, acp.Update{SessionUpdate: "agent_message_chunk", Content: []byte(`{"type":"text","text":" second fixture text"}`)})
	trace.finish("complete")
	log.SetOutput(previous)
	out := logBuffer.String()
	for _, key := range []string{"stage=first_acp_any_event", "stage=first_visible_text", "stage=complete"} {
		if strings.Count(out, key) != 1 {
			t.Fatalf("timing stage not unique: %s", key)
		}
	}
	if !strings.Contains(out, "turn=42 managed=true cold=true") || !strings.Contains(out, "session="+traceSessionID("private-session-id")) || strings.Contains(out, "private-session-id") || strings.Contains(out, "private fixture text") {
		t.Fatal("timing association or redaction failed")
	}
	if len(sess.timeline.Entries) != 1 || sess.timeline.Entries[0].Text != "private fixture text second fixture text" {
		t.Fatal("timing changed normal stream folding")
	}
}
