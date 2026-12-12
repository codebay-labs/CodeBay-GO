package indexdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// projectKey is the spelling rows are stored under. Writes canonicalise the UUID,
// so a read has to as well or a caller passing the lowercase form finds nothing.
func projectKey(raw string) string {
	if canonical, ok := agentsession.CanonicalProjectID(raw); ok {
		return canonical
	}
	return raw
}

// Load returns a project's live sessions, newest first.
func (s *Store) Load(ctx context.Context, projectID string, agents []string, limit int) ([]agentsession.AgentSession, error) {
	if agents != nil && len(agents) == 0 {
		return nil, nil
	}
	query := `SELECT id, agent, project_id, title, last_active, message_count, file_url, raw_meta
		FROM sessions WHERE project_id = ?`
	args := []any{projectKey(projectID)}
	if agents != nil {
		query += " AND agent IN (" + placeholders(len(agents)) + ")"
		for _, a := range agents {
			args = append(args, a)
		}
	}
	query += " ORDER BY last_active DESC"
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}
	return s.scanSessions(ctx, query, args...)
}

// Search matches titles only: a project name is not something a session title
// has to contain. Newest first keeps the limit honest about what it drops.
func (s *Store) Search(ctx context.Context, query string, agents []string, limit int) ([]agentsession.AgentSession, error) {
	if agents != nil && len(agents) == 0 {
		return nil, nil
	}
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	sqlText := `SELECT id, agent, project_id, title, last_active, message_count, file_url, raw_meta
		FROM sessions WHERE title LIKE ? ESCAPE '!'`
	args := []any{likePattern(query)}
	if agents != nil {
		sqlText += " AND agent IN (" + placeholders(len(agents)) + ")"
		for _, a := range agents {
			args = append(args, a)
		}
	}
	sqlText += fmt.Sprintf(" ORDER BY last_active DESC LIMIT %d", limit)
	return s.scanSessions(ctx, sqlText, args...)
}

func likePattern(query string) string {
	var out []rune
	out = append(out, '%')
	for _, r := range query {
		if r == '!' || r == '%' || r == '_' {
			out = append(out, '!')
		}
		out = append(out, r)
	}
	out = append(out, '%')
	return string(out)
}

func placeholders(n int) string {
	out := ""
	for i := 0; i < n; i++ {
		if i > 0 {
			out += ","
		}
		out += "?"
	}
	return out
}

func (s *Store) scanSessions(ctx context.Context, query string, args ...any) ([]agentsession.AgentSession, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentsession.AgentSession
	for rows.Next() {
		var (
			id, agent, projectID, title, rawMeta string
			lastActive                           float64
			messageCount                         sql.NullInt64
			fileURL                              sql.NullString
		)
		if err := rows.Scan(&id, &agent, &projectID, &title, &lastActive, &messageCount, &fileURL, &rawMeta); err != nil {
			return nil, err
		}
		session := agentsession.AgentSession{
			ID:           id,
			Agent:        agentsession.AgentKind(agent),
			ProjectID:    projectID,
			Title:        title,
			LastActiveAt: time.Unix(0, int64(lastActive*float64(time.Second))).UTC(),
		}
		if messageCount.Valid {
			n := int(messageCount.Int64)
			session.MessageCount = &n
		}
		if fileURL.Valid {
			u := agentsession.FileURLForPath(fileURL.String)
			session.FileURL = &u
		}
		if err := json.Unmarshal([]byte(rawMeta), &session.RawMeta); err != nil {
			session.RawMeta = map[string]string{}
		}
		out = append(out, session)
	}
	return out, rows.Err()
}

// Counts returns per-project session counts, filtered the same way Load is.
func (s *Store) Counts(ctx context.Context, agents []string) (map[string]int, error) {
	if agents != nil && len(agents) == 0 {
		return map[string]int{}, nil
	}
	query := "SELECT project_id, COUNT(*) FROM sessions"
	args := []any{}
	if agents != nil {
		query += " WHERE agent IN (" + placeholders(len(agents)) + ")"
		for _, a := range agents {
			args = append(args, a)
		}
	}
	query += " GROUP BY project_id"
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var project string
		var n int
		if err := rows.Scan(&project, &n); err != nil {
			return nil, err
		}
		out[project] = n
	}
	return out, rows.Err()
}

// LastSync reports when a source last scanned a project.
func (s *Store) LastSync(ctx context.Context, source, projectID string) (time.Time, bool, error) {
	var at float64
	err := s.db.QueryRowContext(ctx,
		"SELECT synced_at FROM sync_state WHERE source=? AND project_id=?", source, projectKey(projectID)).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(0, int64(at*float64(time.Second))).UTC(), true, nil
}

// MarkSync records a scan without writing rows.
// DeleteProject drops every row a removed project left behind, archive included.
//
// A project that is gone has no history to list, and its archived identities would
// otherwise keep matching rows a later project reuses.
func (s *Store) DeleteProject(ctx context.Context, projectID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	key := projectKey(projectID)
	for _, statement := range []string{
		"DELETE FROM sessions WHERE project_id = ?",
		"DELETE FROM archived_sessions WHERE project_id = ?",
		"DELETE FROM sync_state WHERE project_id = ?",
	} {
		if _, err := tx.ExecContext(ctx, statement, key); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM meta WHERE key = ?", projectPathMetaKey(projectID)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MarkSync(ctx context.Context, source, projectID string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := setSync(ctx, tx, source, projectID, at); err != nil {
		return err
	}
	return tx.Commit()
}

// Checkpoint folds the WAL into the database file, which is what a backup or a
// writer hand-over needs before copying the file.
func (s *Store) Checkpoint(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

func setSync(ctx context.Context, tx *sql.Tx, source, projectID string, at time.Time) error {
	if projectID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_state(source,project_id,synced_at) VALUES(?,?,?)
		ON CONFLICT(source,project_id) DO UPDATE SET synced_at=excluded.synced_at`,
		source, projectID, at.UnixNano()/int64(time.Second))
	return err
}

func encodeMeta(meta map[string]string) (string, error) {
	if meta == nil {
		meta = map[string]string{}
	}
	b, err := json.Marshal(meta)
	return string(b), err
}
