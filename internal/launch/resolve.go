package launch

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Resolver finds a CLI. It reads a Machine rather than the process, so the search
// order is testable for every platform from one host.
type Resolver struct{ Machine Machine }

// Resolve finds name: an absolute path as given, otherwise the search paths in
// order. A missing executable is an error, never a path that dies on spawn.
func (r Resolver) Resolve(name string) (string, error) {
	m := r.Machine.normalized()
	if name == "" {
		return "", fmt.Errorf("%w: empty name", ErrNotFound)
	}
	// A path is not a name: the caller meant that exact file.
	if filepath.IsAbs(name) || strings.ContainsAny(name, "/\\") {
		if isExecutable(name, m.GOOS) {
			return name, nil
		}
		return "", fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	dirs := r.SearchPaths()
	for _, dir := range dirs {
		for _, candidate := range r.candidates(name, m) {
			path := filepath.Join(dir, candidate)
			if isExecutable(path, m.GOOS) {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %q in %d directories", ErrNotFound, name, len(dirs))
}

// SearchPaths is the lookup order: the inherited PATH first, because it is what
// the user's own shell would use, then the install directories it never sees.
func (r Resolver) SearchPaths() []string {
	m := r.Machine.normalized()
	var dirs []string
	seen := map[string]bool{}
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	for _, dir := range strings.Split(m.Env["PATH"], pathSeparator(m.GOOS)) {
		add(dir)
	}
	for _, dir := range installDirs(m) {
		add(dir)
	}
	return dirs
}

// candidates are the file names to try in one directory: Windows appends each
// PATHEXT entry to a name that has no extension of its own.
func (r Resolver) candidates(name string, m Machine) []string {
	if m.GOOS != "windows" || filepath.Ext(name) != "" {
		return []string{name}
	}
	var out []string
	for _, ext := range pathExt(m) {
		out = append(out, name+ext)
	}
	return out
}

// pathExt is PATHEXT when the host sets it, else the list Windows itself
// defaults to.
func pathExt(m Machine) []string {
	raw := m.Env["PATHEXT"]
	if raw == "" {
		return []string{".COM", ".EXE", ".BAT", ".CMD"}
	}
	var out []string
	for _, ext := range strings.Split(raw, ";") {
		if ext = strings.TrimSpace(ext); ext != "" {
			out = append(out, ext)
		}
	}
	return out
}

// pathSeparator is the list separator of the platform being described, not of
// the host, because the platform is injected for tests.
func pathSeparator(goos string) string {
	if goos == "windows" {
		return ";"
	}
	return ":"
}

// isExecutable asks what the platform asks: an execute bit on Unix, and merely a
// file on Windows, which has no such bit.
func isExecutable(path, goos string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if goos == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

// installDirs are the places agent CLIs are installed to. Order matters only
// among these: an explicit PATH is always searched first.
func installDirs(m Machine) []string {
	home := m.Home
	switch m.GOOS {
	case "windows":
		var dirs []string
		for _, dir := range []string{
			joinIf(m.Env["LOCALAPPDATA"], "Programs"),
			joinIf(m.Env["APPDATA"], "npm"),
			joinIf(home, "AppData", "Local", "Programs"),
			joinIf(home, "scoop", "shims"),
			joinIf(home, ".bun", "bin"),
			joinIf(home, ".cargo", "bin"),
			joinIf(home, ".local", "bin"),
			joinIf(m.Env["ProgramFiles"], "nodejs"),
		} {
			if dir != "" {
				dirs = append(dirs, dir)
			}
		}
		return dirs
	case "darwin":
		dirs := []string{
			"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/local/sbin",
			joinIf(home, ".local", "bin"), joinIf(home, ".opencode", "bin"),
			joinIf(home, ".bun", "bin"), joinIf(home, ".npm-global", "bin"),
			joinIf(home, ".cargo", "bin"), joinIf(home, ".volta", "bin"),
			joinIf(home, ".g", "bin"), joinIf(home, "bin"),
			"/usr/bin", "/bin", "/usr/sbin", "/sbin",
		}
		return append(dirs, nodeVersionBinDirs(home)...)
	}
	dirs := []string{
		joinIf(home, ".local", "bin"), joinIf(home, ".opencode", "bin"),
		joinIf(home, ".bun", "bin"), joinIf(home, ".npm-global", "bin"),
		joinIf(home, ".cargo", "bin"), joinIf(home, ".volta", "bin"),
		joinIf(home, "bin"), "/usr/local/bin", "/usr/local/sbin",
		"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/snap/bin",
	}
	return append(dirs, nodeVersionBinDirs(home)...)
}

// nodeVersionBinDirs is where fnm and nvm install tools that run on node, such
// as pi: their login-shell PATH entries can point at a per-shell directory.
func nodeVersionBinDirs(home string) []string {
	patterns := []string{
		filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin"),
		filepath.Join(home, ".nvm", "versions", "node", "*", "bin"),
	}
	var dirs []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for i := len(matches) - 1; i >= 0; i-- {
			dirs = append(dirs, matches[i])
		}
	}
	return dirs
}

// joinIf joins only when the base is there, so an unset variable cannot turn an
// absolute directory into a relative one.
func joinIf(base string, elems ...string) string {
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, elems...)...)
}
