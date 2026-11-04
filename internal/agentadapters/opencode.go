package agentadapters

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
)

// OpenCode reads ~/.local/share/opencode/opencode.db. A 1.x store writes
// session+message, a 2.x store writes session_v2+session_message, and a migrated
// store keeps both, so the reader merges whichever table sets exist.
type OpenCode struct{}

// NewOpenCode returns the SQLite-backed adapter.
func NewOpenCode() *OpenCode { return &OpenCode{} }

// Kind is the agent this adapter indexes.
func (*OpenCode) Kind() agentsession.AgentKind { return agentsession.OpenCode }

// Scan reads the shared store, never a per-project file: every session row names
// the same database, which is why its sessions are marked as a shared store.
func (o *OpenCode) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	root := settings.root("~/.local/share/opencode")
	dbPath := filepath.Join(root, "opencode.db")
	if !fileExists(dbPath) {
		return o.legacySessions(ctx, root, project, settings)
	}
	db, err := agentsqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	byID := map[string]agentsession.AgentSession{}
	hasSession, err := db.TableExists(ctx, "session")
	if err != nil {
		return nil, err
	}
	if hasSession {
		counts := map[string]int{}
		if hasMessage, _ := db.TableExists(ctx, "message"); hasMessage {
			counts, err = messageCounts(ctx, db, "message", "")
			if err != nil {
				return nil, err
			}
		}
		rows, err := sessionRows(ctx, db, "session", project, settings)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			session := openCodeSession(row, project, dbPath, counts, "opencode-sqlite")
			byID[session.ID] = session
		}
	}
	hasV2, err := db.TableExists(ctx, "session_v2")
	if err != nil {
		return nil, err
	}
	if hasV2 {
		counts := map[string]int{}
		if hasMessage, _ := db.TableExists(ctx, "session_message"); hasMessage {
			counts, err = messageCounts(ctx, db, "session_message", "user,assistant")
			if err != nil {
				return nil, err
			}
		}
		rows, err := sessionRows(ctx, db, "session_v2", project, settings)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			// The v2 table wins a shared id: a migrated store keeps writing there.
			session := openCodeSession(row, project, dbPath, counts, "opencode-sqlite-v2")
			if strings.TrimSpace(session.Title) == "" || session.Title == untitledTitle {
				if title, _ := firstUserText(ctx, db, session.ID); title != "" {
					session.Title = title
				}
			}
			byID[session.ID] = session
		}
	}

	sessions := make([]agentsession.AgentSession, 0, len(byID))
	for _, session := range byID {
		sessions = append(sessions, session)
	}
	sortSessions(sessions)
	return sessions, nil
}

// WatchPaths is the store's directory: the database changes as the CLI writes.
func (o *OpenCode) WatchPaths(settings Settings) []string {
	return watchList(settings.root("~/.local/share/opencode"))
}

const untitledTitle = "(untitled)"

// sessionRows reads one schema's table scoped to the project. The recorded
// directory is either the project itself or a worktree below it, so the match is
// a prefix test rather than an exact one.
func sessionRows(ctx context.Context, db *agentsqlite.DB, table string, project Project, settings Settings) ([]map[string]any, error) {
	like := strings.TrimSuffix(canonicalPath(project.Path, settings.home()), "/") + "/%"
	query := "SELECT id, title, directory, time_updated FROM \"" + table +
		"\" WHERE directory = ? OR directory LIKE ? ORDER BY time_updated DESC"
	return db.Query(ctx, query, project.Path, like)
}

func openCodeSession(row map[string]any, project Project, dbPath string, counts map[string]int, format string) agentsession.AgentSession {
	id := agentsqlite.Text(row, "id")
	title := strings.TrimSpace(agentsqlite.Text(row, "title"))
	if title == "" {
		title = untitledTitle
	}
	directory := agentsqlite.Text(row, "directory")
	var count *int
	if n, ok := counts[id]; ok {
		count = countPointer(n)
	}
	return buildSession(
		agentsession.OpenCode,
		project,
		id,
		title,
		time.UnixMilli(agentsqlite.Int64(row, "time_updated")).UTC(),
		count,
		dbPath,
		map[string]string{
			"format":                     format,
			"cwd":                        directory,
			agentsession.StorageScopeKey: agentsession.SharedStorageScope,
		},
	)
}

// messageCounts counts one message table, optionally filtered to the event types
// that are real conversation turns.
func messageCounts(ctx context.Context, db *agentsqlite.DB, table, types string) (map[string]int, error) {
	query := "SELECT session_id, COUNT(*) AS n FROM \"" + table + "\""
	args := []any{}
	if types != "" {
		parts := strings.Split(types, ",")
		placeholders := make([]string, len(parts))
		for i, part := range parts {
			placeholders[i] = "?"
			args = append(args, part)
		}
		query += " WHERE type IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " GROUP BY session_id"
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		counts[agentsqlite.Text(row, "session_id")] = int(agentsqlite.Int64(row, "n"))
	}
	return counts, nil
}

// firstUserText is the v2 title fallback: the first user message's text, which is
// stored as JSON in session_message.data.
func firstUserText(ctx context.Context, db *agentsqlite.DB, sessionID string) (string, error) {
	rows, err := db.Query(ctx,
		`SELECT data FROM session_message WHERE session_id = ? AND type = 'user' ORDER BY seq LIMIT 1`,
		sessionID)
	if err != nil || len(rows) == 0 {
		return "", err
	}
	var payload struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(agentsqlite.Text(rows[0], "data")), &payload) != nil {
		return "", nil
	}
	return firstLine(payload.Text), nil
}

// legacySessions reads the pre-SQLite store: one metadata JSON per session under
// storage/session, with message files beside it.
func (o *OpenCode) legacySessions(ctx context.Context, root string, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	dir := filepath.Join(root, "storage", "session")
	if !isDir(dir) {
		return nil, nil
	}
	wanted := canonicalPath(project.Path, settings.home())
	var sessions []agentsession.AgentSession
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if err := contextErr(ctx); err != nil {
			return err
		}
		if entry.IsDir() || strings.ToLower(filepath.Ext(path)) != ".json" {
			return nil
		}
		session, ok := legacySession(root, path, wanted, project, settings)
		if ok {
			sessions = append(sessions, session)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortSessions(sessions)
	return sessions, nil
}

func legacySession(root, path, wanted string, project Project, settings Settings) (agentsession.AgentSession, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return agentsession.AgentSession{}, false
	}
	var record struct {
		ID        string `json:"id"`
		Title     string `json:"title"`
		Directory string `json:"directory"`
		Time      struct {
			Updated float64 `json:"updated"`
		} `json:"time"`
	}
	if json.Unmarshal(data, &record) != nil || record.ID == "" {
		return agentsession.AgentSession{}, false
	}
	directory := canonicalPath(record.Directory, settings.home())
	if directory != wanted && !strings.HasPrefix(directory, wanted+"/") {
		return agentsession.AgentSession{}, false
	}
	modified := time.Time{}
	if record.Time.Updated > 0 {
		modified = time.UnixMilli(int64(record.Time.Updated)).UTC()
	} else if info, err := os.Stat(path); err == nil {
		modified = info.ModTime()
	}
	title := strings.TrimSpace(record.Title)
	if title == "" {
		title = record.ID
	}
	return buildSession(
		agentsession.OpenCode,
		project,
		record.ID,
		title,
		modified,
		legacyMessageCount(root, record.ID),
		path,
		map[string]string{"format": "opencode-legacy", "cwd": record.Directory},
	), true
}

func legacyMessageCount(root, sessionID string) *int {
	entries, err := os.ReadDir(filepath.Join(root, "storage", "message", sessionID))
	if err != nil {
		return nil
	}
	return countPointer(len(entries))
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
