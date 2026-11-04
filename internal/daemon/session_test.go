package daemon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/attention"
)

func adoptTitle(s *Session, raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adoptTitleLocked(raw)
}

func TestAdoptTitleAdvancesActivitySince(t *testing.T) {
	s := &Session{Spec: Spec{Agent: "claude"}}
	adoptTitle(s, "✳ Claude Code")
	if s.Activity != attention.ActivityIdle {
		t.Fatalf("activity = %q, want idle", s.Activity)
	}
	idleSince := s.ActivitySince
	if idleSince.IsZero() {
		t.Fatal("activity since not stamped")
	}

	time.Sleep(time.Millisecond)
	adoptTitle(s, "⠋ Fix the parser")
	if s.Activity != attention.ActivityWorking {
		t.Fatalf("activity = %q, want working", s.Activity)
	}
	workingSince := s.ActivitySince
	if !workingSince.After(idleSince) {
		t.Fatalf("activity change did not advance since: %v -> %v", idleSince, workingSince)
	}

	adoptTitle(s, "⠙ Fix the parser")
	if s.Activity != attention.ActivityWorking {
		t.Fatalf("activity = %q, want working", s.Activity)
	}
	if !s.ActivitySince.Equal(workingSince) {
		t.Fatalf("unchanged activity moved since: %v -> %v", workingSince, s.ActivitySince)
	}
}

func TestInfoReportsActivitySince(t *testing.T) {
	zero := &Session{}
	if got := zero.Info().ActivitySince; got != 0 {
		t.Fatalf("zero session since = %d, want 0", got)
	}

	s := &Session{Spec: Spec{Agent: "claude"}}
	adoptTitle(s, "✳ Claude Code")
	info := s.Info()
	if info.ActivitySince <= 0 {
		t.Fatalf("since = %d, want a Unix second", info.ActivitySince)
	}
	if want := s.ActivitySince.Unix(); info.ActivitySince != want {
		t.Fatalf("since = %d, want %d", info.ActivitySince, want)
	}

	body, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"activity_since":`) {
		t.Fatalf("json has no activity_since: %s", body)
	}
}
