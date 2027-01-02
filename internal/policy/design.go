package policy

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Design artifact roots are anchored to the effective workspace, never matched
// by a substring anywhere in an absolute path. Executable/web source is only
// accepted in an explicit prototype subtree, not ordinary project docs.
func designArtifactPath(rel string) bool {
	if !fs.ValidPath(rel) || rel == "." || strings.ContainsAny(rel, "\\:\x00") {
		return false
	}
	parts := strings.Split(rel, "/")
	// A configured workspace may hold several repositories. Only their exact
	// .docs/shared/<task>/<prototype>/... tree is a nested exemption; do
	// not accept arbitrary nested docs or a substring of a component.
	nestedDocs := -1
	for i, p := range parts {
		if p == ".docs" {
			if nestedDocs >= 0 {
				return false
			}
			nestedDocs = i
			continue
		}
		if strings.HasPrefix(p, ".") {
			return false
		}
		if slices.Contains([]string{"node_modules", "vendor", "dist", "build", "target", "bin", "secrets", "credentials"}, strings.ToLower(p)) {
			return false
		}
	}
	if nestedDocs > 0 {
		if len(parts) < nestedDocs+5 || parts[nestedDocs+1] != "shared" || !designPrototypeDir(parts[nestedDocs+3]) {
			return false
		}
		parts = parts[nestedDocs:]
	}
	base := strings.ToLower(parts[len(parts)-1])
	ext := path.Ext(base)
	if slices.Contains([]string{"agents.md", "claude.md", "gemini.md", "skill.md", "credentials.json", "secrets.json", "auth.json"}, base) {
		return false
	}
	// Build/dependency manifests are not design data, even in a prototype.
	if slices.Contains([]string{"package.json", "package-lock.json", "tsconfig.json", "composer.json", "deno.json", "deno.lock", "yarn.lock", "pnpm-lock.yaml", "dockerfile", "makefile", "go.mod", "go.sum"}, base) {
		return false
	}
	docs := slices.Contains([]string{".md", ".mdx", ".txt", ".rst", ".adoc", ".svg", ".excalidraw"}, ext)
	if len(parts) == 1 {
		return docs && ext != ".mdx" && !strings.HasPrefix(base, "agents.") && !strings.HasPrefix(base, "claude.") && !strings.HasPrefix(base, "gemini.")
	}
	if parts[0] == ".docs" || parts[0] == "docs" || parts[0] == "designs" || parts[0] == "artifacts" {
		if docs {
			return ext != ".mdx"
		}
		prototype := parts[0] == "designs" || parts[0] == "artifacts"
		if parts[0] == ".docs" || parts[0] == "docs" {
			for _, part := range parts[1 : len(parts)-1] {
				if designPrototypeDir(part) {
					prototype = true
					break
				}
			}
		}
		return prototype && slices.Contains([]string{".html", ".htm", ".css", ".js", ".mjs", ".ts", ".jsx", ".tsx", ".json", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf", ".woff", ".woff2"}, ext)
	}
	return false
}

func designPrototypeDir(part string) bool {
	return slices.Contains([]string{"demo", "prototype", "prototypes", "design", "designs", "mockup", "mockups"}, part)
}

// canonicalDesignPath proves the target is beneath the effective project cwd
// using the filesystem on the executing daemon. Existing symlink components,
// directories, devices and paths with explicit traversal are not exemptions.
// The ACP agent executes its own tools; this check is not an OS sandbox.
func canonicalDesignPath(cwd, raw string) (string, bool) {
	if strings.TrimSpace(raw) != raw || raw == "" || strings.ContainsAny(raw, "\x00") || cwd == "" || !filepath.IsAbs(cwd) {
		return "", false
	}
	rawSlash := filepath.ToSlash(raw)
	for _, part := range strings.Split(rawSlash, "/") {
		if part == ".." {
			return "", false
		}
	}
	cwd = filepath.Clean(cwd)
	rootPath, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", false
	}
	var rel string
	if filepath.IsAbs(raw) {
		rel, err = filepath.Rel(cwd, raw)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			rel, err = filepath.Rel(rootPath, raw)
		}
	} else {
		rel = raw
	}
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if !designArtifactPath(rel) {
		return "", false
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return "", false
	}
	defer root.Close()
	parts := strings.Split(rel, "/")
	for i := range parts {
		info, e := root.Lstat(filepath.Join(parts[:i+1]...))
		if os.IsNotExist(e) {
			break
		}
		if e != nil || info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}
		if i == len(parts)-1 {
			if !info.Mode().IsRegular() {
				return "", false
			}
		} else if !info.IsDir() {
			return "", false
		}
	}
	return rel, true
}

// Collect path metadata from ACP's structured fields only, never its human
// title or file content. Include both locations and input so mixed writes do
// not hide a second path behind an allowed first location.
func designToolInput(raw []byte) (paths []string, command string, valid bool) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return nil, "", true
	}
	if len(raw) > 1024*1024 {
		return nil, "", false
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, "", false
	}
	valid = true
	var walk func(map[string]any, int)
	walk = func(m map[string]any, depth int) {
		if depth > 5 {
			valid = false
			return
		}
		for k, v := range m {
			switch strings.ToLower(strings.ReplaceAll(k, "_", "")) {
			case "command", "cmd", "script", "argv":
				val, ok := v.(string)
				if !ok {
					valid = false
					continue
				}
				if command != "" && command != val {
					valid = false
				}
				command = val
			case "path", "filepath", "targetfile", "targetpath", "sourcepath", "destinationpath", "filename":
				if val, ok := v.(string); ok && val != "" {
					paths = append(paths, val)
				} else {
					valid = false
				}
			case "paths", "files", "edits", "changes":
				items, ok := v.([]any)
				if !ok {
					valid = false
					continue
				}
				for _, item := range items {
					switch x := item.(type) {
					case string:
						paths = append(paths, x)
					case map[string]any:
						walk(x, depth+1)
					default:
						valid = false
					}
				}
			case "input", "arguments", "params":
				if nested, ok := v.(map[string]any); ok {
					walk(nested, depth+1)
				} else {
					valid = false
				}
			}
		}
	}
	walk(obj, 0)
	return
}

// Limited plain read commands, without shell operators, expansions, external
// filters, arbitrary executables or user-supplied flags that can invoke code.
func safeDesignRead(command string) bool {
	if strings.ContainsAny(command, "\n\r;|&<>`$\\'\"(){}*?[]~#!") {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	switch fields[0] {
	case "pwd":
		return len(fields) == 1
	case "ls", "cat", "head", "tail", "wc":
	default:
		return false
	}
	allowed := map[string][]string{"ls": {"-l", "-a", "-h", "-la", "-al", "-lah", "-lha", "-alh"}, "cat": {"-n", "-b"}, "head": {}, "tail": {}, "wc": {"-l", "-w", "-c", "-m"}}
	for _, arg := range fields[1:] {
		if strings.HasPrefix(arg, "-") && !slices.Contains(allowed[fields[0]], arg) {
			return false
		}
	}
	return true
}

// CheckScopedTool preserves custom rules and applies generated design rules to
// real paths. trustedChannelMCP must be derived from the attached channel tool
// identity by the service; arbitrary tools cannot claim the exception.
func CheckScopedTool(rules []Rule, host, cwd, title, kind string, raw []byte, locations []string, trustedChannelMCP bool) *Rule {
	caps, text := ClassifyTool(title, kind, raw, locations)
	if !slices.ContainsFunc(rules, func(r Rule) bool { return (r.DesignOnly || r.CoordinatorOnly) && r.AppliesTo(host) }) {
		return CheckPaths(rules, host, caps, text, locations)
	}
	extra, cmd, valid := designToolInput(raw)
	paths := append(append([]string(nil), locations...), extra...)
	if cmd != "" && !slices.Contains(caps, CapExec) {
		caps = append(caps, CapExec)
	}
	// The custom policy remains authoritative, using the original matching API.
	for i := range rules {
		r := rules[i]
		if !r.AppliesTo(host) {
			continue
		}
		if r.CoordinatorOnly && trustedChannelMCP && valid && cmd == "" && (strings.EqualFold(strings.TrimSpace(kind), "other") || strings.EqualFold(strings.TrimSpace(kind), "execute")) {
			// The Hub still validates the active ticket and each operation.
			// No explicit user/channel policy is exempted by this generated rule.
			continue
		}
		if !r.DesignOnly {
			if r.DeniesPaths(caps, text, paths) {
				return &r
			}
			continue
		}
		if r.Deny == CapWrite && slices.Contains(caps, CapWrite) {
			if !valid || len(paths) == 0 || slices.Contains(caps, CapExec) {
				return &r
			}
			for _, p := range paths {
				if _, ok := canonicalDesignPath(cwd, p); !ok {
					return &r
				}
			}
		}
		if r.Deny == CapExec && slices.Contains(caps, CapExec) {
			if trustedChannelMCP && (strings.EqualFold(strings.TrimSpace(kind), "other") || strings.EqualFold(strings.TrimSpace(kind), "execute")) && cmd == "" && valid {
				continue
			}
			if !valid || !safeDesignRead(cmd) {
				return &r
			}
		}
	}
	return nil
}
