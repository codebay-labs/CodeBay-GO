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

// The client scans Codex rollouts itself. Both sides must derive one record from
// one file; the matching client test is Tests/CodeBayAgentsTests/CodexTranscriptParityTests.swift.
func codexParitySession(t *testing.T, rows []string, name string) agentsession.AgentSession {
	t.Helper()
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	day := f.mkdir(f.path("codex", "sessions", "2026", "03", "01"))
	path := filepath.Join(day, name)
	f.writeFile(path, strings.Join(rows, "\n"))
	// Codex takes max(mtime, last timestamp); pin the mtime into the past or a
	// fresh fixture answers with the clock instead.
	past := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	settings := f.settings()
	settings.SessionsRoot = f.path("codex", "sessions")
	sessions, err := NewCodex().Scan(context.Background(), project, settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	return sessions[0]
}

func TestCodexRolloutGoldenMatchesTheClient(t *testing.T) {
	session := codexParitySession(t, []string{
		`{"type":"session_meta","payload":{"id":"0192aaaa-bbbb-cccc-dddd-eeeeeeeeeeee","cwd":"/Users/example/Demo","timestamp":"2026-03-01T10:00:00.000Z"}}`,
		`{"type":"response_item","timestamp":"2026-03-01T10:00:05.000Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Add a health endpoint"}]}}`,
		`{"type":"response_item","timestamp":"2026-03-01T10:01:00.000Z","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Done."}]}}`,
	}, "rollout-2026-03-01T10-00-00-0192aaaa.jsonl")

	if session.ID != "0192aaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Agent != agentsession.Codex {
		t.Fatalf("agent = %q", session.Agent)
	}
	if session.Title != "Add a health endpoint" {
		t.Fatalf("title = %q", session.Title)
	}
	if session.MessageCount == nil || *session.MessageCount != 2 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	
	if session.RawMeta["format"] != "codex-jsonl" {
		t.Fatalf("format = %q", session.RawMeta["format"])
	}
	if got := session.LastActiveAt.UTC().Format("2006-01-02T15:04:05Z"); got != "2026-03-01T10:01:00Z" {
		t.Fatalf("lastActiveAt = %v", got)
	}
}

func TestCodexWithoutAHeaderIDUsesTheRolloutStem(t *testing.T) {
	session := codexParitySession(t, []string{
		`{"type":"session_meta","payload":{"cwd":"/Users/example/Demo","timestamp":"2026-03-01T10:00:00.000Z"}}`,
		`{"type":"response_item","timestamp":"2026-03-01T10:00:01.000Z","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"No id in the header"}]}}`,
	}, "rollout-2026-03-01T10-00-00-0192bbbb.jsonl")

	if session.ID != "2026-03-01T10-00-00-0192bbbb" {
		t.Fatalf("id = %q, want the stem minus rollout-", session.ID)
	}
	if session.MessageCount == nil || *session.MessageCount != 1 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
}
