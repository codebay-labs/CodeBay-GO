package agentadapters

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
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
