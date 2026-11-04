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

// The client scans pi transcripts itself. Both sides must derive one record from
// one file; the matching client tests are in Tests/CodeBayAgentsTests/PiAdapterTests.swift.
func scanPiParity(t *testing.T, rows []string, name string) agentsession.AgentSession {
	t.Helper()
	f := newFixture(t)
	root := f.path("pi", "sessions")
	// The slug proves nothing: routing reads the header cwd, so the file sits in a
	// directory that deliberately does not match the project.
	dir := f.mkdir(filepath.Join(root, "-somewhere-else"))
	path := filepath.Join(dir, name)
	f.writeFile(path, strings.Join(rows, "\n"))
	past := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	settings := f.settings()
	settings.SessionsRoot = root
	sessions, err := NewPi().Scan(
		context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	return sessions[0]
}

const piParityUUID = "01a0b284-b3a6-71c2-b907-31c55595a8f7"

// The same transcript the client's probe test writes, field for field.
func TestPiTranscriptGoldenMatchesTheClient(t *testing.T) {
	session := scanPiParity(t, []string{
		`{"type":"session","version":3,"id":"01a0b284-b3a6-71c2-b907-31c55595a8f7","timestamp":"2026-09-18T03:17:16.326Z","cwd":"/tmp/demo"}`,
		`{"type":"thinking_level_change","id":"01cd1ffc","parentId":null,"thinkingLevel":"low"}`,
		`{"type":"message","id":"ecd164b3","parentId":"01cd1ffc","message":{"role":"user","content":[{"type":"text","text":"先把测试跑一遍"}],"timestamp":1789701440674}}`,
		`{"type":"message","id":"b76fcd17","parentId":"ecd164b3","message":{"role":"assistant","content":[{"type":"text","text":"好"}],"timestamp":1789701440694}}`,
	}, "2026-09-18T03-17-16-326Z_"+piParityUUID+".jsonl")

	if session.ID != piParityUUID {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Agent != agentsession.Pi {
		t.Fatalf("agent = %q", session.Agent)
	}
	// Only a user turn titles a session, never the assistant's reply.
	if session.Title != "先把测试跑一遍" {
		t.Fatalf("title = %q", session.Title)
	}
	// pi writes no turn count, so a partial-read number would be worse than none.
	if session.MessageCount != nil {
		t.Fatalf("messageCount = %v, want nil", session.MessageCount)
	}
	if session.RawMeta["format"] != "pi-jsonl" || session.RawMeta["scanner"] != "pi" {
		t.Fatalf("rawMeta = %v", session.RawMeta)
	}
}
