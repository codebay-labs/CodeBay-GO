package daemoncmd

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// approvalExecutionScopes are all scopes that can authorize side effects on the
// host. A restricted caller must hold every one of them when the pending tool
// call cannot be resolved locally, because the approval may run anything.
var approvalExecutionScopes = []string{
	protocol.ScopeRuntimeControl,
	protocol.ScopeFilesWrite,
	protocol.ScopeGitWrite,
	protocol.ScopeTerminalUse,
}

// requireApprovalCaller enforces the approval entry gate. Local callers may
// always answer an approval. Paired devices need runtime:control; when the
// pending tool call can be resolved locally they must also hold the scopes for
// that tool's capabilities, and when it cannot be resolved (for example a remote
// session) they fail closed unless they hold every execution scope.
func (h *handler) requireApprovalCaller(ctx context.Context, raw json.RawMessage) error {
	caller, ok := protocol.CallerFromContext(ctx)
	if !ok || caller == nil {
		return protocol.Errorf(protocol.CodeUnauthorized, "caller context is missing")
	}
	if !caller.IsRestricted() {
		return nil
	}
	if !caller.HasScope(protocol.ScopeRuntimeControl) {
		return protocol.Errorf(protocol.CodeForbiddenScope,
			"approval requires scope %s", protocol.ScopeRuntimeControl)
	}
	var req struct {
		ID        string `json:"id"`
		RequestID int64  `json:"request_id"`
	}
	parsed := len(raw) > 0 && json.Unmarshal(raw, &req) == nil && req.ID != ""
	pending := false
	var tool acp.ToolCall
	if parsed && h != nil && h.agents != nil {
		tool, pending = h.agents.PendingApprovalTool(req.ID, req.RequestID)
	}
	if !pending {
		// Fail closed: without a local pending-tool record we cannot infer
		// which capability this approval unlocks.
		for _, scope := range approvalExecutionScopes {
			if !caller.HasScope(scope) {
				return protocol.Errorf(protocol.CodeForbiddenScope,
					"approval requires scope %s when the pending tool cannot be resolved", scope)
			}
		}
		return nil
	}
	for _, scope := range approvalRequiredScopes(tool) {
		if !caller.HasScope(scope) {
			return protocol.Errorf(protocol.CodeForbiddenScope,
				"approval requires scope %s", scope)
		}
	}
	return nil
}

// approvalRequiredScopes maps an ACP tool call awaiting approval onto the
// capability scopes a paired device must hold. It reuses policy.ClassifyTool so
// approval gating stays aligned with channel policy classification and unknown
// tool kinds fail safe on terminal:use rather than being allowed through.
func approvalRequiredScopes(tool acp.ToolCall) []string {
	caps, _ := policy.ClassifyTool(tool.Title, tool.Kind, tool.RawInput, nil)
	var scopes []string
	seen := make(map[string]bool, 4)
	add := func(scope string) {
		if scope == "" || seen[scope] {
			return
		}
		seen[scope] = true
		scopes = append(scopes, scope)
	}
	for _, capability := range caps {
		switch capability {
		case policy.CapWrite:
			add(protocol.ScopeFilesWrite)
		case policy.CapExec, policy.CapBuild, policy.CapInstall:
			add(protocol.ScopeTerminalUse)
		}
	}
	hasExec := false
	for _, capability := range caps {
		if capability == policy.CapExec {
			hasExec = true
			break
		}
	}
	if hasExec && isGitWriteCommand(tool) {
		add(protocol.ScopeGitWrite)
	}
	return scopes
}

// isGitWriteCommand reports whether any command text carried by the tool call
// invokes a mutating git subcommand. Read-only invocations such as git status,
// git diff, git log or git branch --list do not require git:write.
func isGitWriteCommand(tool acp.ToolCall) bool {
	for _, command := range approvalCommandCandidates(tool) {
		if gitWriteInCommand(command) {
			return true
		}
	}
	return false
}

// approvalCommandCandidates extracts executable command text from a tool call.
// Explicit command/argv fields win over descriptive strings and the title so
// prose such as "run git status" cannot be mistaken for the command itself.
func approvalCommandCandidates(tool acp.ToolCall) []string {
	var explicit, fallback []string
	if len(tool.RawInput) > 0 {
		var parsed any
		if err := json.Unmarshal(tool.RawInput, &parsed); err == nil {
			collectApprovalCommandStrings(parsed, 0, &explicit, &fallback)
		} else {
			explicit = append(explicit, string(tool.RawInput))
		}
	}
	if title := strings.TrimSpace(tool.Title); title != "" {
		fallback = append(fallback, title)
	}
	if len(explicit) > 0 {
		return explicit
	}
	return fallback
}

func collectApprovalCommandStrings(node any, depth int, explicit, fallback *[]string) {
	if depth > 6 || len(*explicit)+len(*fallback) >= 16 {
		return
	}
	switch value := node.(type) {
	case map[string]any:
		for key, item := range value {
			lowerKey := strings.ToLower(strings.TrimSpace(key))
			switch typed := item.(type) {
			case string:
				if lowerKey == "command" || lowerKey == "cmd" || lowerKey == "script" {
					*explicit = append(*explicit, typed)
					continue
				}
				if lowerKey == "input" {
					var nested any
					if json.Unmarshal([]byte(typed), &nested) == nil {
						collectApprovalCommandStrings(nested, depth+1, explicit, fallback)
						continue
					}
				}
				*fallback = append(*fallback, typed)
			case []any:
				if lowerKey == "argv" || lowerKey == "args" {
					parts := make([]string, 0, len(typed))
					for _, part := range typed {
						if text, ok := part.(string); ok {
							parts = append(parts, text)
						}
					}
					if len(parts) > 0 {
						*explicit = append(*explicit, strings.Join(parts, " "))
						continue
					}
				}
				collectApprovalCommandStrings(typed, depth+1, explicit, fallback)
			default:
				collectApprovalCommandStrings(item, depth+1, explicit, fallback)
			}
		}
	case []any:
		for _, item := range value {
			collectApprovalCommandStrings(item, depth+1, explicit, fallback)
		}
	}
}

// gitWriteInCommand scans one command string for mutating git invocations. It
// understands shell chains, quoted arguments, common git global options and the
// subcommand forms whose mutating behavior depends on flags.
func gitWriteInCommand(command string) bool {
	tokens := shellWords(strings.ToLower(command))
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if token == "|" {
			continue
		}
		base := pathBase(token)
		base = strings.TrimLeft(base, "$(`{")
		base = strings.TrimRight(base, "})`;")
		if base != "git" {
			// Quoted command strings are only nested executions when passed to a
			// shell wrapper (for example sh -c "git push"); a quoted option value
			// such as git log --grep "git push" is not executed.
			if strings.Contains(token, " ") && strings.Contains(token, "git") &&
				nestedShellCommand(tokens, i) && gitWriteInCommand(token) {
				return true
			}
			continue
		}
		j := i + 1
		for j < len(tokens) {
			arg := tokens[j]
			if arg == "|" {
				break
			}
			if strings.HasPrefix(arg, "-") {
				switch {
				case arg == "-c" || arg == "-C" || arg == "--git-dir" || arg == "--work-tree" ||
					arg == "--namespace" || arg == "--config-env" || arg == "--super-prefix" || arg == "--exec-path":
					j += 2
				default:
					j++
				}
				continue
			}
			// The first non-option token is the git subcommand; its arguments
			// end at the next shell separator.
			subcommand := arg
			args := tokens[j+1:]
			for k, next := range args {
				if next == "|" {
					args = args[:k]
					break
				}
			}
			if gitSubcommandIsWrite(subcommand, args) {
				return true
			}
			break
		}
	}
	return false
}

// nestedShellCommand reports whether tokens[i] is the command argument of a
// shell wrapper invocation such as sh -c "..." or cmd /c "...".
func nestedShellCommand(tokens []string, i int) bool {
	if i < 2 {
		return false
	}
	switch tokens[i-1] {
	case "-c", "-lc", "-ic", "/c", "-command", "-commandwithargs", "--command":
	default:
		return false
	}
	interpreter := pathBase(strings.TrimLeft(tokens[i-2], "$(`{"))
	interpreter = strings.TrimRight(interpreter, "})`;")
	switch interpreter {
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "pwsh", "powershell", "cmd":
		return true
	default:
		return false
	}
}

func pathBase(token string) string {
	if idx := strings.LastIndex(token, "/"); idx >= 0 {
		return token[idx+1:]
	}
	return token
}

func gitSubcommandIsWrite(subcommand string, args []string) bool {
	switch subcommand {
	case "add", "am", "apply", "checkout", "cherry-pick", "clean", "commit", "config",
		"init", "merge", "mv", "pull", "push", "rebase", "reset", "restore", "revert",
		"rm", "stash", "submodule", "switch":
		return true
	case "branch":
		return gitBranchIsWrite(args)
	case "tag":
		return gitTagIsWrite(args)
	case "remote":
		return gitRemoteIsWrite(args)
	case "worktree":
		return gitWorktreeIsWrite(args)
	default:
		return false
	}
}

func gitBranchIsWrite(args []string) bool {
	readOnly := false
	positional := false
	for _, arg := range args {
		switch {
		case arg == "-d" || arg == "--delete" || strings.HasPrefix(arg, "--delete=") ||
			arg == "-m" || arg == "--move" || strings.HasPrefix(arg, "--move=") ||
			arg == "-c" || arg == "--copy" || strings.HasPrefix(arg, "--copy=") ||
			arg == "-u" || arg == "--set-upstream-to" || strings.HasPrefix(arg, "--set-upstream-to=") ||
			arg == "--unset-upstream" || arg == "--edit-description" || arg == "--track" || arg == "--no-track":
			return true
		case arg == "-l" || arg == "--list" || arg == "-a" || arg == "--all" || arg == "-r" ||
			arg == "--remotes" || arg == "-v" || arg == "-vv" || arg == "--verbose" ||
			arg == "--show-current" || arg == "--contains" || arg == "--no-contains" ||
			arg == "--merged" || arg == "--no-merged" || arg == "--points-at":
			readOnly = true
		case strings.HasPrefix(arg, "-"):
			// Other flags do not change whether a branch is being created.
		default:
			positional = true
		}
	}
	if readOnly {
		return false
	}
	return positional
}

func gitTagIsWrite(args []string) bool {
	if len(args) == 0 {
		return false
	}
	readOnly := false
	positional := false
	for _, arg := range args {
		switch {
		case arg == "-d" || arg == "--delete" || strings.HasPrefix(arg, "--delete=") ||
			arg == "-a" || arg == "--annotate" || arg == "-s" || arg == "--sign" ||
			arg == "-m" || arg == "--message" || strings.HasPrefix(arg, "--message=") ||
			arg == "-F" || arg == "--file" || strings.HasPrefix(arg, "--file=") ||
			arg == "-u" || arg == "--local-user" || strings.HasPrefix(arg, "--local-user=") ||
			arg == "--cleanup" || strings.HasPrefix(arg, "--cleanup="):
			return true
		case arg == "-l" || arg == "--list" || arg == "-n" || strings.HasPrefix(arg, "-n") ||
			arg == "-v" || arg == "--verify" || arg == "--contains" || arg == "--no-contains" ||
			arg == "--merged" || arg == "--no-merged" || arg == "--points-at" ||
			arg == "--sort" || strings.HasPrefix(arg, "--sort=") || arg == "--format":
			readOnly = true
		case strings.HasPrefix(arg, "-"):
		default:
			positional = true
		}
	}
	if readOnly {
		return false
	}
	return positional
}

func gitRemoteIsWrite(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "add", "remove", "rm", "rename", "set-url", "set-head", "set-branches", "prune", "update":
			return true
		}
	}
	return false
}

func gitWorktreeIsWrite(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		switch arg {
		case "add", "remove", "prune", "move", "lock", "unlock", "repair":
			return true
		default:
			return false
		}
	}
	return false
}

// shellWords splits a shell command into words while honoring quotes and
// backslash escapes. Shell control operators become a "|" separator marker so
// parsing stops at chained commands.
func shellWords(command string) []string {
	var words []string
	var current strings.Builder
	inWord := false
	var quote byte
	flush := func() {
		if inWord {
			words = append(words, current.String())
			current.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(command); i++ {
		char := command[i]
		if quote != 0 {
			if char == quote {
				quote = 0
				continue
			}
			if quote == '"' && char == '\\' && i+1 < len(command) {
				i++
				current.WriteByte(command[i])
				inWord = true
				continue
			}
			current.WriteByte(char)
			inWord = true
			continue
		}
		switch char {
		case '\'', '"':
			quote = char
			inWord = true
		case '\\':
			if i+1 < len(command) {
				i++
				current.WriteByte(command[i])
				inWord = true
			}
		case ' ', '\t', '\r', '\n', ';', '|', '&', '(', ')':
			flush()
			if char == ';' || char == '|' || char == '&' || char == '\n' {
				words = append(words, "|")
			}
		default:
			current.WriteByte(char)
			inWord = true
		}
	}
	flush()
	return words
}
