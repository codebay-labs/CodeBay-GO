package agentadapters

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// The client scans Claude transcripts itself, so both sides have to derive the
// same record from the same bytes. These goldens are that agreement written down:
// a change on either side that alters the record fails here rather than showing up
// as two different session rails on one machine.
func TestClaudeTranscriptGoldenMatchesTheClient(t *testing.T) {
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	dir := f.mkdir(f.path("home", ".claude", "projects", "-Users-example-Demo"))
	f.writeFile(filepath.Join(dir, "11111111-2222-3333-4444-555555555555.jsonl"),
		strings.Join([]string{
			`{"type":"user","sessionId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","message":{"role":"user","content":"Fix the parser bug in main.go"},"cwd":"/Users/example/Demo","timestamp":"2026-03-01T10:00:00.000Z"}`,
			`{"type":"assistant","sessionId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","message":{"role":"assistant","content":"Looking at it now."},"timestamp":"2026-03-01T10:00:05.000Z"}`,
			`{"type":"assistant","sessionId":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","message":{"role":"assistant","content":"Fixed."},"timestamp":"2026-03-01T10:01:00.000Z"}`,
		}, "\n"))

	session := singleSession(t, mustScan(t, NewClaude(), project, f.settings()))

	// The sessionId field wins over the filename, as the client parser does.
	if session.ID != "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
		t.Fatalf("id = %q", session.ID)
	}
	if session.Title != "Fix the parser bug in main.go" {
		t.Fatalf("title = %q", session.Title)
	}
	if got := session.LastActiveAt.UTC().Format("2006-01-02T15:04:05Z"); got != "2026-03-01T10:01:00Z" {
		t.Fatalf("lastActiveAt = %v", got)
	}
	if session.MessageCount == nil || *session.MessageCount != 3 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	if session.RawMeta["format"] != "jsonl" {
		t.Fatalf("format = %q, want jsonl", session.RawMeta["format"])
	}

	// The wire shape is what the client decodes; pin the key names too.
	body, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"\"id\"", "\"agent\"", "\"projectID\"", "\"title\"", "\"lastActiveAt\"",
		"\"messageCount\"", "\"fileURL\"", "\"rawMeta\"",
	} {
		if !strings.Contains(string(body), key) {
			t.Errorf("the encoded record has no %s: %s", key, body)
		}
	}
}

// A transcript with no sessionId uses the filename, extension and all: that is the
// identity the client stores, so the two must not differ here either.
func TestClaudeTranscriptWithoutSessionIdUsesTheFullFilename(t *testing.T) {
	f := newFixture(t)
	project := Project{ID: testProjectID, Path: "/Users/example/Demo"}
	dir := f.mkdir(f.path("home", ".claude", "projects", "-Users-example-Demo"))
	name := "11111111-2222-3333-4444-555555555555.jsonl"
	f.writeFile(filepath.Join(dir, name),
		`{"type":"user","message":{"role":"user","content":"No id field"},"timestamp":"2026-03-01T10:00:00.000Z"}`)

	session := singleSession(t, mustScan(t, NewClaude(), project, f.settings()))
	if session.ID != name {
		t.Fatalf("id = %q, want the filename %q", session.ID, name)
	}
	if session.MessageCount == nil || *session.MessageCount != 1 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
}
