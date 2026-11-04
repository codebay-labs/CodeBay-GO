package gitx

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// LocateOptions describes one search for git.
type LocateOptions struct {
	// Configured is a user-chosen executable; it is tried before everything else.
	Configured string
	// GOOS picks the platform's install directories; empty means this host's.
	GOOS string
	// Home fills the candidates that live under it.
	Home string
	// Env supplies PATH, PATHEXT and the install variables; nil inherits ours.
	Env map[string]string
	// Look reports whether a path is an executable file. Tests inject their own
	// so a platform's search order can be checked from any host.
	Look func(path string) bool
}

// DefaultLocateOptions reads the process's own environment.
func DefaultLocateOptions() LocateOptions {
	env := make(map[string]string)
	for _, entry := range os.Environ() {
		if key, value, ok := strings.Cut(entry, "="); ok {
			env[strings.ToUpper(key)] = value
		}
	}
	home, _ := os.UserHomeDir()
	return LocateOptions{GOOS: runtime.GOOS, Home: home, Env: env}
}

// Find locates git with the process's own environment.
func Find() (string, error) { return Locate(DefaultLocateOptions()) }

// Locate finds git: the configured path, then the platform's install
// directories, then PATH. A configured path that has gone missing falls through
// rather than disabling git for a whole app.
func Locate(opts LocateOptions) (string, error) {
	look := opts.Look
	if look == nil {
		goos := opts.goos()
		look = func(path string) bool { return isExecutable(path, goos) }
	}
	for _, path := range opts.installPaths() {
		if path != "" && look(path) {
			return path, nil
		}
	}
	names := opts.executableNames()
	for _, dir := range opts.searchPaths() {
		for _, name := range names {
			path := opts.join(dir, name)
			if look(path) {
				return path, nil
			}
		}
	}
	return "", ErrNotFound
}

// join uses the separator of the platform being described, not of this host:
// filepath.Join would spell a Windows path with forward slashes on Unix, and the
// search would then report a path no Windows process can spawn.
func (o LocateOptions) join(elems ...string) string {
	if o.goos() != "windows" {
		return filepath.Join(elems...)
	}
	return strings.Join(elems, "\\")
}

// installPaths is the fixed order: the user's own choice, then where each
// platform's git is installed. PATH comes last because a GUI process is often
// started with a minimal one.
func (o LocateOptions) installPaths() []string {
	var out []string
	if o.Configured != "" {
		out = append(out, o.Configured)
	}
	env := o.env()
	switch o.goos() {
	case "darwin":
		return append(out,
			"/opt/homebrew/bin/git",
			"/usr/local/bin/git",
			"/usr/bin/git",
		)
	case "windows":
		add := func(base string, elems ...string) {
			if base == "" {
				return
			}
			out = append(out, o.join(append([]string{base}, elems...)...))
		}
		add(env["PROGRAMFILES"], "Git", "cmd", "git.exe")
		add(env["PROGRAMFILES"], "Git", "bin", "git.exe")
		add(env["PROGRAMFILES(X86)"], "Git", "cmd", "git.exe")
		add(env["LOCALAPPDATA"], "Programs", "Git", "cmd", "git.exe")
		add(o.Home, "scoop", "shims", "git.exe")
		return out
	}
	return append(out,
		"/usr/local/bin/git",
		"/usr/bin/git",
		"/bin/git",
		"/snap/bin/git",
	)
}

func (o LocateOptions) searchPaths() []string {
	separator := ":"
	if o.goos() == "windows" {
		separator = ";"
	}
	dirs := make([]string, 0, 8)
	seen := make(map[string]bool)
	for _, dir := range strings.Split(o.env()["PATH"], separator) {
		dir = strings.TrimSpace(dir)
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	return dirs
}

// executableNames are the file names to try in one PATH directory: Windows
// appends each PATHEXT entry to a name that has no extension of its own.
func (o LocateOptions) executableNames() []string {
	names := []string{"git"}
	if o.goos() != "windows" {
		return names
	}
	for _, ext := range o.pathExt() {
		names = append(names, "git"+strings.ToLower(ext))
	}
	return names
}

// pathExt is PATHEXT when the environment sets it, else the list Windows itself
// defaults to.
func (o LocateOptions) pathExt() []string {
	raw := o.env()["PATHEXT"]
	if raw == "" {
		return []string{".COM", ".EXE", ".BAT", ".CMD"}
	}
	var exts []string
	for _, ext := range strings.Split(raw, ";") {
		if ext = strings.TrimSpace(ext); ext != "" {
			exts = append(exts, ext)
		}
	}
	return exts
}

func (o LocateOptions) goos() string {
	if o.GOOS != "" {
		return o.GOOS
	}
	return runtime.GOOS
}

func (o LocateOptions) env() map[string]string {
	if o.Env != nil {
		return o.Env
	}
	return DefaultLocateOptions().Env
}

// isExecutable asks what the platform asks: an execute bit on Unix, and merely a
// regular file on Windows, which has no such bit.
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
