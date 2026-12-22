package skillsapi

import (
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type skillRoot struct{ path, scope string }

// Return nearest directories first. Without a repository boundary only the
// working directory is a project, except for providers scanning all parents.
func projectAncestors(dir string, all, jj bool) []string {
	if dir == "" {
		return nil
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil
	}
	var dirs []string
	for {
		dirs = append(dirs, dir)
		if !all {
			if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
				return dirs
			}
			if jj {
				if _, err := os.Stat(filepath.Join(dir, ".jj")); err == nil {
					return dirs
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if all {
		return dirs
	}
	return dirs[:1]
}

// Sources are ordered by precedence. Channel recommendations identify a
// skill by name even when an agent can display several variants.
func skillRoots(agent, home, work string) []skillRoot {
	dirs := projectAncestors(work, agent == "openCode", agent == "antigravity")
	var roots []skillRoot
	seen := map[string]bool{}
	add := func(scope, path string) {
		if path == "" {
			return
		}
		path = filepath.Clean(path)
		if !seen[path] {
			roots = append(roots, skillRoot{path, scope})
			seen[path] = true
		}
	}
	project := func(rel string) {
		for _, dir := range dirs {
			if dir != home {
				add("project", filepath.Join(dir, rel))
			}
		}
	}
	user := func(rel string) {
		if home != "" {
			add("user", filepath.Join(home, rel))
		}
	}
	base := func(key, rel string) string {
		if env := strings.TrimSpace(os.Getenv(key)); env != "" {
			return env
		}
		return filepath.Join(home, rel)
	}
	switch agent {
	case "deepSeek":
		dsh := base("DSH_HOME", ".dsh")
		cfg := dshSkillConfig{Defaults: true, Bundled: os.Getenv("DSH_BUNDLED_SKILL_DIR")}
		cfg.load(filepath.Join(dsh, "cordis.patch.yml"))
		cfg.load(filepath.Join(dsh, "profiles", "acp", "cordis.patch.yml"))
		if cfg.Defaults && len(dirs) > 0 {
			root := dirs[len(dirs)-1]
			add("project", filepath.Join(root, ".dsh/skills"))
			add("project", filepath.Join(root, ".agents/skills"))
		}
		for _, path := range cfg.Custom {
			if strings.HasPrefix(path, "~/") {
				path = filepath.Join(home, path[2:])
			}
			if !filepath.IsAbs(path) {
				if work == "" {
					continue
				}
				path = filepath.Join(work, path)
			}
			add("user", path)
		}
		if cfg.Defaults {
			add("user", filepath.Join(dsh, "skills"))
			add("user", filepath.Join(base("DSH_AGENTS_HOME", ".agents"), "skills"))
		}
		if filepath.IsAbs(cfg.Bundled) {
			add("user", cfg.Bundled)
		}
	case "codex":
		project(".agents/skills")
		user(".agents/skills")
		codex := base("CODEX_HOME", ".codex")
		add("user", filepath.Join(codex, "skills"))
		add("user", filepath.Join(codex, "skills/.system"))
		if filepath.IsAbs("/etc/codex/skills") && home == os.Getenv("HOME") {
			add("user", "/etc/codex/skills")
		}
	case "claudeCode":
		project(".claude/skills")
		add("user", filepath.Join(base("CLAUDE_CONFIG_DIR", ".claude"), "skills"))
	case "openCode":
		project(".opencode/skills")
		add("user", filepath.Join(base("XDG_CONFIG_HOME", ".config"), "opencode/skills"))
		project(".agents/skills")
		user(".agents/skills")
		project(".claude/skills")
		user(".claude/skills")
	case "antigravity":
		project(".agents/skills")
		project(".agent/skills")
		user(".gemini/config/skills")
		user(".gemini/antigravity-cli/skills")
		user(".agents/skills")
	case "omp":
		project(".omp/skills")
		omp := base("PI_CODING_AGENT_DIR", ".omp/agent")
		add("user", filepath.Join(omp, "skills"))
		project(".claude/skills")
		for _, rel := range []string{".agents/skills", ".agent/skills"} {
			project(rel)
			user(rel)
		}
		project(".codex/skills")
		project(".opencode/skills")
		add("user", filepath.Join(omp, "managed-skills"))
	}
	return roots
}

type dshSkillConfig struct {
	Defaults bool     `yaml:"includeDefaultRoots"`
	Custom   []string `yaml:"customSkillDirs"`
	Bundled  string   `yaml:"bundledSkillDir"`
}

// Read literal filesystem settings only. Never execute Cordis expressions.
func (c *dshSkillConfig) load(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var entries []struct {
		ID, Name string
		Config   yaml.Node
	}
	if yaml.Unmarshal(data, &entries) != nil {
		return
	}
	for _, entry := range entries {
		if entry.ID != "skill-filesystem" && entry.Name != "@deepseek-ai/dsh-skill-filesystem" {
			continue
		}
		next := *c
		if entry.Config.Decode(&next) == nil {
			*c = next
		}
	}
}
