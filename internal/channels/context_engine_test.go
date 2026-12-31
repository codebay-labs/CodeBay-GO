package channels

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
)

func TestHubResumeCarriesRecordedContextEngineAcrossRestart(t *testing.T) {
	h, d, c, top, a, _ := team(t)
	ctx := context.Background()
	a.BillionContext = true
	var err error
	a, _, err = h.store.UpdateMember(a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "first"); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.pop(); !ok {
		t.Fatal("missing first turn")
	}
	h.OnSessionID(c.ID, top.ID, a.ID, "sess-builtin")
	if err := h.store.SetSessionContextEngine("sess-builtin", acpservice.ContextEngineBuiltin); err != nil {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")

	// A fresh hub simulates a daemon/app restart: the stored engine must win.
	h = NewHub(h.store, d, nil)
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "continue"); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok {
		t.Fatal("missing resumed turn")
	}
	if next.ResetSession || next.ResumeSessionID != "sess-builtin" {
		t.Fatalf("expected session resume, got reset=%v resume=%q", next.ResetSession, next.ResumeSessionID)
	}
	if next.ResumeContextEngine != acpservice.ContextEngineBuiltin {
		t.Fatalf("expected recorded builtin engine, got %q", next.ResumeContextEngine)
	}
}

func TestHubContextEngineResumePolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
		engine  string
		reset   bool
		private bool
	}{
		{"ordinary", false, "", false, false},
		{"pretracking", true, "", true, false},
		{"external", true, "billion-context", true, false},
		{"private", true, "billion-context", true, true},
		{"builtin", true, acpservice.ContextEngineBuiltin, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, d, c, top, a, _ := team(t)
			ctx := context.Background()
			if tc.private {
				c.Collaboration.DisableSharedChat = true
				if _, err := h.store.UpdateChannel(c); err != nil {
					t.Fatal(err)
				}
			}
			a.BillionContext = tc.managed
			if _, _, err := h.store.UpdateMember(a); err != nil {
				t.Fatal(err)
			}
			h.SetMemberMCPAttached(c.ID, top.ID, a.ID, true)
			if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "earlier-request"); err != nil {
				t.Fatal(err)
			}
			d.pop()
			if err := h.OnSessionIDWithEngine(c.ID, top.ID, a.ID, "old-session", tc.engine); err != nil {
				t.Fatal(err)
			}
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "earlier-response")
			if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "continue"); err != nil {
				t.Fatal(err)
			}
			next, ok := d.pop()
			if !ok || next.ResetSession != tc.reset {
				t.Fatalf("missing turn or unexpected reset: ok=%v reset=%v", ok, next.ResetSession)
			}
			if !tc.reset {
				if next.ResumeSessionID != "old-session" || next.ResumeContextEngine != tc.engine {
					t.Fatalf("lost binding: %q %q", next.ResumeSessionID, next.ResumeContextEngine)
				}
				return
			}
			if next.ResumeSessionID != "" || next.ResumeContextEngine != "" {
				t.Fatal("incompatible session forwarded")
			}
			if !strings.Contains(next.Prompt, PromptContextHeader) || !strings.Contains(next.Prompt, "member_list") {
				t.Fatalf("missing roster or MCP instructions in %s", next.Prompt)
			}
			for _, want := range []string{"earlier-request", "earlier-response", "channel_messages/channel_search"} {
				if strings.Contains(next.Prompt, want) == tc.private {
					t.Fatalf("incorrect visibility for %q in %s", want, next.Prompt)
				}
			}
			if err := h.OnSessionIDWithEngine(c.ID, top.ID, a.ID, "replacement", acpservice.ContextEngineBuiltin); err != nil {
				t.Fatal(err)
			}
			h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
			// Restricted sharing already forces a fresh session on a cold hub.
			if !tc.private {
				h = NewHub(h.store, d, nil)
			}
			if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "continue again"); err != nil {
				t.Fatal(err)
			}
			next, ok = d.pop()
			if !ok || next.ResetSession || next.ResumeSessionID != "replacement" {
				t.Fatal("replacement should resume")
			}
		})
	}
}

func TestSessionEngineWriteFailureRollsBackResumeBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "channels.sqlite")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	drv := &fakeDriver{}
	h := NewHub(st, drv, nil)
	ch, err := st.CreateChannel(Channel{ProjectKey: "p", Name: "续接频道"})
	if err != nil {
		t.Fatal(err)
	}
	top, err := st.CreateTopic(Topic{ChannelID: ch.ID, Title: "续接", Kind: TopicFeature})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.AddMember(Member{ChannelID: ch.ID, Handle: "dev", DisplayName: "开发", AgentKind: "claudeCode", WorkDir: "/tmp/a", Enabled: true, BillionContext: true})
	if err != nil {
		t.Fatal(err)
	}
	ch.LeadMemberID = m.ID
	if _, err := st.UpdateChannel(ch); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := h.SendUserMessage(ctx, ch.ID, top.ID, "first"); err != nil {
		t.Fatal(err)
	}
	drv.pop()
	if err := h.OnSessionIDWithEngine(ch.ID, top.ID, m.ID, "sess-old", acpservice.ContextEngineBuiltin); err != nil {
		t.Fatal(err)
	}
	h.OnTurnDone(ctx, ch.ID, top.ID, m.ID, "done")

	// Reject only rows that actually carry an engine value, mirroring a failed
	// engine write while the legacy split path could still insert the ID.
	if _, err := st.db.Exec(`CREATE TRIGGER reject_engine_insert BEFORE INSERT ON channel_known_sessions
		WHEN NEW.context_engine <> '' BEGIN SELECT RAISE(ABORT, 'inject engine write failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := h.OnSessionIDWithEngine(ch.ID, top.ID, m.ID, "sess-new", acpservice.ContextEngineBuiltin); err == nil {
		t.Fatal("expected engine persistence failure")
	}
	if got, _ := st.SessionContextEngine("sess-new"); got != "" {
		t.Fatalf("failed session must not be recorded, got engine %q", got)
	}
	if ids, _ := st.ListKnownSessionIDs(); ids["sess-new"] {
		t.Fatal("failed session ID must not be recorded")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	drv2 := &fakeDriver{}
	h2 := NewHub(st2, drv2, nil)
	if _, err := h2.SendUserMessage(ctx, ch.ID, top.ID, "continue"); err != nil {
		t.Fatal(err)
	}
	next, ok := drv2.pop()
	if !ok {
		t.Fatal("missing resumed turn")
	}
	if next.ResetSession || next.ResumeSessionID != "sess-old" {
		t.Fatalf("expected previous binding sess-old, got reset=%v resume=%q", next.ResetSession, next.ResumeSessionID)
	}
	if next.ResumeContextEngine != acpservice.ContextEngineBuiltin {
		t.Fatalf("expected previous builtin engine, got %q", next.ResumeContextEngine)
	}
}
