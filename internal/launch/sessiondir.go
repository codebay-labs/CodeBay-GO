package launch

import (
	"path/filepath"
	"strings"
)

// SessionDirectory is the per-cwd store directory a CLI names its sessions after
// and the indexer reads. Empty for an agent with no per-cwd store.
func SessionDirectory(kind Kind, root, cwd string, machine Machine) string {
	switch kind {
	case OMP:
		return filepath.Join(root, ompSessionSlug(cwd, machine))
	case Pi:
		return filepath.Join(root, piSessionSlug(cwd, machine))
	}
	return ""
}

// ompSessionSlug is omp's own rule: home-relative becomes "-…", temp-relative
// "-tmp…", anything else the whole path between "--…--".
func ompSessionSlug(cwd string, machine Machine) string {
	m := machine.normalized()
	resolved := canonical(cwd, m.Home)
	if rel, ok := relativeBelow(m.Home, resolved); ok {
		return joinSlug("-", rel)
	}
	if rel, ok := relativeBelow(tmpDir(m), resolved); ok {
		return joinSlug("-tmp", rel)
	}
	return "--" + flatten(strings.TrimPrefix(resolved, "/")) + "--"
}

// piSessionSlug is pi's rule: always the absolute path between "--…--", with no
// home- or temp-relative case.
func piSessionSlug(cwd string, machine Machine) string {
	return "--" + flatten(strings.TrimPrefix(canonical(cwd, machine.normalized().Home), "/")) + "--"
}

// canonical resolves symlinks the way the CLIs do; a directory that does not
// exist yet keeps its cleaned form.
func canonical(path, home string) string {
	expanded := expandHome(path, home)
	if resolved, err := filepath.EvalSymlinks(expanded); err == nil {
		return resolved
	}
	return filepath.Clean(expanded)
}

// relativeBelow is the part of target under base; the target itself yields "".
func relativeBelow(base, target string) (string, bool) {
	if base == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return rel, true
}

// joinSlug never doubles the separator a prefix already ends with.
func joinSlug(prefix, rel string) string {
	body := flatten(rel)
	if body == "" {
		return prefix
	}
	if strings.HasSuffix(prefix, "-") {
		return prefix + body
	}
	return prefix + "-" + body
}

// flatten turns a path's separators into dashes, which is what the CLIs do.
func flatten(path string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' {
			return '-'
		}
		return r
	}, path)
}

// tmpDir is $TMPDIR without its trailing separator, else /tmp.
func tmpDir(m Machine) string {
	if raw := m.Env["TMPDIR"]; raw != "" {
		return strings.TrimSuffix(raw, "/")
	}
	return "/tmp"
}
