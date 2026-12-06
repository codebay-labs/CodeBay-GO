package agentadapters

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentscan"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/agentsqlite"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

const (
	// sessionProbeBytes covers the header every per-cwd transcript writes first.
	sessionProbeBytes = 64 * 1024
	// sessionProbeWindows bounds how far past an unusable record the probe reads.
	sessionProbeWindows = 3
	// sessionProbeSkipBytes is the longest record a probe steps over.
	sessionProbeSkipBytes = 1024 * 1024
)

// OMP indexes <root>/<cwd-slug>/<timestamp>_<uuid>.jsonl, the slug being
// internal/launch's own rule so a launch and a scan cannot disagree.
type OMP struct{}

// NewOMP returns the OMP adapter.
func NewOMP() *OMP { return &OMP{} }

// Kind is the agent this adapter indexes.
func (*OMP) Kind() agentsession.AgentKind { return agentsession.OMP }

// Scan lists transcripts two levels down: a store root, or a root that already
// is one project's directory.
func (o *OMP) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	root := settings.root(ompDefaultRoot(settings))
	titles := ompDBTitles(ctx, root)
	probe := func(path string) (sessionHeader, bool) { return ompSessionHeader(path, titles) }
	return scanPerCWDStore(ctx, root, project, settings, agentsession.OMP, probe)
}

// WatchPaths is the store root, whose slugs change as projects come and go.
func (o *OMP) WatchPaths(settings Settings) []string {
	return watchList(settings.root(ompDefaultRoot(settings)))
}

// ompDefaultRoot is OMP's own variable, then ~/.omp/agent/sessions.
func ompDefaultRoot(settings Settings) string {
	if dir := settings.Env["OMP_SESSION_DIR"]; dir != "" {
		return dir
	}
	if agentDir := settings.Env["PI_CODING_AGENT_DIR"]; agentDir != "" {
		return filepath.Join(agentDir, "sessions")
	}
	return "~/.omp/agent/sessions"
}

// sessionHeader is the routing metadata an OMP or pi transcript carries.
type sessionHeader struct {
	id    string
	cwd   string
	title string
}

func ompSessionHeader(path string, titles map[string]string) (sessionHeader, bool) {
	var firstUser string
	header, ok := probeSessionTranscript(path, func(header *sessionHeader, object map[string]any) {
		switch stringValue(object, "type") {
		case "title":
			// OMP rewrites its title record in place, so the last one read wins.
			if title := stringValue(object, "title"); title != "" {
				header.title = title
			}
		case "message":
			if firstUser == "" {
				firstUser = piUserText(object)
			}
		}
	})
	if ok && header.title == "" {
		// OMP 19.4+ leaves the transcript title empty and keeps the generated
		// title in history.db; the first user turn stands in when even that is
		// missing, so a session is never named by its raw timestamp stem.
		header.title = firstNonEmpty(titles[header.id], firstUser)
	}
	return header, ok
}

// ompDBTitles reads OMP 19.4+'s session_titles from history.db beside the store.
// Older OMP wrote the title into the transcript itself; when the DB is absent or
// unreadable the transcript and first-user fallbacks still name the session.
func ompDBTitles(ctx context.Context, root string) map[string]string {
	db, err := agentsqlite.OpenReadOnly(ctx, filepath.Join(filepath.Dir(root), "history.db"))
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(ctx, "SELECT session_id, title FROM session_titles")
	if err != nil {
		return nil
	}
	titles := make(map[string]string, len(rows))
	for _, row := range rows {
		id, title := agentsqlite.Text(row, "session_id"), agentsqlite.Text(row, "title")
		if id != "" && title != "" {
			titles[id] = title
		}
	}
	return titles
}

// piSessionHeader reads pi's header, its own session_info name, and its first
// user turn, which stand in when the session has no name.
func piSessionHeader(path string) (sessionHeader, bool) {
	var firstUser string
	header, ok := probeSessionTranscript(path, func(header *sessionHeader, object map[string]any) {
		switch stringValue(object, "type") {
		case "session_info":
			// An empty name clears the previous one, as pi's own picker does.
			header.title = stringValue(object, "name")
		case "message":
			if firstUser == "" {
				firstUser = piUserText(object)
			}
		}
	})
	if ok && header.title == "" {
		header.title = firstUser
	}
	return header, ok
}

// probeSessionTranscript reads the session record and lets later records amend
// it. A window cut inside a record gives that record up and reads on, because
// pi's system prompt is one ~75 KB line and the first user turn can sit behind
// it.
func probeSessionTranscript(
	path string,
	amend func(*sessionHeader, map[string]any),
) (sessionHeader, bool) {
	file, err := os.Open(path)
	if err != nil {
		return sessionHeader{}, false
	}
	defer file.Close()

	var header *sessionHeader
	var offset int64
	for window := 0; window < sessionProbeWindows; window++ {
		head, ok := agentscan.ReadWindow(file, offset, sessionProbeBytes)
		if !ok {
			break
		}
		for _, line := range splitLines(head.Text) {
			object, ok := decodeObject(line)
			if !ok {
				continue
			}
			if header == nil {
				if sessionHeaderOf(object) != nil {
					header = sessionHeaderOf(object)
				}
				continue
			}
			amend(header, object)
		}
		if !head.Cut {
			break
		}
		next, ok := agentscan.EndOfLine(file, head.End, sessionProbeSkipBytes)
		if !ok {
			break
		}
		offset = next
	}
	if header == nil {
		return sessionHeader{}, false
	}
	return *header, true
}

// sessionHeaderOf is the header record every per-cwd transcript starts with.
func sessionHeaderOf(object map[string]any) *sessionHeader {
	if stringValue(object, "type") != "session" {
		return nil
	}
	return &sessionHeader{
		id:    stringValue(object, "id"),
		cwd:   stringValue(object, "cwd"),
		title: stringValue(object, "title"),
	}
}

// piUserText is a user turn's text: a plain string or the typed text blocks.
func piUserText(object map[string]any) string {
	message, _ := object["message"].(map[string]any)
	if message == nil || stringValue(message, "role") != "user" {
		return ""
	}
	if content, ok := message["content"].(string); ok {
		return content
	}
	blocks, _ := message["content"].([]any)
	var texts []string
	for _, raw := range blocks {
		block, ok := raw.(map[string]any)
		if !ok || stringValue(block, "type") != "text" {
			continue
		}
		if text := stringValue(block, "text"); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, " ")
}

// scanPerCWDStore is the shared OMP/pi walk: routing uses the header's cwd,
// because the slug is lossy and the directory name proves nothing.
func scanPerCWDStore(
	ctx context.Context,
	root string,
	project Project,
	settings Settings,
	kind agentsession.AgentKind,
	probe func(string) (sessionHeader, bool),
) ([]agentsession.AgentSession, error) {
	if !isDir(root) {
		return nil, nil
	}
	var sessions []agentsession.AgentSession
	for _, path := range sessionFiles(root) {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil || !settings.fresh(info.ModTime()) {
			continue
		}
		header, ok := probe(path)
		if !ok || !containsProject(header.cwd, project.Path) {
			continue
		}
		sessions = append(sessions, sessionFromHeader(path, header, project, settings, kind, root, info.ModTime()))
	}
	sortSessions(sessions)
	return sessions, nil
}

// sessionFiles lists the transcripts of a store root and of one slug below it.
func sessionFiles(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var files []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if !entry.IsDir() {
			if isSessionFile(path) {
				files = append(files, path)
			}
			continue
		}
		children, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		for _, child := range children {
			if child.IsDir() || strings.HasPrefix(child.Name(), ".") {
				continue
			}
			// Subagent runs sit one level deeper and are not resumable.
			if candidate := filepath.Join(path, child.Name()); isSessionFile(candidate) {
				files = append(files, candidate)
			}
		}
	}
	return files
}

// isSessionFile is <timestamp>_<uuid>.jsonl; the UUID is also a resume key.
func isSessionFile(path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".jsonl") {
		return false
	}
	_, ok := agentscan.UUIDFromFileName(path)
	return ok
}

func sessionFromHeader(
	path string,
	header sessionHeader,
	project Project,
	settings Settings,
	kind agentsession.AgentKind,
	root string,
	modified time.Time,
) agentsession.AgentSession {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	uuid, _ := agentscan.UUIDFromFileName(path)
	// The client names these the same way, so one transcript carries one set of
	// values whichever side scanned it.
	format, scanner := "omp-jsonl", "omp"
	if kind == agentsession.Pi {
		format, scanner = "pi-jsonl", "pi"
	}
	meta := map[string]string{
		"format":  format,
		"scanner": scanner,
		"cwd":     header.cwd,
	}
	// Both CLIs resume by transcript path, and the path names one session
	// whatever store the slug put it in.
	meta["sessionPath"] = path
	if directory := launch.SessionDirectory(launchKind(kind), root, project.Path, settings.machine()); directory != "" {
		meta["resumeDirectory"] = directory
	}
	return buildSession(
		kind,
		project,
		firstNonEmpty(header.id, uuid, stem),
		firstNonEmpty(firstLine(header.title), stem),
		modified,
		nil,
		path,
		meta,
	)
}

func launchKind(kind agentsession.AgentKind) launch.Kind {
	if kind == agentsession.Pi {
		return launch.Pi
	}
	return launch.OMP
}
