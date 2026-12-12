// Package indexdb owns CodeBay's session index: the SQLite file that stores
// metadata only. It is the single writer of that file (see docs/go-core-plan.md
// §3.4), and its schema is the one the macOS client already reads.
package indexdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "modernc.org/sqlite"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

const (
	// scannedIDVersion must match the Swift scanner: bump it when resume keys
	// derived from the same transcript change.
	scannedIDVersion = 4
	// writerMarker tells an older client that this process owns writes.
	writerMarker = "go"
)

// Store is one open index database.
type Store struct {
	db   *sql.DB
	path string
}

// Open creates the store if needed, brings the schema up to date, and records
// this process as the writer. A second writer is rejected by SQLite itself.
func Open(path string) (*Store, error) {
	return open(path, 5000)
}

func open(path string, busyTimeoutMS int) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("indexdb: create directory: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)&_txlock=immediate",
		path, busyTimeoutMS)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("indexdb: open %s: %w", path, err)
	}
	// A single connection keeps WAL bookkeeping and transaction ordering local to
	// this process; concurrent callers still serialize on database/sql.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Path is the database file.
func (s *Store) Path() string { return s.path }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sessions (
			stable_id TEXT PRIMARY KEY,
			id TEXT NOT NULL,
			agent TEXT NOT NULL,
			project_id TEXT NOT NULL,
			title TEXT NOT NULL,
			last_active REAL NOT NULL,
			message_count INTEGER,
			file_url TEXT,
			raw_meta TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS sessions_project_active
			ON sessions(project_id, last_active DESC)`,
		`CREATE TABLE IF NOT EXISTS archived_sessions (
			stable_id TEXT PRIMARY KEY,
			id TEXT NOT NULL,
			agent TEXT NOT NULL,
			project_id TEXT NOT NULL,
			title TEXT NOT NULL,
			last_active REAL NOT NULL,
			message_count INTEGER,
			file_url TEXT,
			raw_meta TEXT NOT NULL,
			archived_at REAL NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS archived_sessions_project
			ON archived_sessions(project_id)`,
		`CREATE TABLE IF NOT EXISTS sync_state (
			source TEXT NOT NULL,
			project_id TEXT NOT NULL,
			synced_at REAL NOT NULL,
			PRIMARY KEY(source, project_id)
		)`,
		`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("indexdb: schema: %w", err)
		}
	}
	return s.scanMigration()
}

// scanMigration mirrors SessionIndexStore.migrateScannedIDs: rows derived by an
// older heuristic must not survive, because the UI would offer a resume the CLI
// rejects.
func (s *Store) scanMigration() error {
	stored := 1
	if raw, ok, err := s.metaValue("scanned_id_version"); err != nil {
		return err
	} else if ok {
		if _, scanErr := fmt.Sscanf(raw, "%d", &stored); scanErr != nil {
			stored = 1
		}
	}
	if stored < scannedIDVersion {
		if stored < 3 {
			omp := string(agentsession.OMP)
			if _, err := s.db.Exec("DELETE FROM sessions WHERE agent = ?", omp); err != nil {
				return err
			}
			if _, err := s.db.Exec("DELETE FROM sync_state WHERE source = ?", omp); err != nil {
				return err
			}
		}
		if stored < 4 {
			openCode := string(agentsession.OpenCode)
			if _, err := s.db.Exec(
				"DELETE FROM sessions WHERE agent = ? AND (file_url IS NULL OR file_url NOT LIKE '%.db')",
				openCode); err != nil {
				return err
			}
		}
		if err := s.setMeta("scanned_id_version", fmt.Sprint(scannedIDVersion)); err != nil {
			return err
		}
	}
	return s.setMeta("writer", writerMarker)
}

// WriterMarker reports which process owns writes ("go" once this store opened).
func (s *Store) WriterMarker(ctx context.Context) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key='writer'").Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *Store) metaValue(key string) (string, bool, error) {
	var value string
	err := s.db.QueryRow("SELECT value FROM meta WHERE key=?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

func (s *Store) setMeta(key, value string) error {
	_, err := s.db.Exec(
		"INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, value)
	return err
}

// projectPathMetaKey stores the cleaned directory last scanned for a project.
func projectPathMetaKey(projectID string) string {
	return "project_path:" + projectKey(projectID)
}

// ProjectPath reports the directory last scanned for projectID, or "" when
// none has been recorded yet.
func (s *Store) ProjectPath(ctx context.Context, projectID string) (string, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key=?", projectPathMetaKey(projectID)).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

// SetProjectPath records the cleaned directory scanned for projectID.
func (s *Store) SetProjectPath(ctx context.Context, projectID, projectPath string) error {
	clean := filepath.Clean(projectPath)
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		projectPathMetaKey(projectID), clean)
	return err
}

// ReplaceProject atomically drops every previously indexed row for projectID
// (live sessions, archived identities and sync timestamps) and writes the
// fresh scan results for projectPath. Used when a project is relocated so
// conversations always reflect the current directory rather than an old one.
func (s *Store) ReplaceProject(ctx context.Context, projectID, projectPath string, byAgent map[string][]agentsession.AgentSession, scannedAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("indexdb: begin replace project: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	key := projectKey(projectID)
	for _, statement := range []string{
		"DELETE FROM sessions WHERE project_id = ?",
		"DELETE FROM archived_sessions WHERE project_id = ?",
		"DELETE FROM sync_state WHERE project_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, statement, key); err != nil {
			return fmt.Errorf("indexdb: clear project %s: %w", key, err)
		}
	}

	kinds := make([]string, 0, len(byAgent))
	for kind := range byAgent {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		if err := upsertTx(ctx, tx, byAgent[kind], kind, scannedAt); err != nil {
			return err
		}
	}
	if projectPath != "" {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
			projectPathMetaKey(projectID), filepath.Clean(projectPath)); err != nil {
			return fmt.Errorf("indexdb: save project path: %w", err)
		}
	}
	return tx.Commit()
}

// Upsert writes one scan's sessions. Archived identities stay archived; a row
// whose file already has a newer identity is dropped, except for shared stores
// where every session names the same database file.
func (s *Store) Upsert(ctx context.Context, sessions []agentsession.AgentSession, source string, scannedAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("indexdb: begin upsert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertTx(ctx, tx, sessions, source, scannedAt); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertTx(ctx context.Context, tx *sql.Tx, sessions []agentsession.AgentSession, source string, scannedAt time.Time) error {

	archived, err := archivedIDs(ctx, tx)
	if err != nil {
		return err
	}
	const insert = `INSERT INTO sessions
		(stable_id, id, agent, project_id, title, last_active, message_count, file_url, raw_meta)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(stable_id) DO UPDATE SET
			title=excluded.title,
			last_active=excluded.last_active,
			message_count=excluded.message_count,
			file_url=excluded.file_url,
			raw_meta=excluded.raw_meta`
	reconciled := map[string]struct{}{}
	for _, session := range sessions {
		stable := session.StableIdentity()
		if _, skip := archived[stable]; skip {
			continue
		}
		meta, err := encodeMeta(session.RawMeta)
		if err != nil {
			return err
		}
		var count any
		if session.MessageCount != nil {
			count = *session.MessageCount
		}
		var file any
		if session.FileURL != nil {
			file = session.FileURL.Path()
		}
		if _, err := tx.ExecContext(ctx, insert,
			stable, session.ID, string(session.Agent), session.ProjectID, session.Title,
			session.LastActiveAt.UnixNano()/int64(time.Second), count, file, meta); err != nil {
			return fmt.Errorf("indexdb: upsert %s: %w", stable, err)
		}
		if session.FileURL == nil || session.FileURLIsSharedStore() {
			continue
		}
		path := session.FileURL.Path()
		key := stable + "" + path
		if _, seen := reconciled[key]; seen {
			continue
		}
		reconciled[key] = struct{}{}
		if _, err := tx.ExecContext(ctx,
			"DELETE FROM sessions WHERE agent=? AND project_id=? AND file_url=? AND stable_id<>?",
			string(session.Agent), session.ProjectID, path, stable); err != nil {
			return fmt.Errorf("indexdb: drop replaced rows: %w", err)
		}
	}
	if len(sessions) > 0 {
		if err := setSync(ctx, tx, source, sessions[0].ProjectID, scannedAt); err != nil {
			return err
		}
	}
	return nil
}

// Archive moves one session out of the live table; the agent's own history is
// untouched, and a later scan cannot bring the row back.
func (s *Store) Archive(ctx context.Context, session agentsession.AgentSession, archivedAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	meta, err := encodeMeta(session.RawMeta)
	if err != nil {
		return err
	}
	var count any
	if session.MessageCount != nil {
		count = *session.MessageCount
	}
	var file any
	if session.FileURL != nil {
		file = session.FileURL.Path()
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO archived_sessions
		(stable_id,id,agent,project_id,title,last_active,message_count,file_url,raw_meta,archived_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		session.StableIdentity(), session.ID, string(session.Agent), session.ProjectID,
		session.Title, session.LastActiveAt.UnixNano()/int64(time.Second), count, file, meta,
		archivedAt.UnixNano()/int64(time.Second)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE stable_id=?",
		session.StableIdentity()); err != nil {
		return err
	}
	return tx.Commit()
}

// ArchivedStableIDs is what a scan skips so archiving is permanent.
func (s *Store) ArchivedStableIDs(ctx context.Context) (map[string]struct{}, error) {
	return archivedIDs(ctx, s.db)
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func archivedIDs(ctx context.Context, q queryer) (map[string]struct{}, error) {
	rows, err := q.QueryContext(ctx, "SELECT stable_id FROM archived_sessions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}
