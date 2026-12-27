package app

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	maxSSHIncludeDepth = 4
	sshChipScrollLimit = 16
	sshChipScrollMaxH  = 96
)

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

// sshConfigHostChips renders the shared clickable SSH alias strip used by
// both the machine dialog and the remote project form.
func (a *App) sshConfigHostChips(hosts []string, selected func() string, onPick func(string), scroll *ui.ScrollState) {
	if len(hosts) == 0 {
		return
	}
	p := a.palette
	render := func(current string) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, host := range hosts {
				h := host
				active := strings.TrimSpace(current) == h
				btn := ui.ButtonBase().Label(h).Style(
					s.Height(panelCompactHeight),
					s.Padding(0, 9),
					s.Radius(panelControlRadius),
				)
				ink := p.Muted
				if active {
					ink = p.Brand
					btn.Style(s.Background(p.SelectedRow), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.35)))
				} else {
					btn.Style(panelPlainStyle(p))
				}
				btn.Children(func() {
					text := ui.Text(h).Style(s.FontSize(metaFont), s.TextColor(ink), s.SingleLine(true))
					if active {
						text.Style(s.FontWeight(600))
					}
				})
				btn.OnClick(func() { onPick(h) })
			}
		})
	}
	body := func() {
		watchUI(selected, func(current string) { render(current) })
	}
	if len(hosts) > sshChipScrollLimit {
		ui.ScrollView().TrackScroll(scroll).Style(s.Width(s.Fill), s.MaxHeight(sshChipScrollMaxH)).Children(body)
		return
	}
	body()
}
