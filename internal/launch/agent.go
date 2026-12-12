package launch

import "fmt"

// Kind identifies a built-in agent CLI. The value is what settings and the
// session index store, so it is a data contract rather than a Go detail.
type Kind string

const (
	Claude      Kind = "claudeCode"
	Codex       Kind = "codex"
	OpenCode    Kind = "openCode"
	DeepSeek    Kind = "deepSeek"
	Antigravity Kind = "antigravity"
	OMP         Kind = "omp"
)

// Agent is a built-in ACP agent.
type Agent struct {
	Kind Kind
	// Name is display data, not a message.
	Name string
	// Executable is a bare command name resolved on PATH, or an absolute path.
	Executable string
}

type builtin struct {
	name       string
	executable string
}

var builtins = map[Kind]builtin{
	Claude:      {"Claude Code", "claude"},
	Codex:       {"Codex", "codex"},
	OpenCode:    {"OpenCode", "opencode"},
	DeepSeek:    {"DeepSeek", "dsh"},
	Antigravity: {"Antigravity", "agy"},
	OMP:         {"OMP", "omp"},
}

// Builtin returns a known agent, and an error for anything else: an unrecognized
// kind is never launched by guessing a command line.
func Builtin(kind Kind) (Agent, error) {
	b, ok := builtins[kind]
	if !ok {
		return Agent{}, fmt.Errorf("%w: %q", ErrUnknownAgent, kind)
	}
	return Agent{Kind: kind, Name: b.name, Executable: b.executable}, nil
}

// BuiltinKinds lists the built-ins in the order every menu shows them.
func BuiltinKinds() []Kind {
	return []Kind{Claude, Codex, OpenCode, DeepSeek, Antigravity, OMP}
}

const (
	// deepSeekProfile is the interactive TUI profile; dsh's web profile is a
	// server and headless is one-shot.
	deepSeekProfile = "dsh-tui"
	// deepSeekResumeVar reopens that conversation rather than the project's last.
	deepSeekResumeVar = "DSH_TUI_RESUME_SESSION"
)

func (a Agent) executableName(settings Settings) string {
	if settings.ExecutablePath != "" {
		return settings.ExecutablePath
	}
	return a.Executable
}

// command is how this CLI takes a fresh or resumed conversation. Each shape is
// the CLI's own, including where the user's extra arguments land.
func (a Agent) command(
	project Project,
	settings Settings,
	machine Machine,
	session *Session,
	prompt string,
) ([]string, EnvPatch, error) {
	extra := settings.ExtraArguments
	switch a.Kind {
	case Claude:
		if session != nil {
			return concat([]string{"--resume", session.ID}, extra), nil, nil
		}
		return withPrompt(extra, prompt), nil, nil
	case Codex:
		if session != nil {
			return concat([]string{"resume", session.ID}, extra), nil, nil
		}
		return withPrompt(extra, prompt), nil, nil
	case OpenCode:
		if session != nil {
			return concat([]string{"--session", session.ID}, extra), nil, nil
		}
		// --prompt is a flag, so it goes before the user's extra arguments.
		var args []string
		if prompt != "" {
			args = append(args, "--prompt", prompt)
		}
		return concat(args, extra), nil, nil
	case DeepSeek:
		base := []string{"--profile", deepSeekProfile}
		if session != nil {
			// The conversation rides in the environment, not in argv.
			return concat(base, extra), EnvPatch{deepSeekResumeVar: Value(session.ID)}, nil
		}
		// The prompt rides as a positional before the user's own arguments.
		return concat(withPrompt(base, prompt), extra), EnvPatch{deepSeekResumeVar: nil}, nil
	case Antigravity:
		if session != nil {
			return concat([]string{"--conversation", session.ID}, extra), nil, nil
		}
		var args []string
		if prompt != "" {
			args = append(args, "-i", prompt)
		}
		return concat(args, extra), nil, nil
	case OMP:
		if session != nil {
			return concat([]string{"--resume", resumeTarget(session)}, extra), nil, nil
		}
		args := concat(sessionDirArgs(settings, project, machine, OMP), extra)
		return withPrompt(args, prompt), nil, nil
	}
	return nil, nil, fmt.Errorf("%w: %q", ErrUnknownAgent, a.Kind)
}

// sessionDirArgs pins a new session into the store CodeBay indexes, since a CLI
// only sees the flags it is launched with. The value is <root>/<cwd-slug>.
func sessionDirArgs(settings Settings, project Project, machine Machine, kind Kind) []string {
	if settings.SessionsRoot == "" {
		return nil
	}
	dir := SessionDirectory(kind, settings.SessionsRoot, project.Path, machine)
	if dir == "" {
		return nil
	}
	return []string{"--session-dir", dir}
}

func concat(head, tail []string) []string {
	out := make([]string, 0, len(head)+len(tail))
	return append(append(out, head...), tail...)
}

func withPrompt(args []string, prompt string) []string {
	if prompt == "" {
		return args
	}
	return concat(args, []string{prompt})
}

// resumeTarget is the path when the CLI resumes by transcript, else the id.
func resumeTarget(session *Session) string {
	if session.FilePath != "" {
		return session.FilePath
	}
	return session.ID
}
