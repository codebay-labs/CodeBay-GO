// Package skillsapi discovers the skills an agent can actually invoke on this
// machine.
//
// This is the capability that matters for a model-driven member: it does not
// call binaries, it calls skills. Whether `go` is on PATH answers a question
// nobody asks — an agent missing it will install it. Whether `redash-prod` is
// available decides whether the member can do the work it claims.
package skillsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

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
	agent := strings.TrimSpace(p.Agent)
	var out Result
	seen := map[string]bool{}
	for _, root := range skillRoots(agent, home, strings.TrimSpace(p.WorkDir)) {
		out.Dirs = append(out.Dirs, root.path)
		for _, sk := range readDir(root, agent) {
			key := strings.ToLower(sk.Name)
			if !seen[key] {
				seen[key] = true
				out.Skills = append(out.Skills, sk)
			}
		}
	}
	sort.Slice(out.Skills, func(i, j int) bool { return out.Skills[i].Name < out.Skills[j].Name })
	return out, nil
}

// Follow linked bundles, but do not descend into their supporting files.
func readDir(root skillRoot, agent string) []Skill {
	var out []Skill
	var scan func(string, int)
	scan = func(dir string, depth int) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
				continue
			}
			path := filepath.Join(dir, e.Name())
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			name := e.Name()
			if info.IsDir() {
				file := filepath.Join(path, "SKILL.md")
				info, err = os.Stat(file)
				if err != nil {
					if os.IsNotExist(err) && (agent == "openCode" || agent == "codex") && depth < 6 && e.IsDir() {
						scan(path, depth+1)
					}
					continue
				}
				path = file
			} else if depth == 0 && (agent == "deepSeek" || agent == "openCode") && strings.HasSuffix(name, ".md") {
				name = strings.TrimSuffix(name, ".md")
			} else {
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			meta, valid := frontmatter(data)
			if agent == "deepSeek" && (!valid || !dshName.MatchString(meta.Name) || meta.Description == "" || meta.ManualOnly) {
				continue
			}
			if meta.Name != "" {
				name = meta.Name
			}
			out = append(out, Skill{Name: name, Description: meta.Description, Path: path, Scope: root.scope})
		}
	}
	scan(root.path, 0)
	return out
}

var dshName = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

type skillHeader struct {
	Name, Description string
	ManualOnly        bool `yaml:"disable-model-invocation"`
}

func frontmatter(data []byte) (skillHeader, bool) {
	var header skillHeader
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	first, rest, ok := bytes.Cut(data, []byte("\n"))
	if !ok || string(bytes.TrimSpace(first)) != "---" {
		return header, false
	}
	for tail := rest; len(tail) > 0; {
		line, next, _ := bytes.Cut(tail, []byte("\n"))
		if string(bytes.TrimRight(line, "\r ")) == "---" {
			if yaml.Unmarshal(rest[:len(rest)-len(tail)], &header) != nil {
				return skillHeader{}, false
			}
			header.Name = strings.TrimSpace(header.Name)
			header.Description = strings.TrimSpace(header.Description)
			return header, true
		}
		tail = next
	}
	return header, false
}
