package filesapi

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxSSHIncludeDepth = 4

// readSSHConfigHosts returns the usable Host aliases from ~/.ssh/config.
func readSSHConfigHosts() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return parseSSHConfigHosts(filepath.Join(home, ".ssh", "config"))
}

// parseSSHConfigHosts parses Host aliases from configPath and its Include
// directives, skipping wildcards and negations.
func parseSSHConfigHosts(configPath string) []string {
	p := &sshHostParser{visited: map[string]bool{}, seen: map[string]bool{}}
	p.parseFile(configPath, 0)
	hosts := p.hosts
	sort.SliceStable(hosts, func(i, j int) bool {
		li, lj := strings.ToLower(hosts[i]), strings.ToLower(hosts[j])
		if li != lj {
			return li < lj
		}
		return hosts[i] < hosts[j]
	})
	return hosts
}

type sshHostParser struct {
	hosts   []string
	seen    map[string]bool
	visited map[string]bool
}

func (p *sshHostParser) parseFile(path string, depth int) {
	if depth > maxSSHIncludeDepth {
		return
	}
	canonical := canonicalSSHConfigPath(path)
	if p.visited[canonical] {
		return
	}
	p.visited[canonical] = true
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	baseDir := filepath.Dir(path)
	for _, line := range strings.Split(string(data), "\n") {
		fields := splitSSHConfigLine(line)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "host":
			for _, alias := range fields[1:] {
				p.addHost(alias)
			}
		case "include":
			for _, pattern := range fields[1:] {
				p.include(pattern, baseDir, depth+1)
			}
		}
	}
}

func (p *sshHostParser) addHost(alias string) {
	alias = strings.TrimSpace(alias)
	if alias == "" || strings.HasPrefix(alias, "!") || strings.ContainsAny(alias, "*?") {
		return
	}
	key := strings.ToLower(alias)
	if p.seen[key] {
		return
	}
	p.seen[key] = true
	p.hosts = append(p.hosts, alias)
}

func (p *sshHostParser) include(pattern, baseDir string, depth int) {
	expanded := expandSSHIncludePath(pattern, baseDir)
	if expanded == "" {
		return
	}
	matches, err := filepath.Glob(expanded)
	if err != nil || len(matches) == 0 {
		return
	}
	sort.Strings(matches)
	for _, match := range matches {
		p.parseFile(match, depth)
	}
}

func expandSSHIncludePath(pattern, baseDir string) string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return ""
	}
	switch {
	case pattern == "~":
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		pattern = home
	case strings.HasPrefix(pattern, "~/") || strings.HasPrefix(pattern, `~\`):
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		pattern = filepath.Join(home, pattern[2:])
	}
	if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(baseDir, pattern)
	}
	return pattern
}

func canonicalSSHConfigPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return path
}

// splitSSHConfigLine splits one config line into arguments, honoring quotes,
// `#` comments and `=` as an alternative keyword separator.
func splitSSHConfigLine(line string) []string {
	var args []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			args = append(args, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			switch {
			case ch == quote:
				quote = 0
			case ch == '\\' && i+1 < len(line):
				i++
				cur.WriteByte(line[i])
			default:
				cur.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '#':
			flush()
			return args
		case '"', '\'':
			quote = ch
		case '\\':
			if i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
			}
		case ' ', '\t', '\r', '\n', '=':
			flush()
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return args
}
