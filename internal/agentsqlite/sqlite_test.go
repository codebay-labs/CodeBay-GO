package agentsqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// makeStore builds a tiny store with the shape a plugin declares.
func makeStore(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "store.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stmts := []string{
		"CREATE TABLE session (session_id TEXT, title TEXT, updated_at INTEGER)",
		"INSERT INTO session VALUES ('a', 'first', 100)",
		"INSERT INTO session VALUES ('b', 'second', 200)",
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestOpenReadOnlyRejectsWrites(t *testing.T) {
	path := makeStore(t)
	ctx := context.Background()
	db, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.db.ExecContext(ctx, "INSERT INTO session VALUES ('c','x',1)"); err == nil {
		t.Fatal("write succeeded on a read-only handle")
	}
}

func TestValidIdentifier(t *testing.T) {
	good := []string{"sessions", "_x", "a1", "A_B"}
	bad := []string{"", "1a", "a-b", "a b", "a;drop", "a\"b"}
	for _, s := range good {
		if !ValidIdentifier(s) {
			t.Errorf("rejected %q", s)
		}
	}
	for _, s := range bad {
		if ValidIdentifier(s) {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestSelectRejectsInjectedIdentifiers(t *testing.T) {
	path := makeStore(t)
	ctx := context.Background()
	db, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Select(ctx, "session; DROP TABLE session", []string{"session_id"}, "", false, 0); !errors.Is(err, ErrInvalidIdentifier) {
		t.Fatalf("table injection: %v", err)
	}
	if _, err := db.Select(ctx, "session", []string{"session_id\""}, "", false, 0); !errors.Is(err, ErrInvalidIdentifier) {
		t.Fatalf("column injection: %v", err)
	}
}

func TestSelectOrdersAndMapsByColumn(t *testing.T) {
	path := makeStore(t)
	ctx := context.Background()
	db, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Select(ctx, "session", []string{"title", "session_id"}, "updated_at", true, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows %d", len(rows))
	}
	if got := rows[0]["title"]; got != "second" {
		t.Fatalf("order not applied by updated_at DESC: %v", rows)
	}
	if _, ok := rows[0]["session_id"]; !ok {
		t.Fatalf("missing column: %v", rows[0])
	}
}

func TestMissingTableIsDistinguishable(t *testing.T) {
	path := makeStore(t)
	ctx := context.Background()
	db, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Select(ctx, "absent", []string{"id"}, "", false, 0); !errors.Is(err, ErrNoSuchTable) {
		t.Fatalf("want ErrNoSuchTable, got %v", err)
	}
}

func TestColumnsReturnsDeclarationOrder(t *testing.T) {
	path := makeStore(t)
	ctx := context.Background()
	db, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cols, err := db.Columns(ctx, "session")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"session_id", "title", "updated_at"}
	if len(cols) != len(want) {
		t.Fatalf("cols %v", cols)
	}
	for i := range want {
		if cols[i] != want[i] {
			t.Fatalf("cols %v want %v", cols, want)
		}
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	if got := LikePattern("100%_done"); got != `%100\%\_done%` {
		t.Fatalf("pattern %q", got)
	}
}
