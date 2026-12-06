package agentadapters

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"

	_ "modernc.org/sqlite"
)

// The client scans OMP transcripts itself and shares the per-cwd walk with pi, but
// not the title rules: OMP carries its own title record. The matching client tests
// are in Tests/CodeBayAgentsTests/OMPAdapterTests.swift.
func scanOMPParity(t *testing.T, rows []string, name string) agentsession.AgentSession {
	t.Helper()
	f := newFixture(t)
	root := f.path("omp", "sessions")
	// The slug proves nothing: routing reads the header cwd.
	dir := f.mkdir(filepath.Join(root, "-somewhere-else"))
	path := filepath.Join(dir, name)
	f.writeFile(path, strings.Join(rows, "\n"))
	past := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	settings := f.settings()
	settings.SessionsRoot = root
	sessions, err := NewOMP().Scan(
		context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	return sessions[0]
}

const ompParityUUID = "01a09f9f-5188-77b8-acd0-7387c4ee257f"

// An OMP transcript: the header, then the title record OMP rewrites in place.
func TestOMPTranscriptGoldenMatchesTheClient(t *testing.T) {
	session := scanOMPParity(t, []string{
		`{"type":"session","id":"01a09f9f-5188-77b8-acd0-7387c4ee257f","cwd":"/tmp/demo","timestamp":"2026-09-14T11:13:33.576Z"}`,
		`{"type":"message","role":"user","text":"hello"}`,
		`{"type":"title","title":"重构标题"}`,
	}, "2026-09-14T11-13-33-576Z_"+ompParityUUID+".jsonl")

	if session.ID != ompParityUUID {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Agent != agentsession.OMP {
		t.Fatalf("agent = %q", session.Agent)
	}
	if session.Title != "重构标题" {
		t.Fatalf("title = %q", session.Title)
	}
	// OMP writes no turn count, so a partial-read number would be worse than none.
	if session.MessageCount != nil {
		t.Fatalf("messageCount = %v, want nil", session.MessageCount)
	}
	if session.RawMeta["format"] != "omp-jsonl" || session.RawMeta["scanner"] != "omp" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
}

// OMP rewrites its title record in place, so the last non-empty one wins. An
// empty value is not a rename: both sides keep what they had.
func TestOMPTitleKeepsTheLastNonEmpty(t *testing.T) {
	session := scanOMPParity(t, []string{
		`{"type":"session","id":"01a09f9f-5188-77b8-acd0-7387c4ee257f","cwd":"/tmp/demo"}`,
		`{"type":"title","title":"first"}`,
		`{"type":"title","title":""}`,
		`{"type":"title","title":"second"}`,
	}, "2026-09-14T11-13-33-576Z_"+ompParityUUID+".jsonl")

	if session.Title != "second" {
		t.Fatalf("title = %q, want the last non-empty", session.Title)
	}
}

// OMP 19.4+ writes an empty title record and keeps the generated title in
// history.db beside the store. This is a Go-side extension beyond the client
// parity rules above: the DB title names the session, and the first user turn
// stands in when there is no DB row, so neither falls back to the timestamp stem.
func TestOMPTitleFallsBackToHistoryDBThenFirstUser(t *testing.T) {
	f := newFixture(t)
	root := f.path("omp", "sessions")
	dir := f.mkdir(filepath.Join(root, "-tmp-demo"))
	name := "2026-12-06T01-52-27-230Z_" + ompParityUUID + ".jsonl"
	path := filepath.Join(dir, name)
	f.writeFile(path, strings.Join([]string{
		`{"type":"title","v":1,"title":"","pad":"   "}`,
		`{"type":"session","version":3,"id":"` + ompParityUUID + `","cwd":"/tmp/demo"}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"first user turn"}]}}`,
	}, "\n"))
	past := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	settings := f.settings()
	settings.SessionsRoot = root
	scan := func() agentsession.AgentSession {
		sessions, err := NewOMP().Scan(
			context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings)
		if err != nil {
			t.Fatal(err)
		}
		if len(sessions) != 1 {
			t.Fatalf("scanned %d sessions, want 1", len(sessions))
		}
		return sessions[0]
	}

	// No history.db yet: the first user turn names the session, not the stem.
	if got := scan().Title; got != "first user turn" {
		t.Fatalf("title = %q, want the first user turn", got)
	}

	// history.db beside the store carries OMP's generated title, which wins.
	writeOMPTitleDB(t, filepath.Join(filepath.Dir(root), "history.db"), ompParityUUID, "generated title")
	if got := scan().Title; got != "generated title" {
		t.Fatalf("title = %q, want the history.db title", got)
	}
}

// writeOMPTitleDB creates a WAL history.db and keeps a writer open for the test,
// mirroring a running OMP so the read-only scan can open the WAL store.
func writeOMPTitleDB(t *testing.T, path, id, title string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, stmt := range []string{
		"PRAGMA journal_mode=WAL",
		"CREATE TABLE session_titles (session_id TEXT PRIMARY KEY, title TEXT NOT NULL, updated_at INTEGER NOT NULL DEFAULT 0)",
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec("INSERT INTO session_titles (session_id, title) VALUES (?, ?)", id, title); err != nil {
		t.Fatal(err)
	}
}
