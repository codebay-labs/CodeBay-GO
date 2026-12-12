package agentadapters

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// DeepSeek indexes $DSH_HOME/sessions/<slug>/<id>/session*.jsonl.zstd. The log
// is compressed and never read: mtime is the activity clock and the title comes
// from the derived projcache.
type DeepSeek struct{}

// NewDeepSeek returns the DeepSeek Harness adapter.
func NewDeepSeek() *DeepSeek { return &DeepSeek{} }

// Kind is the agent this adapter indexes.
func (*DeepSeek) Kind() agentsession.AgentKind { return agentsession.DeepSeek }

// Scan matches the project's slug by fingerprint, since a dash in the slug may
// have been a separator, a dot or a dash in the path.
func (d *DeepSeek) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	sessionsRoot := deepSeekSessionsRoot(settings)
	entries, err := os.ReadDir(sessionsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	fingerprint := deepSeekFingerprint(project.Path)
	if fingerprint == "" {
		return nil, nil
	}
	projcache := filepath.Join(deepSeekHome(settings), "storages", "session_projcache", "sessions")

	var sessions []agentsession.AgentSession
	for _, entry := range entries {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		if !entry.IsDir() || deepSeekFingerprint(entry.Name()) != fingerprint {
			continue
		}
		slugDir := filepath.Join(sessionsRoot, entry.Name())
		ids, err := os.ReadDir(slugDir)
		if err != nil {
			continue
		}
		for _, id := range ids {
			if !id.IsDir() {
				continue
			}
			dir := filepath.Join(slugDir, id.Name())
			log, modified, ok := deepSeekLog(dir)
			if !ok || !settings.fresh(modified) {
				continue
			}
			sessions = append(sessions, deepSeekSession(id.Name(), log, modified, project, projcache))
		}
	}
	sortSessions(sessions)
	return sessions, nil
}

// WatchPaths is the sessions root plus the projcache that carries titles.
func (d *DeepSeek) WatchPaths(settings Settings) []string {
	home := deepSeekHome(settings)
	return watchList(
		deepSeekSessionsRoot(settings),
		filepath.Join(home, "storages", "session_projcache"),
	)
}

// deepSeekSessionsRoot is the override, else $DSH_HOME/sessions.
func deepSeekSessionsRoot(settings Settings) string {
	if settings.SessionsRoot != "" {
		return canonicalPath(settings.SessionsRoot, settings.home())
	}
	return filepath.Join(deepSeekHome(settings), "sessions")
}

// deepSeekHome is where dsh keeps everything but the sessions themselves.
func deepSeekHome(settings Settings) string {
	if settings.DSHHome != "" {
		return canonicalPath(settings.DSHHome, settings.home())
	}
	if env := settings.Env["DSH_HOME"]; env != "" {
		return canonicalPath(env, settings.home())
	}
	return canonicalPath("~/.dsh", settings.home())
}

// deepSeekLog is the newest session log in the directory, with its mtime.
func deepSeekLog(dir string) (string, time.Time, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", time.Time{}, false
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "session") || !strings.HasSuffix(name, ".jsonl.zstd") {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "", time.Time{}, false
	}
	sort.Strings(names)
	path := filepath.Join(dir, names[len(names)-1])
	info, err := os.Stat(path)
	if err != nil {
		return "", time.Time{}, false
	}
	return path, info.ModTime(), true
}

type deepSeekCacheRecord struct {
	Record struct {
		Identity struct {
			CreatedAt float64 `json:"createdAt"`
		} `json:"identity"`
		Rows struct {
			Title struct {
				Val string `json:"val"`
			} `json:"title"`
			SessionStats struct {
				Val struct {
					Turns *int `json:"turns"`
				} `json:"val"`
			} `json:"sessionStats"`
		} `json:"rows"`
	} `json:"record"`
}

func deepSeekSession(id, log string, modified time.Time, project Project, projcache string) agentsession.AgentSession {
	session := buildSession(
		agentsession.DeepSeek,
		project,
		id,
		id,
		modified,
		nil,
		log,
		map[string]string{"format": "dsh-session-directory"},
	)
	// The cache is derived and may lag or be pruned, so every field is optional.
	data, err := os.ReadFile(filepath.Join(projcache, id+".json"))
	if err != nil {
		return session
	}
	var record deepSeekCacheRecord
	if json.Unmarshal(data, &record) != nil {
		return session
	}
	if title := strings.TrimSpace(record.Record.Rows.Title.Val); title != "" {
		session.Title = title
	}
	if turns := record.Record.Rows.SessionStats.Val.Turns; turns != nil {
		session.MessageCount = countPointer(*turns)
	}
	if created := record.Record.Identity.CreatedAt; created > 0 {
		// Epoch seconds, the shape the client writes this field in.
		session.RawMeta["createdAt"] = strconv.FormatFloat(created/1000, 'f', -1, 64)
	}
	return session
}

// deepSeekFingerprint ignores the dash ambiguity: alphanumerics only, lowercased.
func deepSeekFingerprint(value string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(value) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
