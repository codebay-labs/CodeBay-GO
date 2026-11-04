package agentadapters

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentscan"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
)

// customSQLite is a plugin-declared database store, as the format describes it.
// Every identifier is validated before it reaches a query and every path value is
// bound, so nothing a plugin controls is interpolated.
type customSQLite struct {
	Database           string   `json:"database"`
	Table              string   `json:"table"`
	IDColumn           string   `json:"idColumn"`
	TitleColumn        string   `json:"titleColumn,omitempty"`
	TimeColumn         string   `json:"timeColumn,omitempty"`
	ProjectColumn      string   `json:"projectColumn,omitempty"`
	MessageCountColumn string   `json:"messageCountColumn,omitempty"`
	ProjectMatch       string   `json:"projectMatch,omitempty"`
	Columns            []string `json:"-"`
}

// customSQLiteRowLimit matches the client's bound: a refresh stays cheap on a
// store holding more sessions than anyone scrolls.
const customSQLiteRowLimit = 2000

// scanSQLite reads one row per conversation out of a plugin's database.
func (c *Custom) scanSQLite(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	var store customSQLite
	if err := json.Unmarshal(c.definition.SQLite, &store); err != nil {
		return nil, nil
	}
	if !store.valid() {
		return nil, nil
	}
	path := resolvePath(store.Database)
	if !fileExists(path) {
		return nil, nil
	}
	db, err := agentsqlite.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, nil
	}
	defer db.Close()

	rows, err := db.Query(ctx, store.query(project, settings.home()))
	if err != nil {
		return nil, nil
	}
	sessions := make([]agentsession.AgentSession, 0, len(rows))
	for _, row := range rows {
		if len(sessions) >= customSQLiteRowLimit {
			break
		}
		session, ok := store.session(row, c.Kind(), project, path)
		if !ok {
			continue
		}
		if !settings.fresh(session.LastActiveAt) {
			continue
		}
		sessions = append(sessions, session)
	}
	sortSessions(sessions)
	return sessions, nil
}

// valid reports whether every identifier is safe and the two required ones are
// present. The check is up front because a bad name is a broken definition, not a
// query that failed.
func (s customSQLite) valid() bool {
	if s.Table == "" || s.IDColumn == "" || s.Database == "" {
		return false
	}
	for _, name := range []string{
		s.Table, s.IDColumn, s.TitleColumn, s.TimeColumn, s.ProjectColumn, s.MessageCountColumn,
	} {
		if name != "" && !agentsqlite.ValidIdentifier(name) {
			return false
		}
	}
	return true
}

func (s customSQLite) match() string {
	if s.ProjectMatch == "" {
		return "any"
	}
	return s.ProjectMatch
}

// query selects the declared columns and filters by the project the way the
// definition asked; an unknown match mode reads every row rather than none.
func (s customSQLite) query(project Project, home string) string {
	columns := []string{s.IDColumn}
	for _, name := range []string{s.TitleColumn, s.TimeColumn, s.ProjectColumn, s.MessageCountColumn} {
		if name != "" {
			columns = append(columns, name)
		}
	}
	quoted := make([]string, 0, len(columns))
	for _, name := range columns {
		quoted = append(quoted, quoteIdentifier(name))
	}
	sql := "SELECT " + strings.Join(quoted, ", ") + " FROM " + quoteIdentifier(s.Table)
	if s.ProjectColumn == "" || s.match() == "any" {
		return sql
	}
	column := quoteIdentifier(s.ProjectColumn)
	path := canonicalPath(project.Path, home)
	switch s.match() {
	case "equals":
		return sql + " WHERE " + column + " = " + sqlString(path)
	case "prefix":
		like := sqlString(agentsqlite.LikePattern(path) + "/%")
		return sql + " WHERE (" + column + " = " + sqlString(path) + " OR " + column + " LIKE " + like + ")"
	case "contains":
		return sql + " WHERE " + column + " LIKE " + sqlString("%"+agentsqlite.LikePattern(path)+"%")
	}
	return sql
}

// session is one row as a session record; false when the row carries no id.
func (s customSQLite) session(
	row map[string]any, kind agentsession.AgentKind, project Project, path string,
) (agentsession.AgentSession, bool) {
	id := strings.TrimSpace(agentsqlite.Text(row, s.IDColumn))
	if id == "" {
		return agentsession.AgentSession{}, false
	}
	title := untitledTitle
	if s.TitleColumn != "" {
		if text := strings.TrimSpace(agentsqlite.Text(row, s.TitleColumn)); text != "" {
			title = firstLine(text)
		}
	}
	lastActive := time.Time{}
	if s.TimeColumn != "" {
		lastActive = sqliteTime(row[s.TimeColumn])
	}
	meta := map[string]string{"format": "plugin-sqlite", "database": path}
	if s.ProjectColumn != "" {
		meta["project"] = agentsqlite.Text(row, s.ProjectColumn)
	}
	return buildSession(kind, project, id, title, lastActive, nil, path, meta), true
}

// sqliteTime reads a declared time column whatever shape it holds: epoch seconds,
// epoch milliseconds or ISO-8601 text.
func sqliteTime(value any) time.Time {
	switch typed := value.(type) {
	case int64:
		if typed > 1_000_000_000_000 {
			return time.UnixMilli(typed).UTC()
		}
		return time.Unix(typed, 0).UTC()
	case float64:
		return sqliteTime(int64(typed))
	case string:
		if when, ok := agentscan.ParseTimestamp(typed); ok {
			return when
		}
	}
	return time.Time{}
}

func quoteIdentifier(name string) string {
	return "\"" + strings.ReplaceAll(name, "\"", "\"\"") + "\""
}

func sqlString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
