package launch

import (
	"os"
	"path/filepath"
	"strings"
)

// Shell is one installed shell; the path is the identity because it is what a
// stored preference holds, so a choice survives a settings round-trip.
type Shell struct {
	Path string
	Name string
}

// Catalog is the shells installed on this machine, detected not configured: an
// uninstalled shell must not be offered, an installed one must not be missed.
type Catalog struct {
	Machine Machine
	// ShellsFile overrides /etc/shells, the system's own list of valid login
	// shells, which is what catches one no preferred path names.
	ShellsFile string
}

// preferredShells is the picker's order. Homebrew's fish and nu appear under
// both prefixes because the two installs are common on one machine.
var preferredShells = []string{
	"/bin/zsh", "/bin/bash", "/usr/bin/fish",
	"/opt/homebrew/bin/fish", "/usr/local/bin/fish",
	"/opt/homebrew/bin/nu", "/usr/local/bin/nu",
	"/opt/homebrew/bin/elvish", "/usr/local/bin/elvish",
	"/bin/sh",
}

// Installed lists every shell that exists: preferred paths first, then the
// system file, deduplicated so a shell reachable twice appears once.
func (c Catalog) Installed() []Shell {
	m := c.Machine.normalized()
	var shells []Shell
	seen := map[string]bool{}
	add := func(path string) {
		path = expandHome(strings.TrimSpace(path), m.Home)
		if path == "" || seen[path] || !isExecutable(path, m.GOOS) {
			return
		}
		seen[path] = true
		shells = append(shells, Shell{Path: path, Name: filepath.Base(path)})
	}
	if m.GOOS == "windows" {
		resolver := Resolver{Machine: m}
		for _, name := range []string{"powershell", "pwsh", "cmd"} {
			if path, err := resolver.Resolve(name); err == nil {
				add(path)
			}
		}
		return shells
	}
	for _, path := range preferredShells {
		add(path)
	}
	for _, line := range c.shellsFileLines(m) {
		add(line)
	}
	return shells
}

// Resolve picks the shell to launch for a stored preference. One whose shell was
// uninstalled falls back to the login shell, then to the first installed one.
func (c Catalog) Resolve(preference string) string {
	m := c.Machine.normalized()
	for _, candidate := range []string{preference, m.Env["SHELL"]} {
		path := expandHome(strings.TrimSpace(candidate), m.Home)
		if path != "" && isExecutable(path, m.GOOS) {
			return path
		}
	}
	if installed := c.Installed(); len(installed) > 0 {
		return installed[0].Path
	}
	if m.GOOS == "windows" {
		if comspec := m.Env["COMSPEC"]; comspec != "" {
			return comspec
		}
		return "cmd.exe"
	}
	if m.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/sh"
}

// LoginArguments opens a login shell. Without -l the shell skips .zprofile and
// config.fish, and the terminal starts with a bare environment.
func (c Catalog) LoginArguments() []string {
	if c.Machine.normalized().GOOS == "windows" {
		return nil
	}
	return []string{"-l"}
}

// shellsFileLines are the non-comment lines of /etc/shells.
func (c Catalog) shellsFileLines(m Machine) []string {
	file := c.ShellsFile
	if file == "" {
		if m.GOOS == "windows" {
			return nil
		}
		file = "/etc/shells"
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// expandHome expands a leading tilde, so a preference saved as ~/... is absolute.
func expandHome(path, home string) string {
	if path == "" || path[0] != '~' {
		return path
	}
	if path == "~" {
		return home
	}
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	if home == "" {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}
