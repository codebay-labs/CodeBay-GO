// Package agentadapters indexes the session stores the agent CLIs keep on disk.
// A scan is read-only: a session names the agent's own file, never a copy.
package agentadapters

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/agentscan"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/launch"
)

// Adapter is one agent's session store.
type Adapter interface {
	Kind() agentsession.AgentKind
	// Scan lists the sessions started in project's directory, newest first.
	Scan(ctx context.Context, project Project, settings Settings) ([]agentsession.AgentSession, error)
	// WatchPaths are the directories whose changes can add or change sessions.
	WatchPaths(settings Settings) []string
}

// Project is the workspace a session belongs to. Adapters scan Path alone;
// Worktrees are expanded by the registry so every root keeps the project id.
type Project struct {
	ID        string
	Path      string
	Worktrees []string
}

// Settings is one agent's scan configuration. Which store an agent reads stays
// the adapter's own rule; this carries only what a user may override. Every
// field is optional, so the zero value scans the agents' default locations.
type Settings struct {
	// Home is the user's home directory; empty falls back to the process's own.
	Home string
	// DSHHome overrides $DSH_HOME, the DeepSeek Harness home.
	DSHHome string
	// Env is the environment the agents run with, for their own store overrides.
	Env map[string]string
	// SessionsRoot replaces the agent's default store root.
	SessionsRoot string
	// Enabled gates the registry. The zero value counts as enabled, so a caller
	// that only needs watch paths does not have to set it.
	Enabled *bool
	// Since skips transcripts last written earlier than it.
	Since *time.Time
}

// IsEnabled reports whether the registry may run this adapter.
func (s Settings) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// home resolves the user directory without ever inventing one.
func (s Settings) home() string {
	if s.Home != "" {
		return s.Home
	}
	if home := s.Env["HOME"]; home != "" {
		return home
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

// root is the override, or fallback expanded against home.
func (s Settings) root(fallback string) string {
	if s.SessionsRoot != "" {
		return expandHome(s.SessionsRoot, s.home())
	}
	return expandHome(fallback, s.home())
}

// machine is the host facts internal/launch needs, with an explicit empty
// environment so a scan never inherits this process's $TMPDIR.
func (s Settings) machine() launch.Machine {
	env := make(launch.Env, len(s.Env))
	for name, value := range s.Env {
		env[name] = value
	}
	return launch.Machine{Home: s.home(), Env: env}
}

func (s Settings) fresh(modified time.Time) bool {
	return s.Since == nil || !modified.Before(*s.Since)
}

// expandHome leaves a "~" path alone when there is no home to expand it
// against: a relative path would resolve against the process's own directory.
func expandHome(path, home string) string {
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

func canonicalPath(path, home string) string {
	return filepath.Clean(expandHome(path, home))
}

func contextErr(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// watchList dedupes the directories a watcher registers. A missing directory is
// kept: the store may be created by the next session, and the caller registers
// the nearest existing ancestor meanwhile.
func watchList(paths ...string) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, path := range paths {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		dirs = append(dirs, path)
	}
	return dirs
}

func containsProject(cwd, projectPath string) bool {
	return agentscan.ProjectPath{}.Contains(cwd, projectPath)
}

// normalizeProjectID keeps the UUID spelling agentsession decodes.
func normalizeProjectID(raw string) string {
	if canonical, ok := agentsession.CanonicalProjectID(raw); ok {
		return canonical
	}
	return raw
}

func buildSession(
	kind agentsession.AgentKind,
	project Project,
	id, title string,
	lastActive time.Time,
	count *int,
	path string,
	meta map[string]string,
) agentsession.AgentSession {
	var fileURL *agentsession.FileURL
	if path != "" {
		url := agentsession.FileURLForPath(path)
		fileURL = &url
	}
	return agentsession.AgentSession{
		ID:           id,
		Agent:        kind,
		ProjectID:    normalizeProjectID(project.ID),
		Title:        title,
		LastActiveAt: lastActive,
		MessageCount: count,
		FileURL:      fileURL,
		RawMeta:      meta,
	}
}

// countPointer keeps "no messages counted" distinct from a real zero.
func countPointer(count int) *int {
	if count <= 0 {
		return nil
	}
	return &count
}

// sortSessions is newest first, with the identity as a tie-break so two runs of
// the same scan answer in the same order.
func sortSessions(sessions []agentsession.AgentSession) {
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].LastActiveAt.Equal(sessions[j].LastActiveAt) {
			return sessions[i].StableIdentity() < sessions[j].StableIdentity()
		}
		return sessions[i].LastActiveAt.After(sessions[j].LastActiveAt)
	})
}

// firstLine is the one-line shape every title is drawn in.
func firstLine(text string) string {
	if before, _, ok := strings.Cut(text, "\n"); ok {
		text = before
	}
	return strings.TrimSpace(text)
}

// baseName is empty for a root or an empty path, which never names a project.
func baseName(path string) string {
	base := filepath.Base(path)
	if base == "." || base == string(filepath.Separator) || base == "" {
		return ""
	}
	return base
}

func decodeObject(line string) (map[string]any, bool) {
	var object map[string]any
	if err := json.Unmarshal([]byte(line), &object); err != nil || object == nil {
		return nil, false
	}
	return object, true
}

func stringValue(object map[string]any, key string) string {
	value, _ := object[key].(string)
	return value
}

func splitLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
