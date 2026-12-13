package launch

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ACP mode runs the agent as an Agent Client Protocol server instead of its
// interactive CLI. The commands below are the official ACP entry points: the
// first three ship with the CLI, the last two are the vendors' published
// adapters run through npx.
//
// The versions are pinned: an adapter upgrade can change the protocol under a
// session, and a task that worked yesterday should not break because npm
// resolved a new tag.
const (
	// Pinned to versions that exist on npm: an unpublished pin makes npx exit
	// at once, which the session reads as "did not answer initialize: EOF".
	claudeACP = "@agentclientprotocol/claude-agent-acp@0.113.0"
	codexACP  = "@agentclientprotocol/codex-acp@2.12.1"
)

// acpCommands is the argument list each built-in uses for ACP mode. A kind
// missing here has no ACP server and keeps the terminal.
var acpCommands = map[Kind][]string{
	Claude:      {"npx", "-y", claudeACP},
	Codex:       {"npx", "-y", codexACP},
	OpenCode:    {"opencode", "acp"},
	DeepSeek:    {"dsh", "--profile", "acp"},
	Antigravity: {"agy", "acp"},
	OMP:         {"omp", "acp"},
}

// ACPLoginHint is the command that signs the agent in when its ACP server
// answers that authentication is required.
func ACPLoginHint(kind Kind) string {
	switch kind {
	case Claude:
		return "claude auth login"
	case Codex:
		return "codex login"
	case OpenCode:
		return "opencode auth login"
	case DeepSeek:
		return "dsh"
	case Antigravity:
		return "agy login"
	case OMP:
		return "omp"
	}
	return ""
}

// SupportsACP reports whether the agent has an ACP server CodeBay can drive.
func SupportsACP(kind Kind) bool {
	_, ok := acpCommands[kind]
	return ok
}

// ACPCommand is the command line that starts the agent as an ACP server, with
// the agent's own overrides applied: a custom executable replaces the program,
// and extra arguments are appended.
func (a Agent) ACPCommand(settings Settings) ([]string, error) {
	base, ok := acpCommands[a.Kind]
	if !ok {
		return nil, ErrUnknownAgent
	}
	argv := append([]string(nil), base...)
	if settings.ExecutablePath != "" {
		argv[0] = settings.ExecutablePath
		// The npx adapters are packages, not flags of a CLI: a custom
		// executable is the adapter itself, so the package arguments go.
		if a.Kind == Claude || a.Kind == Codex {
			argv = []string{settings.ExecutablePath}
		}
	}
	if a.Kind == DeepSeek {
		// The acp profile only carries the default providers; a GUI profile's
		// user layer holds the user's real ones. Overlay the best one so
		// sessions created elsewhere resume with the same adapters; the loader
		// skips overlay entries whose id the acp tree lacks.
		if patch := deepSeekProviderPatch(); patch != "" {
			argv = append(argv, "--patch", patch)
		}
	}
	argv = append(argv, settings.ExtraArguments...)
	return argv, nil
}

// dshHome is the DeepSeek Harness home: $DSH_HOME when set, ~/.dsh otherwise.
func dshHome() string {
	if home := os.Getenv("DSH_HOME"); home != "" {
		return home
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".dsh")
}

// deepSeekProviderPatch picks the profile patch that supplies the user's model
// providers. A server may never have run the desktop app: on a fresh remote
// host only the web/tui profile carries llm-pi-ai, so the old desktop-only
// overlay left the ACP session with the built-in providers alone.
func deepSeekProviderPatch() string {
	root := dshHome()
	if root == "" {
		return ""
	}
	profiles := filepath.Join(root, "profiles")
	entries, err := os.ReadDir(profiles)
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != "acp" {
			names = append(names, entry.Name())
		}
	}
	// The GUI profile is authoritative when it has providers; the terminal
	// profiles are fallbacks a headless server is more likely to have.
	priority := []string{"desktop", "web", "dsh-tui", "headless"}
	ordered := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range priority {
		if seen[name] {
			continue
		}
		seen[name] = true
		ordered = append(ordered, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !seen[name] {
			seen[name] = true
			ordered = append(ordered, name)
		}
	}
	// Providers first: an agent-default-model alone cannot add a provider to a
	// profile that has none.
	for _, want := range []string{"llm-pi-ai", "agent-default-model"} {
		for _, name := range ordered {
			patch := filepath.Join(profiles, name, "cordis.patch.yml")
			data, err := os.ReadFile(patch)
			if err != nil {
				continue
			}
			if patchHasEntry(data, want) {
				return patch
			}
		}
	}
	return ""
}

// patchHasEntry reports whether a cordis patch layer targets one loader id.
func patchHasEntry(data []byte, id string) bool {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- id:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "- id:"))
		if index := strings.IndexByte(value, '#'); index >= 0 {
			value = strings.TrimSpace(value[:index])
		}
		if value == id {
			return true
		}
	}
	return false
}

// SplitSSHPort separates a trailing :port from an ssh destination, keeping any
// user@ prefix and bracketed IPv6 host intact.
func SplitSSHPort(dest string) (host, port string) {
	i := strings.LastIndex(dest, ":")
	if i < 0 {
		return dest, ""
	}
	p := dest[i+1:]
	if p == "" || !isAllDigits(p) {
		return dest, ""
	}
	return dest[:i], p
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}
