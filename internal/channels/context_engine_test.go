package channels

import (
	"context"
	"path/filepath"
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

func TestHubResumeLeavesPretrackingSessionForLegacyFallback(t *testing.T) {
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
	d.pop()
	h.OnSessionID(c.ID, top.ID, a.ID, "sess-pretracking")
	h.OnTurnDone(ctx, c.ID, top.ID, a.ID, "done")
	h = NewHub(h.store, d, nil)
	if _, err := h.SendUserMessage(ctx, c.ID, top.ID, "continue"); err != nil {
		t.Fatal(err)
	}
	next, ok := d.pop()
	if !ok {
		t.Fatal("missing resumed turn")
	}
	if next.ResumeContextEngine != "" {
		t.Fatalf("pre-tracking session should stay unrecorded for legacy fallback, got %q", next.ResumeContextEngine)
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
