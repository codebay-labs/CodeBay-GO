package app

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// sshConfigHosts expands an SSH destination through the user's ~/.ssh/config
// before it reaches the ssh command: a name such as "xiaoduo" becomes the real
// address (and port) its Host block names, so a jump box behind ProxyJump or a
// Include'd file works without this app parsing either one. The system ssh
// still reads the same file itself, for IdentityFile, ProxyJump and the rest;
// only the address is read here, because hosts.json keys and the file picker
// need one concrete name to show.
//
// ponytail: first match wins, no wildcard or negation rules — a Host alias that
// is itself a pattern is rare and the system ssh still resolves it on connect.
// values is the config's key/value pairs at one level of Include.
type sshValues map[string]string

// sshResolve expands dest through ssh_config. dest is returned unchanged when
// there is no config, no matching Host, or no HostName in it: then it is
// already a literal address.
func sshResolve(dest string) string {
	return sshResolveFrom(dest, sshConfigPath())
}

// sshResolveFrom is sshResolve against one named config, so a test can hand it
// a temporary file instead of the user's.
func sshResolveFrom(dest, path string) string {
	host, port := splitSSHDest(dest)
	if host == "" || strings.HasPrefix(host, "/") || strings.HasPrefix(host, ".") {
		return dest
	}
	patterns, values, err := readSSHConfigFrom(path)
	if err != nil {
		return dest
	}
	name := host
	if user, at, ok := strings.Cut(host, "@"); ok {
		name = at
		_ = user // the config decides the user; ssh applies it the same way
	}
	matched := sshMatchHost(name, patterns, values)
	if matched == nil || matched["hostname"] == "" {
		return dest
	}
	hostName := expandSSHTokens(matched["hostname"], name)
	if port == "" {
		port = matched["port"]
	}
	out := hostName
	if port != "" {
		out += ":" + port
	}
	if user, _, ok := strings.Cut(host, "@"); ok && !strings.Contains(hostName, "@") {
		out = user + "@" + out
	}
	return out
}

// splitSSHDest separates a trailing :port, keeping user@ and bracketed IPv6
// intact. It is the spelling the app stores; launch.SplitSSHPort has the same
// rule for the argv side.
func splitSSHDest(dest string) (host, port string) {
	if strings.HasPrefix(dest, "[") {
		if end := strings.LastIndex(dest, "]"); end > 0 {
			rest := dest[end+1:]
			if strings.HasPrefix(rest, ":") {
				return dest[:end+1], rest[1:]
			}
			return dest, ""
		}
		return dest, ""
	}
	i := strings.LastIndex(dest, ":")
	if i < 0 {
		return dest, ""
	}
	p := dest[i+1:]
	if p == "" || strings.Contains(dest[:i], ":") {
		return dest, ""
	}
	for _, r := range p {
		if r < '0' || r > '9' {
			return dest, ""
		}
	}
	return dest[:i], p
}

// sshConfigPath is the file the system ssh reads first.
func sshConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// sshConfigDepth bounds Include nesting, as OpenSSH does.
const sshConfigDepth = 8

// readSSHConfigFrom reads one config and every file it Includes, in order,
// and answers the Host patterns with the values of their first matching block.
func readSSHConfigFrom(path string) ([]sshHostBlock, map[string]string, error) {
	if path == "" {
		return nil, nil, os.ErrNotExist
	}
	var blocks []sshHostBlock
	values := map[string]string{}
	if err := readSSHFile(path, &blocks, values, 0); err != nil {
		return nil, nil, err
	}
	return blocks, values, nil
}

// sshHostBlock is one Host line and the settings under it.
type sshHostBlock struct {
	pattern string
	values  sshValues
}

func readSSHFile(path string, blocks *[]sshHostBlock, global map[string]string, depth int) error {
	if depth > sshConfigDepth {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	// current is the block being filled; nil while the file's top-level
	// settings (before any Host line) are read.
	var current *sshHostBlock
	// matchDepth is how many Match lines have opened a conditional block since
	// the last Host; such a block ends at the next Host, keeping its settings
	// out of the unconditional values this walk answers.
	matchDepth := 0
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			key, value = fields[0], strings.Join(fields[1:], " ")
		} else {
			key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		}
		switch strings.ToLower(key) {
		case "host":
			matchDepth = 0
			*blocks = append(*blocks, sshHostBlock{pattern: value, values: sshValues{}})
			current = &(*blocks)[len(*blocks)-1]
		case "match":
			// A Match block's settings are conditional; drop them instead of
			// keeping a block that would swallow the next Host's lines.
			current = nil
			matchDepth++
		case "include":
			outer := len(*blocks)
			for _, pattern := range strings.Fields(value) {
				for _, inc := range expandSSHInclude(pattern, filepath.Dir(path)) {
					// OpenSSH reads the Include in place, so the included blocks
					// are searched just like this file's.
					_ = readSSHFile(inc, blocks, global, depth+1)
				}
			}
			// current pointed into the array the recursion may have regrown;
			// put it back on the block it was filling, now at its new address.
			if current != nil && outer > 0 {
				current = &(*blocks)[outer-1]
			}

		default:
			if current == nil {
				if _, seen := global[strings.ToLower(key)]; !seen {
					global[strings.ToLower(key)] = value
				}
				continue
			}
			if current.values == nil {
				continue
			}
			if _, seen := current.values[strings.ToLower(key)]; !seen {
				current.values[strings.ToLower(key)] = value
			}
		}
	}
	return scanner.Err()
}

// expandSSHInclude turns one Include argument into file paths: a relative path
// is under ~/.ssh, and a glob expands in sorted order as OpenSSH documents.
func expandSSHInclude(pattern, dir string) []string {
	if strings.HasPrefix(pattern, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			pattern = filepath.Join(home, pattern[2:])
		}
	} else if !filepath.IsAbs(pattern) {
		pattern = filepath.Join(dir, pattern)
	}
	if !strings.ContainsAny(pattern, "*?[") {
		return []string{pattern}
	}
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return nil
	}
	return matches
}

// sshMatchHost answers the settings of the first block whose pattern matches
// name, and nil when no block does. The block's own values come last, as
// OpenSSH applies them: first match wins per key, but every key a block leaves
// out still comes from the blocks matched before it.
func sshMatchHost(name string, blocks []sshHostBlock, global map[string]string) sshValues {
	merged := sshValues{}
	for k, v := range global {
		merged[k] = v
	}
	matched := false
	for _, block := range blocks {
		if !sshPatternMatches(block.pattern, name) {
			continue
		}
		matched = true
		for k, v := range block.values {
			if _, seen := merged[k]; !seen {
				merged[k] = v
			}
		}
	}
	if !matched {
		return nil
	}
	return merged
}

// sshPatternMatches reports whether any of the block's patterns matches name,
// case-insensitively, with * and ? wildcards and ! negation.
func sshPatternMatches(pattern, name string) bool {
	matched := false
	for _, field := range strings.Fields(pattern) {
		negate := strings.HasPrefix(field, "!")
		field = strings.TrimPrefix(field, "!")
		ok, err := filepath.Match(strings.ToLower(field), strings.ToLower(name))
		if err != nil || !ok {
			continue
		}
		if negate {
			return false
		}
		matched = true
	}
	return matched
}

// expandSSHTokens fills the %-tokens a HostName may carry.
func expandSSHTokens(value, name string) string {
	if !strings.Contains(value, "%") {
		return value
	}
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '%' || i+1 >= len(value) {
			b.WriteByte(value[i])
			continue
		}
		switch value[i+1] {
		case 'h':
			b.WriteString(name)
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte(value[i])
			b.WriteByte(value[i+1])
		}
		i++
	}
	return b.String()
}
