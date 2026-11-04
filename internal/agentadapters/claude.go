package agentadapters

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentscan"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
)

// claudeMaxLineBytes bounds one record so a corrupt file cannot exhaust memory.
const claudeMaxLineBytes = 16 * 1024 * 1024

// Claude indexes one directory per project under ~/.claude/projects.
type Claude struct{}

// NewClaude returns the Claude Code adapter.
func NewClaude() *Claude { return &Claude{} }

// Kind is the agent this adapter indexes.
func (*Claude) Kind() agentsession.AgentKind { return agentsession.ClaudeCode }

// Scan reads the project's encoded directory. When it holds nothing, directories
// ending in the same encoding are tried, because the scheme drifted across CLI
// versions and a project's history must not vanish with it.
func (c *Claude) Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	root := settings.root("~/.claude/projects")
	encoded := EncodeClaudeProjectPath(project.Path, settings.home())
	sessions, err := c.loadDirectory(ctx, filepath.Join(root, encoded), project, settings)
	if err != nil || len(sessions) > 0 {
		return sessions, err
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, nil
	}
	suffix := strings.TrimPrefix(encoded, "-")
	for _, entry := range entries {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		if !entry.IsDir() || !strings.HasSuffix(entry.Name(), suffix) {
			continue
		}
		found, err := c.loadDirectory(ctx, filepath.Join(root, entry.Name()), project, settings)
		if err != nil {
			return nil, err
		}
		if len(found) > 0 {
			return found, nil
		}
	}
	return nil, nil
}

// loadDirectory merges the index with the transcripts, which win on a shared id
// because they carry the real first message.
func (c *Claude) loadDirectory(ctx context.Context, dir string, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	if !isDir(dir) {
		return nil, nil
	}
	byID := map[string]agentsession.AgentSession{}
	for _, session := range c.indexSessions(dir, project, settings.home()) {
		byID[session.ID] = session
	}
	transcripts, err := c.transcriptSessions(ctx, dir, project, settings)
	if err != nil {
		return nil, err
	}
	for _, session := range transcripts {
		byID[session.ID] = session
	}
	sessions := make([]agentsession.AgentSession, 0, len(byID))
	for _, session := range byID {
		sessions = append(sessions, session)
	}
	sortSessions(sessions)
	return sessions, nil
}

// WatchPaths is the projects root: each new project appears there as a child.
func (c *Claude) WatchPaths(settings Settings) []string {
	return watchList(settings.root("~/.claude/projects"))
}

// EncodeClaudeProjectPath is Claude's directory name for a project: the
// standardized path with separators and dots flattened to "-".
func EncodeClaudeProjectPath(path, home string) string {
	cleaned := filepath.ToSlash(canonicalPath(path, home))
	// A drive letter's colon cannot appear in a directory name, so it flattens
	// too; the decision reads the path, not the host, so a path encodes the same
	// wherever it is judged.
	drive := len(cleaned) >= 2 && cleaned[1] == ':' && isASCIILetter(cleaned[0])
	var name strings.Builder
	for index, r := range cleaned {
		switch {
		case r == '/' || r == '.':
			name.WriteByte('-')
		case r == ':' && drive && index == 1:
			name.WriteByte('-')
		default:
			name.WriteRune(r)
		}
	}
	return name.String()
}

func isASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

type claudeIndex struct {
	Entries []claudeIndexEntry `json:"entries"`
}

type claudeIndexEntry struct {
	SessionID    string          `json:"sessionId"`
	FullPath     string          `json:"fullPath"`
	FirstPrompt  string          `json:"firstPrompt"`
	ProjectPath  string          `json:"projectPath"`
	Modified     string          `json:"modified"`
	FileMtime    json.RawMessage `json:"fileMtime"`
	MessageCount *int            `json:"messageCount"`
}

func (c *Claude) indexSessions(dir string, project Project, home string) []agentsession.AgentSession {
	data, err := os.ReadFile(filepath.Join(dir, "sessions-index.json"))
	if err != nil {
		return nil
	}
	var index claudeIndex
	if json.Unmarshal(data, &index) != nil {
		return nil
	}
	standard := canonicalPath(project.Path, home)
	sessions := make([]agentsession.AgentSession, 0, len(index.Entries))
	for _, entry := range index.Entries {
		if entry.SessionID == "" {
			continue
		}
		if entry.ProjectPath != "" && canonicalPath(entry.ProjectPath, home) != standard {
			continue
		}
		path := entry.FullPath
		if path == "" {
			path = filepath.Join(dir, entry.SessionID+".jsonl")
		}
		lastActive := time.Time{}
		switch when, ok := agentscan.ParseTimestamp(entry.Modified); {
		case ok:
			lastActive = when
		default:
			if when, ok := unixJSONTime(entry.FileMtime); ok {
				lastActive = when
			}
		}
		// An index entry for a pruned transcript still lists; its file mtime is
		// then the only clock there is.
		if lastActive.IsZero() {
			if info, err := os.Stat(path); err == nil {
				lastActive = info.ModTime()
			}
		}
		sessions = append(sessions, buildSession(
			agentsession.ClaudeCode,
			project,
			entry.SessionID,
			claudeTitle(entry.FirstPrompt, entry.ProjectPath, entry.SessionID),
			lastActive,
			entry.MessageCount,
			path,
			map[string]string{"format": "claude-index", "cwd": entry.ProjectPath},
		))
	}
	return sessions
}

func (c *Claude) transcriptSessions(ctx context.Context, dir string, project Project, settings Settings) ([]agentsession.AgentSession, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var sessions []agentsession.AgentSession
	for _, entry := range entries {
		if err := contextErr(ctx); err != nil {
			return nil, err
		}
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !settings.fresh(info.ModTime()) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if session, ok := parseClaudeTranscript(path, project, info.ModTime()); ok {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

func parseClaudeTranscript(path string, project Project, modified time.Time) (agentsession.AgentSession, bool) {
	file, err := os.Open(path)
	if err != nil {
		return agentsession.AgentSession{}, false
	}
	defer file.Close()

	var sessionID, cwd, firstUser string
	var lastTimestamp time.Time
	messageCount := 0

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), claudeMaxLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.Contains(line, "message") {
			continue
		}
		object, ok := decodeObject(line)
		if !ok {
			continue
		}
		if value := stringValue(object, "sessionId"); value != "" {
			sessionID = value
		}
		if when, ok := agentscan.ParseTimestamp(stringValue(object, "timestamp")); ok && when.After(lastTimestamp) {
			lastTimestamp = when
		}
		if cwd == "" {
			cwd = stringValue(object, "cwd")
		}
		if firstUser == "" && stringValue(object, "type") == "user" {
			firstUser = claudeUserText(object)
		}
		messageCount++
	}

	base := filepath.Base(path)
	lastActive := modified
	if !lastTimestamp.IsZero() {
		lastActive = lastTimestamp
	}
	return buildSession(
		agentsession.ClaudeCode,
		project,
		firstNonEmpty(sessionID, base),
		claudeTitle(firstUser, cwd, base),
		lastActive,
		countPointer(messageCount),
		path,
		map[string]string{"format": "jsonl", "cwd": cwd},
	), true
}

// claudeUserText is a user turn's text: a plain string, or the first block's.
func claudeUserText(object map[string]any) string {
	message, _ := object["message"].(map[string]any)
	if message == nil {
		return ""
	}
	switch content := message["content"].(type) {
	case string:
		return content
	case []any:
		if len(content) > 0 {
			if block, ok := content[0].(map[string]any); ok {
				return stringValue(block, "text")
			}
		}
	}
	return ""
}

// claudeTitle prefers the first message, then the cwd's own name, then the file.
func claudeTitle(firstMessage, cwd, filename string) string {
	return firstNonEmpty(firstLine(firstMessage), baseName(cwd), filename)
}

// unixJSONTime reads a number written as a JSON number or a quoted one.
func unixJSONTime(raw json.RawMessage) (time.Time, bool) {
	if len(raw) == 0 {
		return time.Time{}, false
	}
	value, err := strconv.ParseFloat(strings.Trim(string(raw), `"`), 64)
	if err != nil {
		return time.Time{}, false
	}
	return agentscan.UnixTimestamp(value), true
}
