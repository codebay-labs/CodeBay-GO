// Package skillsapi discovers the skills an agent can actually invoke on this
// machine.
//
// This is the capability that matters for a model-driven member: it does not
// call binaries, it calls skills. Whether `go` is on PATH answers a question
// nobody asks — an agent missing it will install it. Whether `redash-prod` is
// available decides whether the member can do the work it claims.
package skillsapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Skill is one invocable capability found on disk. Description is the skill's
// own "use when…" line, which is what another member needs in order to know when
// to hand work here — a name alone does not say that.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	// Scope is "user" for the agent's own skills and "project" for the ones the
	// checkout carries, because the latter travel with the work.
	Scope string `json:"scope"`
}

// Params is the body of skills.list.
type Params struct {
	Agent   string `json:"agent"`
	WorkDir string `json:"work_dir,omitempty"`
	Home    string `json:"home,omitempty"`
}

// Result is what one machine reported. Dirs lists where it looked, so "no
// skills" can be told apart from "this agent has no skill convention".
type Result struct {
	Skills []Skill  `json:"skills"`
	Dirs   []string `json:"dirs"`
}

// userDirs is each agent's own skill directory, relative to home. A folder that
// does not exist yet is still the right place to look — several agents create it
// only when the first skill is added, so "absent on this machine" must not be
// read as "no convention".
var userDirs = map[string]string{
	"claudeCode":  ".claude/skills",
	"codex":       ".codex/skills",
	"openCode":    ".config/opencode/skills",
	"deepSeek":    ".dsh/skills",
	"antigravity": ".gemini/antigravity-cli/skills",
	"omp":         ".omp/agent/skills",
}

// projectDirs are the skill folders a checkout carries, tried for every agent.
var projectDirs = []string{".claude/skills", ".agents/skills"}

// Service answers skills.list.
type Service struct{}

func New() *Service { return &Service{} }

// List walks the agent's skill folders and reads each skill's own frontmatter.
func (s *Service) List(_ context.Context, raw json.RawMessage) (any, error) {
	var p Params
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
		}
	}
	home := strings.TrimSpace(p.Home)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	// The checkout's folders come first so its skill of the same name wins, as
	// the agents themselves resolve it.
	var dirs []string
	if dir := strings.TrimSpace(p.WorkDir); dir != "" {
		for _, rel := range projectDirs {
			dirs = append(dirs, filepath.Join(dir, rel))
		}
	}
	if rel, ok := userDirs[strings.TrimSpace(p.Agent)]; ok && home != "" {
		dirs = append(dirs, filepath.Join(home, rel))
	}
	out := Result{Dirs: dirs}
	seen := map[string]bool{}
	for _, dir := range dirs {
		scope := "user"
		if strings.TrimSpace(p.WorkDir) != "" && strings.HasPrefix(dir, p.WorkDir) {
			scope = "project"
		}
		for _, sk := range readDir(dir, scope) {
			// A project skill overrides the user's of the same name, as the
			// agents themselves resolve it.
			if seen[sk.Name] {
				continue
			}
			seen[sk.Name] = true
			out.Skills = append(out.Skills, sk)
		}
	}
	sort.Slice(out.Skills, func(i, j int) bool { return out.Skills[i].Name < out.Skills[j].Name })
	return out, nil
}

// readDir reads one skills folder. A missing folder is not an error: most
// machines have some agents and not others.
func readDir(dir, scope string) []Skill {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Skill
	for _, e := range entries {
		// Skills are often symlinked in from a shared folder — over half of one
		// real machine's Claude skills are. DirEntry.IsDir does not follow a
		// link, so it would silently drop them.
		info, err := os.Stat(filepath.Join(dir, e.Name()))
		if err != nil || !info.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name(), "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		name, desc := frontmatter(data)
		if name == "" {
			name = e.Name()
		}
		out = append(out, Skill{Name: name, Description: desc, Path: path, Scope: scope})
	}
	return out
}

// frontmatter reads name and description out of a SKILL.md's YAML header. Only
// these two keys are read, and only as single-line values: a full YAML parser
// would be a dependency for two strings.
func frontmatter(data []byte) (name, description string) {
	text := string(data)
	if !strings.HasPrefix(strings.TrimSpace(text), "---") {
		return "", ""
	}
	rest := strings.TrimSpace(text)[3:]
	end := strings.Index(rest, "\n---")
	if end >= 0 {
		rest = rest[:end]
	}
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "name:"):
			name = unquote(strings.TrimSpace(strings.TrimPrefix(line, "name:")))
		case strings.HasPrefix(line, "description:"):
			description = unquote(strings.TrimSpace(strings.TrimPrefix(line, "description:")))
		}
	}
	return name, description
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}
