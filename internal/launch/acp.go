package launch

import (
	"os"
	"path/filepath"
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
	Claude:   {"npx", "-y", claudeACP},
	Codex:    {"npx", "-y", codexACP},
	OpenCode: {"opencode", "acp"},
	DeepSeek: {"dsh", "--profile", "acp"},
	OMP:      {"omp", "acp"},
}

// acpRemoteCommands prefers the installed adapter binary on a server over npx:
// a runtime npx install draws a spinner on stdout and can consume the forwarded
// stdin, both of which corrupt the JSON-RPC handshake. Install the adapter on
// the server (npm i -g @agentclientprotocol/claude-agent-acp) for remote use.
var acpRemoteCommands = map[Kind][]string{
	Claude:   {"claude-agent-acp"},
	Codex:    {"codex-acp"},
	OpenCode: {"opencode", "acp"},
	DeepSeek: {"dsh", "--profile", "acp"},
	OMP:      {"omp", "acp"},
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
	if settings.RemoteHost != "" {
		if remote, ok := acpRemoteCommands[a.Kind]; ok {
			argv = append([]string(nil), remote...)
		}
	}
	if settings.ExecutablePath != "" {
		argv[0] = settings.ExecutablePath
		// The npx adapters are packages, not flags of a CLI: a custom
		// executable is the adapter itself, so the package arguments go.
		if a.Kind == Claude || a.Kind == Codex {
			argv = []string{settings.ExecutablePath}
		}
	}
	if a.Kind == DeepSeek && settings.RemoteHost == "" {
		// The acp profile only carries the default providers; the desktop
		// (GUI) profile's user layer holds the user's real ones. Overlay it so
		// sessions created in the GUI resume with the same adapters; the
		// loader skips overlay entries whose id the acp tree lacks.
		if home, err := os.UserHomeDir(); err == nil {
			patch := filepath.Join(home, ".dsh", "profiles", "desktop", "cordis.patch.yml")
			if _, err := os.Stat(patch); err == nil {
				argv = append(argv, "--patch", patch)
			}
		}
	}
	argv = append(argv, settings.ExtraArguments...)
	if settings.RemoteHost != "" {
		return sshACPCommand(settings.RemoteHost, settings.RemoteCwd, argv), nil
	}
	return argv, nil
}

// sshACPCommand runs the ACP server on another machine: SSH forwards the
// adapter's stdio, so the local ACP client speaks to the remote agent as if it
// were a child process. A login bash loads the remote PATH (nvm/fnm) first.
func sshACPCommand(host, cwd string, argv []string) []string {
	inner := shellJoin(argv)
	if cwd != "" {
		inner = "cd " + shellQuote(cwd) + " && " + inner
	}
	// npx prints an install spinner onto stdout, which would corrupt the
	// JSON-RPC stream; silence npm. Load the user's profile so a gateway token
	// or login env placed there applies, but source it with stdin redirected so
	// it cannot eat the forwarded JSON-RPC handshake; the adapter then gets the
	// real stdin via exec.
	inner = "for f in /etc/profile $HOME/.profile $HOME/.bash_profile $HOME/.bashrc; do [ -f $f ] && . $f </dev/null; done 2>/dev/null; " +
		"export npm_config_progress=false npm_config_loglevel=error npm_config_fund=false npm_config_audit=false; " + inner
	remote := "bash -c " + shellQuote(inner)
	args := []string{
		"ssh",
		"-o", "BatchMode=yes",
		// Trust a host on first connect (the user named it); a changed key is
		// still refused. Without this, BatchMode cannot prompt and fails.
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
	}
	// SSH takes the port via -p, not the scp-style host:port suffix; a user
	// who types 127.0.0.1:2200 must not become an unresolvable hostname.
	host, port := SplitSSHPort(host)
	if port != "" {
		args = append(args, "-p", port)
	}
	return append(args, host, remote)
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

// shellQuote wraps s in single quotes for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shellJoin renders argv as one shell command line, each argument quoted.
func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shellQuote(a)
	}
	return strings.Join(parts, " ")
}
