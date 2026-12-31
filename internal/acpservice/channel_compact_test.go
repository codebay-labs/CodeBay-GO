package acpservice

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestChannelAutoCompact(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		limit        int
		outcome, log string
	}{
		{"enabled", 80, "compacted", "hello\n/compact\n"},
		{"exit", 80, "failed", "hello\n/compact\n"},
		{"noAfter", 80, "sent", "hello\n/compact\n"},
		{"disabled", 0, "", "hello\n"},
		{"exact", 81, "", "hello\n"},
		{"unsupported", 80, "unsupported", "hello\n"},
		{"failure", 80, "failed", "hello\n/compact\n"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			events := make(chan emitted, 256)
			s := newFakeService(events)
			defer s.CloseAll()
			log := filepath.Join(t.TempDir(), "prompts")
			id := "chan:c:t:m"
			p := StartParams{ID: id, ProjectID: "ch:c", ChannelAttempt: "first", ChannelTurn: 1, Agent: "claudeCode", Cwd: t.TempDir(), Argv: []string{os.Args[0]}, Env: []string{"CODEBAY_FAKE_ACP=1", "CODEBAY_FAKE_COMPACT=" + tc.mode, "CODEBAY_FAKE_ACP_PROMPT_LOG=" + log}, Prompt: "hello", CompactPercent: tc.limit}
			if err := s.StartOwnedChannel(p); err != nil {
				t.Fatal(err)
			}
			ready := func() StatusEvent {
				waitFor(t, events, protocol.EventAgentStatus, func(v any) bool { return v.(StatusEvent).Status == StatusRunning })
				return waitFor(t, events, protocol.EventAgentStatus, func(v any) bool {
					return v.(StatusEvent).Status == StatusReady || v.(StatusEvent).Status == StatusFailed
				}).(StatusEvent)
			}
			ev := ready()
			if ev.Status != StatusReady || ev.Error != "" || ev.Context == nil || ev.Context.Used != 81 || ev.Context.Size != 100 || ev.Context.Compact != tc.outcome {
				t.Fatalf("status %+v usage %+v", ev, ev.Context)
			}
			if tc.outcome == "compacted" && ev.Context.AfterUsed != 20 {
				t.Fatal("missing compact result")
			}
			sess := s.session(id)
			sess.mu.Lock()
			entries := append([]acp.Entry(nil), sess.timeline.Entries...)
			sess.mu.Unlock()
			if len(entries) != 2 || entries[1].Text != "real reply" || entries[1].Tokens != 81 {
				t.Fatalf("unexpected timeline %+v", entries)
			}
			if tc.mode == "exit" {
				if err := s.PromptOwnedChannel(PromptParams{ID: id, Text: "new"}); err == nil {
					t.Fatal("dead provider reused")
				}
				return
			}
			if err := s.PromptOwnedChannel(PromptParams{ID: id, Text: "silent", ChannelAttempt: "second", ChannelTurn: 2, CompactPercent: 80}); err != nil {
				t.Fatal(err)
			}
			if ev := ready(); ev.Context != nil {
				t.Fatal("stale context reused")
			}
			if err := s.PromptOwnedChannel(PromptParams{ID: id, Text: "again", ChannelAttempt: "third", ChannelTurn: 3, CompactPercent: 0}); err != nil {
				t.Fatal(err)
			}
			if ev := ready(); ev.Context == nil || ev.Context.Compact != "" {
				t.Fatal("setting not refreshed")
			}
			if raw, err := os.ReadFile(log); err != nil || string(raw) != tc.log+"silent\nagain\n" {
				t.Fatalf("%q %v", raw, err)
			}
		})
	}
}

func TestChannelDirectFallbackReportsUnmanagedWithoutForcedCompact(t *testing.T) {
	sess := &Session{
		id:             "chan:c:t:managed",
		project:        "ch:c",
		billionContext: true,
		usage:          &acp.Usage{Used: 90, Size: 100},
		commands:       []acp.Command{{Name: "compact"}},
	}
	sess.mu.Lock()
	sess.finishChannelContextLocked(PromptParams{ChannelTurn: 1, CompactPercent: 50}, true, ContextReading{})
	snap := sess.turnContext
	sess.mu.Unlock()
	if snap == nil || snap.Managed || snap.Used != 90 || snap.Size != 100 || snap.Compact != "" {
		t.Fatalf("expected unmanaged direct fallback snapshot without forced /compact, got %+v", snap)
	}
}

func TestBuiltinContextEmergencyCompact(t *testing.T) {
	for _, tc := range []struct {
		health string
		used   uint64
		want   string
	}{
		{"ok", 98, ""}, {"storage", 60, ""}, {"storage", 95, "unsupported"}, {"budget", 80, "unsupported"},
	} {
		sess := &Session{id: "chan:c:t:builtin", project: "ch:c", billionContext: true, builtinContext: true, usage: &acp.Usage{Used: tc.used, Size: 100}}
		sess.mu.Lock()
		sess.finishChannelContextLocked(PromptParams{ChannelTurn: 1}, true, ContextReading{Health: tc.health})
		sess.mu.Unlock()
		if sess.turnContext == nil || sess.turnContext.Compact != tc.want {
			t.Fatalf("%v got %+v", tc, sess.turnContext)
		}
	}
}
