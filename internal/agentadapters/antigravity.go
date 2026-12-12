package agentadapters

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
)

// Antigravity reads ~/.gemini/antigravity-cli/conversation_summaries.db, the
// shared SQLite summary index maintained by the Antigravity CLI (agy).
type Antigravity struct{}

// NewAntigravity returns the SQLite-backed Antigravity CLI adapter.
func NewAntigravity() *Antigravity { return &Antigravity{} }

// Kind is the agent this adapter indexes.
func (*Antigravity) Kind() agentsession.AgentKind { return agentsession.Antigravity }

// Scan reads conversation_summaries.db and returns top-level conversations
// whose workspace_uris match project.Path (or a worktree/subdirectory below it).
func (a *Antigravity) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	root := settings.root("~/.gemini/antigravity-cli")
	dbPath := filepath.Join(root, "conversation_summaries.db")
	if strings.HasSuffix(strings.ToLower(root), ".db") {
		dbPath = root
	}
	if !fileExists(dbPath) {
		return nil, nil
	}
	db, err := agentsqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	hasTable, err := db.TableExists(ctx, "conversation_summaries")
	if err != nil || !hasTable {
		return nil, err
	}

	const query = `SELECT conversation_id, title, preview, step_count,
		last_modified_time, last_user_input_time, workspace_uris
		FROM conversation_summaries
		WHERE step_count > 0
		  AND (parent_conversation_id = '' OR parent_conversation_id IS NULL)
		  AND nesting_depth = 0
		ORDER BY last_modified_time DESC`
	rows, err := db.Query(ctx, query)
	if err != nil {
		return nil, err
	}

	home := settings.home()
	target := canonicalPath(project.Path, home)
	prefix := strings.TrimSuffix(target, "/") + "/"

	sessions := make([]agentsession.AgentSession, 0, len(rows))
	for _, row := range rows {
		id := strings.TrimSpace(agentsqlite.Text(row, "conversation_id"))
		if id == "" {
			continue
		}
		matchedCWD, ok := matchAntigravityWorkspace(agentsqlite.Text(row, "workspace_uris"), target, prefix, home)
		if !ok {
			continue
		}
		modified := parseAntigravityTime(row["last_modified_time"])
		if modified.IsZero() {
			modified = parseAntigravityTime(row["last_user_input_time"])
		}
		if modified.IsZero() || !settings.fresh(modified) {
			continue
		}
		title := antigravityTitle(agentsqlite.Text(row, "title"), agentsqlite.Text(row, "preview"))
		steps := int(agentsqlite.Int64(row, "step_count"))
		sessions = append(sessions, buildSession(
			agentsession.Antigravity,
			project,
			id,
			title,
			modified.UTC(),
			countPointer(steps),
			dbPath,
			map[string]string{
				"format":                     "antigravity-sqlite",
				"cwd":                        matchedCWD,
				agentsession.StorageScopeKey: agentsession.SharedStorageScope,
			},
		))
	}
	sortSessions(sessions)
	return sessions, nil
}

// WatchPaths watches the Antigravity CLI home and conversations directory so
// newly created or updated sessions trigger an index refresh.
func (a *Antigravity) WatchPaths(settings Settings) []string {
	root := settings.root("~/.gemini/antigravity-cli")
	if strings.HasSuffix(strings.ToLower(root), ".db") {
		root = filepath.Dir(root)
	}
	return watchList(root, filepath.Join(root, "conversations"))
}

func matchAntigravityWorkspace(rawURIs, target, prefix, home string) (string, bool) {
	rawURIs = strings.TrimSpace(rawURIs)
	if rawURIs == "" {
		return "", false
	}
	var uris []string
	if err := json.Unmarshal([]byte(rawURIs), &uris); err != nil {
		return "", false
	}
	for _, raw := range uris {
		p := antigravityURIPath(raw)
		if p == "" {
			continue
		}
		cand := canonicalPath(p, home)
		if cand == target || strings.HasPrefix(cand, prefix) {
			return cand, true
		}
	}
	return "", false
}

func antigravityURIPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "file://") {
		if u, err := url.Parse(raw); err == nil && u.Path != "" {
			return u.Path
		}
		return strings.TrimPrefix(raw, "file://")
	}
	return raw
}

func antigravityTitle(title, preview string) string {
	if t := strings.TrimSpace(title); t != "" {
		return t
	}
	for _, line := range strings.Split(preview, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return untitledTitle
}

var antigravityTimeLayouts = []string{
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02 15:04:05Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	time.RFC3339Nano,
	time.RFC3339,
}

func parseAntigravityTime(raw any) time.Time {
	switch v := raw.(type) {
	case time.Time:
		if v.Year() <= 1 {
			return time.Time{}
		}
		return v
	case string:
		s := strings.TrimSpace(v)
		if s == "" || strings.HasPrefix(s, "0001-01-01") {
			return time.Time{}
		}
		for _, layout := range antigravityTimeLayouts {
			if parsed, err := time.Parse(layout, s); err == nil {
				if parsed.Year() <= 1 {
					return time.Time{}
				}
				return parsed
			}
		}
	case []byte:
		return parseAntigravityTime(string(v))
	}
	return time.Time{}
}
