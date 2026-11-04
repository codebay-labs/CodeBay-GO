package agentadapters

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// writeSessionDatabase makes a plugin-style store: one row per conversation.
func writeSessionDatabase(t *testing.T, path string, rows [][4]string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(
		"CREATE TABLE conversations (id TEXT PRIMARY KEY, title TEXT, cwd TEXT, updated_at INTEGER)",
	); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if _, err := db.Exec(
			"INSERT INTO conversations (id, title, cwd, updated_at) VALUES (?, ?, ?, ?)",
			row[0], row[1], row[2], row[3],
		); err != nil {
			t.Fatal(err)
		}
	}
}

func customWithStore(t *testing.T, database, projectMatch string) *Custom {
	t.Helper()
	definition := CustomAgentDefinition{
		ID:   "internal-db",
		Name: "Internal",
		SQLite: []byte(`{"database": "` + database + `", ` +
			`"table": "conversations", "idColumn": "id", "titleColumn": "title", ` +
			`"timeColumn": "updated_at", "projectColumn": "cwd", "projectMatch": "` + projectMatch + `"}`),
	}
	return NewCustom(definition)
}

// A database-backed plugin used to list nothing at all: the daemon declared the
// scan unimplemented while the client could already read one.
func TestCustomReadsASQLiteStore(t *testing.T) {
	f := newFixture(t)
	dbPath := f.path("store.sqlite")
	writeSessionDatabase(t, dbPath, [][4]string{
		{"s-1", "First conversation", "/tmp/demo", "1772354460"},
		{"s-2", "Second conversation", "/tmp/demo", "1772354520"},
	})

	sessions, err := customWithStore(t, dbPath, "equals").Scan(
		context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("scanned %d sessions, want 2", len(sessions))
	}
	// Newest first, and the id the CLI resumes by.
	if sessions[0].ID != "s-2" || sessions[0].Title != "Second conversation" {
		t.Fatalf("first session = %+v", sessions[0])
	}
	if sessions[0].RawMeta["format"] != "plugin-sqlite" {
		t.Fatalf("format = %q, want plugin-sqlite", sessions[0].RawMeta["format"])
	}
}

// Only the open project rows belong to it; another project stays out.
func TestCustomFiltersByProject(t *testing.T) {
	f := newFixture(t)
	dbPath := f.path("store.sqlite")
	writeSessionDatabase(t, dbPath, [][4]string{
		{"inside", "Mine", "/tmp/demo", "1772354460"},
		{"below", "Inside a subdirectory", "/tmp/demo/pkg", "1772354520"},
		{"outside", "Someone else", "/tmp/other", "1772354580"},
	})
	project := Project{ID: testProjectID, Path: "/tmp/demo"}

	exact, err := customWithStore(t, dbPath, "equals").Scan(context.Background(), project, f.settings())
	if err != nil {
		t.Fatal(err)
	}
	if len(exact) != 1 || exact[0].ID != "inside" {
		t.Fatalf("equals match returned %d sessions", len(exact))
	}

	prefix, err := customWithStore(t, dbPath, "prefix").Scan(context.Background(), project, f.settings())
	if err != nil {
		t.Fatal(err)
	}
	if len(prefix) != 2 {
		t.Fatalf("prefix match returned %d sessions, want 2", len(prefix))
	}
}

// An identifier a plugin controls is refused before it reaches a query, so a
// definition cannot smuggle SQL through a table or column name.
func TestCustomRefusesAnUnsafeIdentifier(t *testing.T) {
	f := newFixture(t)
	dbPath := f.path("store.sqlite")
	writeSessionDatabase(t, dbPath, [][4]string{{"s-1", "One", "/tmp/demo", "1772354460"}})

	definition := CustomAgentDefinition{
		ID:   "unsafe",
		Name: "Unsafe",
		SQLite: []byte(`{"database": "` + dbPath + `", ` +
			`"table": "conversations; DROP TABLE conversations", "idColumn": "id"}`),
	}
	sessions, err := NewCustom(definition).Scan(
		context.Background(), Project{ID: testProjectID, Path: "/tmp/demo"}, f.settings())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 0 {
		t.Fatalf("an unsafe definition listed %d sessions", len(sessions))
	}
}
