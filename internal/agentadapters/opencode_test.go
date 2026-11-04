package agentadapters

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// openCodeStore builds the two schemas a migrated store keeps.
func openCodeStore(t *testing.T, project string) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "opencode.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := []string{
		`CREATE TABLE session (id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_updated INTEGER)`,
		`CREATE TABLE message (session_id TEXT, type TEXT)`,
		`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, title TEXT, directory TEXT, time_updated INTEGER)`,
		`CREATE TABLE session_message (session_id TEXT, type TEXT, seq INTEGER, data TEXT)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	insert := []string{
		`INSERT INTO session VALUES ('v1-a', 'old schema', '` + project + `', 1700000000000)`,
		`INSERT INTO message VALUES ('v1-a', 'user'), ('v1-a', 'assistant')`,
		`INSERT INTO session_v2 VALUES ('v2-b', '', '` + project + `', 1700000100000)`,
		`INSERT INTO session_v2 VALUES ('v2-c', 'named', '` + project + `/sub', 1700000200000)`,
		`INSERT INTO session_v2 VALUES ('elsewhere', 'other', '/tmp/elsewhere', 1700000300000)`,
		`INSERT INTO session_message VALUES ('v2-b', 'user', 1, '{"text":"fix the bug"}')`,
		`INSERT INTO session_message VALUES ('v2-b', 'assistant', 2, '{}')`,
	}
	for _, stmt := range insert {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestOpenCodeReadsBothSchemas(t *testing.T) {
	project := t.TempDir()
	dbPath := openCodeStore(t, project)
	adapter := NewOpenCode()
	sessions, err := adapter.Scan(context.Background(),
		Project{ID: "11111111-1111-1111-1111-111111111111", Path: project},
		Settings{SessionsRoot: filepath.Dir(dbPath)})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("sessions %+v", sessions)
	}
	byID := map[string]int{}
	for i, session := range sessions {
		byID[session.ID] = i
	}
	if _, ok := byID["v1-a"]; !ok {
		t.Fatalf("v1 schema missing: %+v", sessions)
	}
	v2 := sessions[byID["v2-b"]]
	if v2.Title != "fix the bug" {
		t.Fatalf("v2 title fallback %q", v2.Title)
	}
	if v2.MessageCount == nil || *v2.MessageCount != 2 {
		t.Fatalf("v2 count %+v", v2.MessageCount)
	}
	if !v2.FileURLIsSharedStore() {
		t.Fatal("store-backed session not marked shared")
	}
	if !v2.LastActiveAt.Equal(time.UnixMilli(1700000100000).UTC()) {
		t.Fatalf("time %v", v2.LastActiveAt)
	}
}

func TestOpenCodeLegacyStore(t *testing.T) {
	root := t.TempDir()
	project := t.TempDir()
	dir := filepath.Join(root, "storage", "session", "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	record := `{"id":"legacy-1","title":"old session","directory":"` + project + `","time":{"updated":1700000000000}}`
	if err := os.WriteFile(filepath.Join(dir, "legacy-1.json"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	sessions, err := NewOpenCode().Scan(context.Background(),
		Project{ID: "11111111-1111-1111-1111-111111111111", Path: project},
		Settings{SessionsRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Title != "old session" {
		t.Fatalf("legacy sessions %+v", sessions)
	}
}
