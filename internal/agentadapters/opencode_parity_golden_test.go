package agentadapters

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	_ "modernc.org/sqlite"
)

// The client scans the OpenCode store itself. Both sides must derive one record
// from one database; the matching client tests are in
// Tests/CodeBayAgentsTests/OpenCodeStoreTests.swift.
const openCodeProjectPath = "/tmp/demo"

// writeOpenCodeStore builds the schema the CLI writes, one version at a time.
func writeOpenCodeStore(t *testing.T, path string, v2 bool) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if v2 {
		if _, err := db.Exec(`CREATE TABLE session_v2 (
			id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_updated INTEGER)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE session_message (
			session_id TEXT, type TEXT)`); err != nil {
			t.Fatal(err)
		}
	} else {
		if _, err := db.Exec(`CREATE TABLE session (
			id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_updated INTEGER)`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE message (
			session_id TEXT, type TEXT)`); err != nil {
			t.Fatal(err)
		}
	}
}

func insertOpenCodeSession(t *testing.T, path string, v2 bool, id, title, directory string, updated int64) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	table := "session"
	if v2 {
		table = "session_v2"
	}
	if _, err := db.Exec(
		"INSERT INTO "+table+" (id, title, directory, time_updated) VALUES (?, ?, ?, ?)",
		id, title, directory, updated,
	); err != nil {
		t.Fatal(err)
	}
}

func insertOpenCodeMessage(t *testing.T, path string, v2 bool, sessionID, kind string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	table := "message"
	if v2 {
		table = "session_message"
	}
	if _, err := db.Exec(
		"INSERT INTO "+table+" (session_id, type) VALUES (?, ?)", sessionID, kind,
	); err != nil {
		t.Fatal(err)
	}
}

func scanOpenCode(t *testing.T, store string) []agentsession.AgentSession {
	t.Helper()
	f := newFixture(t)
	settings := f.settings()
	settings.SessionsRoot = store
	sessions, err := NewOpenCode().Scan(
		context.Background(), Project{ID: testProjectID, Path: openCodeProjectPath}, settings)
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

// A 1.x store: `session` + `message`, counted over every message type.
func TestOpenCodeLegacySchemaGoldenMatchesTheClient(t *testing.T) {
	f := newFixture(t)
	store := f.mkdir(f.path("opencode"))
	dbPath := filepath.Join(store, "opencode.db")
	writeOpenCodeStore(t, dbPath, false)
	insertOpenCodeSession(t, dbPath, false, "ses_1", "First conversation", openCodeProjectPath, 1772354460000)
	insertOpenCodeSession(t, dbPath, false, "ses_other", "Someone else", "/tmp/other", 1772354520000)
	insertOpenCodeMessage(t, dbPath, false, "ses_1", "user")
	insertOpenCodeMessage(t, dbPath, false, "ses_1", "assistant")

	sessions := scanOpenCode(t, store)
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if session.ID != "ses_1" || session.Title != "First conversation" {
		t.Fatalf("session = %+v", session)
	}
	if session.MessageCount == nil || *session.MessageCount != 2 {
		t.Fatalf("messageCount = %v", session.MessageCount)
	}
	if session.RawMeta["format"] != "opencode-sqlite" {
		t.Fatalf("format = %q", session.RawMeta["format"])
	}
}

// A 2.x store: `session_v2` + `session_message`, counted over user and assistant
// turns only.
func TestOpenCodeV2SchemaGoldenMatchesTheClient(t *testing.T) {
	f := newFixture(t)
	store := f.mkdir(f.path("opencode"))
	dbPath := filepath.Join(store, "opencode.db")
	writeOpenCodeStore(t, dbPath, true)
	insertOpenCodeSession(t, dbPath, true, "ses_v2", "Migrated conversation", openCodeProjectPath, 1772354600000)
	insertOpenCodeMessage(t, dbPath, true, "ses_v2", "user")
	insertOpenCodeMessage(t, dbPath, true, "ses_v2", "assistant")
	// A tool row is not a turn, so the count ignores it.
	insertOpenCodeMessage(t, dbPath, true, "ses_v2", "tool")

	sessions := scanOpenCode(t, store)
	if len(sessions) != 1 {
		t.Fatalf("scanned %d sessions, want 1", len(sessions))
	}
	session := sessions[0]
	if session.ID != "ses_v2" || session.Title != "Migrated conversation" {
		t.Fatalf("session = %+v", session)
	}
	if session.MessageCount == nil || *session.MessageCount != 2 {
		t.Fatalf("messageCount = %v, want 2 (tool rows excluded)", session.MessageCount)
	}
	if session.RawMeta["format"] != "opencode-sqlite-v2" {
		t.Fatalf("format = %q", session.RawMeta["format"])
	}
}
