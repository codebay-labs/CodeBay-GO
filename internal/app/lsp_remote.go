package app

import (
	"os/exec"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// remoteLSPCommand runs a language server on the SSH host, with the project
// root as its working directory and the server's stdio bound to the ssh exec
// channel. Install locations commonly used by language servers (Go, Node/nvm/fnm/
// pnpm/volta, Python/conda/pyenv, Rust, Homebrew, mise/asdf) are prepended
// because a non-interactive ssh shell has a minimal PATH. When the spec carries
// a fallback chain and no explicit custom command overrides it, the remote
// shell probes the primary binary first and falls back automatically.
func remoteLSPCommand(host string, executable lsp.Executable, root string) *exec.Cmd {
	envPrefix, hasGoToolchain := remoteLSPEnvPrefix(executable.Env)
	if !hasGoToolchain {
		envPrefix = "GOTOOLCHAIN=auto " + envPrefix
	}

	var b strings.Builder
	b.WriteString("cd ")
	b.WriteString(shellQuote(root))
	b.WriteString(" && ")
	b.WriteString(`PATH="/usr/local/go/bin:$HOME/go/bin:$HOME/.local/bin:$HOME/.npm-global/bin:$HOME/.local/share/pnpm:$HOME/Library/pnpm:$HOME/.volta/bin:$HOME/.cargo/bin:$HOME/.asdf/shims:$HOME/.mise/shims:$HOME/.pyenv/shims:$HOME/miniconda3/bin:$HOME/anaconda3/bin:/home/linuxbrew/.linuxbrew/bin:$PATH"; `)
	b.WriteString(`for d in "$HOME"/.nvm/versions/node/*/bin "$HOME"/.local/share/fnm/node-versions/*/installation/bin; do [ -d "$d" ] && PATH="$d:$PATH"; done; export PATH; `)

	candidates := remoteLSPCandidates(executable)
	if len(candidates) == 1 {
		b.WriteString(envPrefix)
		b.WriteString("exec ")
		b.WriteString(formatRemoteArgv(candidates[0].command, candidates[0].args))
	} else {
		for i, cand := range candidates {
			if i == 0 {
				b.WriteString("if ")
			} else {
				b.WriteString("elif ")
			}
			b.WriteString("command -v ")
			b.WriteString(shellQuote(cand.command))
			b.WriteString(" >/dev/null 2>&1; then ")
			b.WriteString(envPrefix)
			b.WriteString("exec ")
			b.WriteString(formatRemoteArgv(cand.command, cand.args))
			b.WriteString("; ")
		}
		b.WriteString("else echo 'language server not found on remote host: ")
		names := make([]string, len(candidates))
		for i, c := range candidates {
			names[i] = c.command
		}
		b.WriteString(strings.ReplaceAll(strings.Join(names, ", "), "'", ""))
		b.WriteString("' >&2; exit 127; fi")
	}

	cmd := exec.Command("ssh", append(sshArgs(host), b.String())...)
	sshAskpassEnv(cmd, host)
	return cmd
}

type remoteLSPCandidate struct {
	command string
	args    []string
}

func remoteLSPCandidates(executable lsp.Executable) []remoteLSPCandidate {
	out := []remoteLSPCandidate{{command: executable.Command, args: executable.Args}}
	if executable.Spec == nil || executable.Spec.Fallback == nil {
		return out
	}
	// If the user explicitly overrode the command, honour only that command.
	if executable.Command != executable.Spec.Command {
		return out
	}
	extraArgs := []string(nil)
	if len(executable.Args) > len(executable.Spec.Args) {
		extraArgs = executable.Args[len(executable.Spec.Args):]
	}
	for fb := executable.Spec.Fallback; fb != nil; fb = fb.Fallback {
		args := append(append([]string(nil), fb.Args...), extraArgs...)
		out = append(out, remoteLSPCandidate{command: fb.Command, args: args})
	}
	return out
}

func formatRemoteArgv(command string, args []string) string {
	argv := make([]string, 0, 1+len(args))
	argv = append(argv, shellQuote(command))
	for _, arg := range args {
		argv = append(argv, shellQuote(arg))
	}
	return strings.Join(argv, " ")
}

func remoteLSPEnvPrefix(env []string) (string, bool) {
	var b strings.Builder
	hasGoToolchain := false
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !validEnvName(name) {
			continue
		}
		if name == "GOTOOLCHAIN" {
			hasGoToolchain = true
		}
		b.WriteString(name)
		b.WriteByte('=')
		b.WriteString(shellQuote(value))
		b.WriteByte(' ')
	}
	return b.String(), hasGoToolchain
}

// validEnvName keeps a settings entry from injecting shell syntax.
func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// shellQuote makes one argv entry safe for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
