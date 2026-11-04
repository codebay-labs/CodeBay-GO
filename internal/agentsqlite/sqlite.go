// Package agentsqlite reads the SQLite stores agent CLIs write.
//
// Every query goes through identifier validation and parameter binding: an
// agent's manifest names tables and columns, and a manifest is data, not code.
package agentsqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	// ErrInvalidIdentifier rejects anything outside [A-Za-z_][A-Za-z0-9_]*.
	ErrInvalidIdentifier = errors.New("agentsqlite: invalid identifier")
	// ErrNoSuchTable means the store has not written this table yet.
	ErrNoSuchTable = errors.New("agentsqlite: no such table")
	// ErrNoSuchColumn means the manifest and the store disagree.
	ErrNoSuchColumn = errors.New("agentsqlite: no such column")
)

// DB is a read-only handle on one agent store.
type DB struct {
	db   *sql.DB
	path string
}

// OpenReadOnly opens path without the ability to write. The busy timeout keeps a
// scan from failing while the CLI is mid-write, which is the normal case.
func OpenReadOnly(ctx context.Context, path string) (*DB, error) {
	dsn := "file:" + path + "?mode=ro&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("agentsqlite: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("agentsqlite: ping %s: %w", path, err)
	}
	return &DB{db: db, path: path}, nil
}

func (d *DB) Close() error { return d.db.Close() }

// Path is the store this handle reads.
func (d *DB) Path() string { return d.path }

// ValidIdentifier reports whether name is safe to quote as an identifier.
func ValidIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r == '_':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func check(name string) error {
	if !ValidIdentifier(name) {
		return fmt.Errorf("%w: %q", ErrInvalidIdentifier, name)
	}
	return nil
}

// TableExists reports whether the store has the table.
func (d *DB) TableExists(ctx context.Context, table string) (bool, error) {
	if err := check(table); err != nil {
		return false, err
	}
	var n int
	err := d.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// Columns lists the real column names of table, in declaration order.
func (d *DB) Columns(ctx context.Context, table string) ([]string, error) {
	if err := check(table); err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, "PRAGMA table_info(\""+table+"\")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var (
			cid, notNull, pk int
			name, typ        string
			dflt             any
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// Select reads the named columns from one table. orderBy and limit are optional;
// every value is returned by column name so callers do not depend on order.
func (d *DB) Select(
	ctx context.Context, table string, columns []string, orderBy string, descending bool, limit int,
) ([]map[string]any, error) {
	if err := check(table); err != nil {
		return nil, err
	}
	for _, c := range columns {
		if err := check(c); err != nil {
			return nil, err
		}
	}
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = "\"" + c + "\""
	}
	q := "SELECT " + strings.Join(quoted, ",") + " FROM \"" + table + "\""
	if orderBy != "" {
		if err := check(orderBy); err != nil {
			return nil, err
		}
		q += " ORDER BY \"" + orderBy + "\""
		if descending {
			q += " DESC"
		}
	}
	if limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := d.db.QueryContext(ctx, q)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchTable, table)
		}
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		values := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		record := make(map[string]any, len(names))
		for i, name := range names {
			record[name] = values[i]
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

// LikePattern turns user text into a LIKE pattern where %, _ and the escape
// character are literals. Pair it with ESCAPE '\' in the query.
func LikePattern(query string) string {
	var b strings.Builder
	b.WriteByte('%')
	for _, r := range query {
		if r == '\\' || r == '%' || r == '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('%')
	return b.String()
}

// Query runs one read built from identifiers the caller already validated; every
// value is bound. It exists for the joins and aggregates a store's own schema
// needs, which Select's table/column shape cannot express.
func (d *DB) Query(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, fmt.Errorf("%w: %v", ErrNoSuchTable, err)
		}
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		values := make([]any, len(names))
		ptrs := make([]any, len(names))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		record := make(map[string]any, len(names))
		for i, name := range names {
			record[name] = values[i]
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

// Text reads a string column from one record, tolerating NULL and []byte.
func Text(record map[string]any, column string) string {
	switch value := record[column].(type) {
	case string:
		return value
	case []byte:
		return string(value)
	default:
		return ""
	}
}

// Int64 reads an integer column from one record; a missing or NULL value is 0.
func Int64(record map[string]any, column string) int64 {
	switch value := record[column].(type) {
	case int64:
		return value
	case int:
		return int64(value)
	case float64:
		return int64(value)
	default:
		return 0
	}
}
