package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/projects"
)

// leaseTestSession is a DSH conversation whose transcript exists, the shape a
// rail row has when a live lease sits beside it.
func leaseTestSession(t *testing.T, dir, id string) agentsession.AgentSession {
	t.Helper()
	path := filepath.Join(dir, "session.v4.jsonl.zstd")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return agentsession.AgentSession{
		ID:    id,
		Agent: agentsession.DeepSeek,
		Title: "被占用的会话",
		FileURL: func() *agentsession.FileURL {
			url := agentsession.FileURLForPath(path)
			return &url
		}(),
	}
}

func TestSessionLeaseHeldNowAsksOnlyAboutDSHTranscripts(t *testing.T) {
	dir := t.TempDir()
	session := leaseTestSession(t, dir, "session-1")
	probed := 0
	state := &App{
		sessionLeaseProbe: func(got string) (bool, error) {
			probed++
			if got != dir {
				t.Fatalf("probed %q, want %q", got, dir)
			}
			return true, nil
		},
	}
	if !state.sessionLeaseHeldNow(session) {
		t.Fatal("a transient DSH session must report the lease")
	}
	if probed != 1 {
		t.Fatalf("probed %d times, want 1", probed)
	}

	// Another agent has no DSH lease, so the probe is never asked.
	other := session
	other.Agent = agentsession.ClaudeCode
	if state.sessionLeaseHeldNow(other) {
		t.Fatal("a non-DSH session must not report a DSH lease")
	}
	// A shared store names several sessions, so no single lease applies.
	shared := session
	shared.RawMeta = map[string]string{agentsession.StorageScopeKey: agentsession.SharedStorageScope}
	if state.sessionLeaseHeldNow(shared) {
		t.Fatal("a shared-store session must not report a lease")
	}
	// No transcript means nothing to probe.
	if state.sessionLeaseHeldNow(agentsession.AgentSession{ID: "bare", Agent: agentsession.DeepSeek}) {
		t.Fatal("a session without a transcript must not report a lease")
	}
	if probed != 1 {
		t.Fatalf("probed %d times, want the single DSH transcript", probed)
	}
}

func TestLeaseTargetsKeepOneEntryPerConversation(t *testing.T) {
	dir := t.TempDir()
	session := leaseTestSession(t, dir, "session-1")
	other := agentsession.AgentSession{ID: "claude-1", Agent: agentsession.ClaudeCode}
	state := &App{sessions: map[string][]agentsession.AgentSession{
		"p1": {session, other},
		"p2": {session},
	}}
	targets := state.leaseTargets()
	if len(targets) != 1 {
		t.Fatalf("targets = %v, want the DSH conversation once", targets)
	}
	if targets[0].key != sessionLeaseKey(session) || targets[0].dir != dir {
		t.Fatalf("target = %+v", targets[0])
	}
}

func TestSweepLeasesReportsTheHeldConversations(t *testing.T) {
	dir := t.TempDir()
	held := leaseTestSession(t, dir, "session-held")
	free := leaseTestSession(t, t.TempDir(), "session-free")
	state := &App{
		sessionLeaseProbe: func(got string) (bool, error) {
			return got == dir, nil
		},
	}
	freeDir, ok := state.leaseDir(free)
	if !ok {
		t.Fatalf("no lease directory for %s", free.ID)
	}
	targets := []leaseTarget{
		{key: sessionLeaseKey(held), dir: dir},
		{key: sessionLeaseKey(free), dir: freeDir},
	}
	got := state.sweepLeases(targets)
	if len(got) != 1 || !got[sessionLeaseKey(held)] {
		t.Fatalf("sweep = %v, want only the held conversation", got)
	}
}

func TestSameSessionLeases(t *testing.T) {
	if !sameSessionLeases(nil, map[string]bool{}) {
		t.Fatal("no writers on either side must compare equal")
	}
	if sameSessionLeases(nil, map[string]bool{"a": true}) {
		t.Fatal("a writer appeared")
	}
	if sameSessionLeases(map[string]bool{"a": true}, map[string]bool{"b": true}) {
		t.Fatal("a different writer must not compare equal")
	}
	if !sameSessionLeases(map[string]bool{"a": true}, map[string]bool{"a": true}) {
		t.Fatal("the same writer must compare equal")
	}
}

func TestOpenSessionRefusesAConversationAnotherProcessHolds(t *testing.T) {
	dir := t.TempDir()
	session := leaseTestSession(t, dir, "session-held")
	state := &App{
		palette:       Light(),
		expanded:      map[string]bool{},
		sessions:      map[string][]agentsession.AgentSession{},
		sessionLeases: map[string]bool{},
		runs:          NewSessions(func(fn func()) { fn() }, nil),
		sessionLeaseProbe: func(string) (bool, error) {
			return true, nil
		},
	}
	project := projects.Project{ID: "p1", Name: "proj", Path: t.TempDir()}
	state.openSession(project, session)
	if state.err != leaseRefusal() {
		t.Fatalf("err = %q, want the lease refusal", state.err)
	}
	if tabs := state.runs.List(); len(tabs) != 0 {
		t.Fatalf("opened %d tabs, want none: the conversation is leased", len(tabs))
	}
}

func TestRailRowSaysWhenAConversationIsInUse(t *testing.T) {
	dir := t.TempDir()
	session := leaseTestSession(t, dir, "session-held")
	state := &App{
		palette:       Light(),
		expanded:      map[string]bool{},
		sessionLeases: map[string]bool{sessionLeaseKey(session): true},
	}
	project := projects.Project{ID: "p1", Name: "proj", Path: dir}
	tt := ui.NewTester(func(c *ui.Context) {
		state.sessionRow(c, project, session, nil)
	}, 320, int(sessionRowHeight))
	tt.Frame()
	for _, text := range tt.Texts() {
		if text == "占用中" {
			return
		}
	}
	t.Fatalf("the row does not say it is in use; texts = %v", tt.Texts())
}
