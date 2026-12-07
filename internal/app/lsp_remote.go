package app

import (
	"os/exec"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/lsp"
)

// remoteLSPCommand runs a language server on the SSH host, with the project
// root as its working directory and the server's stdio bound to the ssh exec
// channel. Install locations commonly used by language servers are prepended
// because a non-interactive ssh shell has a minimal PATH.
func remoteLSPCommand(host string, executable lsp.Executable, root string) *exec.Cmd {
	argv := append([]string{executable.Command}, executable.Args...)
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = shellQuote(arg)
	}
	script := "cd " + shellQuote(root) + " && " +
		`PATH="$HOME/go/bin:$HOME/.local/bin:$HOME/.npm-global/bin:$HOME/.cargo/bin:$PATH" `
	for _, entry := range executable.Env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !validEnvName(name) {
			continue
		}
		script += name + "=" + shellQuote(value) + " "
	}
	script += "exec " + strings.Join(quoted, " ")
	cmd := exec.Command("ssh", append(sshArgs(host), script)...)
	sshAskpassEnv(cmd, host)
	return cmd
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
