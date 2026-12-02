// Package launch turns a project, an agent and the user's settings into a
// resolved command line: the only place a CLI's arguments are assembled.
package launch

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
)

// Each error is a different thing to tell the user, and none of them may be
// papered over by a guessed command line.
var (
	ErrUnknownAgent = errors.New("launch: unknown agent")
	ErrNotFound     = errors.New("launch: executable not found")
	ErrNoWorkdir    = errors.New("launch: project has no working directory")
	ErrMissingDir   = errors.New("launch: working directory does not exist")
)

// Env is an OS environment as name to value; adapters and resolvers read it as a
// map and a child process gets it as KEY=VALUE lines.
type Env map[string]string

// Environ reads this process's environment.
func Environ() Env {
	env := Env{}
	for _, line := range os.Environ() {
		if name, value, ok := strings.Cut(line, "="); ok {
			env[name] = value
		}
	}
	return env
}

// List renders the environment sorted by name, so a launch is byte-identical
// across runs and a test can assert it.
func (e Env) List() []string {
	out := make([]string, 0, len(e))
	for name, value := range e {
		out = append(out, name+"="+value)
	}
	sort.Strings(out)
	return out
}

// Clone copies the map: a launch patches an environment it does not own.
func (e Env) Clone() Env {
	out := make(Env, len(e))
	for name, value := range e {
		out[name] = value
	}
	return out
}

// EnvPatch is one adapter's additions; a nil value removes the variable, so an
// inherited DSH_TUI_RESUME_SESSION cannot reopen a conversation nobody picked.
type EnvPatch map[string]*string

// Value is a patch that sets a variable.
func Value(v string) *string { return &v }

// Machine is the host facts a launch reads. Zero fields fall back to this
// process, which is what makes the platform branches testable from one host.
type Machine struct {
	Env  Env
	Home string
	GOOS string
}

func (m Machine) normalized() Machine {
	if m.Env == nil {
		m.Env = Environ()
	}
	if m.GOOS == "" {
		m.GOOS = runtime.GOOS
	}
	if m.Home == "" {
		m.Home = m.Env["HOME"]
	}
	if m.Home == "" {
		m.Home, _ = os.UserHomeDir()
	}
	return m
}

// Resolver is the executable lookup for this machine.
func (m Machine) Resolver() Resolver { return Resolver{Machine: m} }

// Project is the workspace a session belongs to.
type Project struct {
	// Name is display data; localized copy belongs to the client.
	Name string
	// Path is the project's directory, which a session starts in unless a
	// worktree is named.
	Path string
}

// Settings is one agent's user configuration, reduced to what a launch uses.
type Settings struct {
	// ExecutablePath overrides the built-in executable name.
	ExecutablePath string
	// ExtraArguments are appended to every command this agent gets.
	ExtraArguments []string
	// SessionsRoot is the store the indexer scans. OMP and pi pin a new session
	// into it; empty leaves their own default alone.
	SessionsRoot string
	// RemoteHost, when set, runs the ACP server on another machine over SSH
	// (user@host); the agent's files and tools live there, not locally.
	RemoteHost string
	// RemoteCwd is the working directory on the remote machine.
	RemoteCwd string
}

// Session is the conversation a resume reopens.
type Session struct {
	ID    string
	Title string
	// FilePath is the transcript, for the CLIs that resume by path not by id.
	FilePath string
}

// Spec is a launch plan free of any process: what a PTY host needs, plus enough
// metadata for a client to label the tab without parsing the command line.
type Spec struct {
	// Argv[0] is the resolved executable path.
	Argv        []string
	Env         Env
	Cwd         string
	Agent       Agent
	ProjectPath string
	// WorkspacePath is where the process starts: the project or a worktree of it.
	WorkspacePath string
	// Session is the conversation reopened; nil for a fresh one.
	Session *Session
	// Prompt is the first message a fresh session opens with.
	Prompt string
}

// Executable is the path a host spawns, empty on a zero Spec.
func (s Spec) Executable() string {
	if len(s.Argv) == 0 {
		return ""
	}
	return s.Argv[0]
}

// Environ is the child's environment in a stable order.
func (s Spec) Environ() []string { return s.Env.List() }

// Request is everything a launch needs besides the conversation itself.
type Request struct {
	Machine  Machine
	Agent    Agent
	Project  Project
	Settings Settings
	// Directory starts the session elsewhere (a worktree); empty means the
	// project's own directory.
	Directory string
}

// New assembles a fresh session whose first message is prompt. The prompt is
// trimmed here because a whitespace-only prompt is no prompt.
func New(req Request, prompt string) (Spec, error) {
	return assemble(req, nil, strings.TrimSpace(prompt))
}

// Resume assembles reopening an existing conversation.
func Resume(req Request, session Session) (Spec, error) {
	return assemble(req, &session, "")
}

func assemble(req Request, session *Session, prompt string) (Spec, error) {
	m := req.Machine.normalized()
	executable, err := m.Resolver().Resolve(req.Agent.executableName(req.Settings))
	if err != nil {
		return Spec{}, fmt.Errorf("%s (%s): %w", req.Agent.Name, req.Agent.Kind, err)
	}
	args, patch, err := req.Agent.command(req.Project, req.Settings, m, session, prompt)
	if err != nil {
		return Spec{}, err
	}
	cwd, err := workdir(req)
	if err != nil {
		return Spec{}, err
	}
	return Spec{
		Argv:          append([]string{executable}, args...),
		Env:           buildEnvironment(m, req.Project, patch),
		Cwd:           cwd,
		Agent:         req.Agent,
		ProjectPath:   req.Project.Path,
		WorkspacePath: cwd,
		Session:       session,
		Prompt:        prompt,
	}, nil
}

// workdir refuses a launch with nowhere to start: a child that cannot chdir runs
// in whatever directory CodeBay was started in, with no error anywhere.
func workdir(req Request) (string, error) {
	dir := req.Directory
	if dir == "" {
		dir = req.Project.Path
	}
	if dir == "" {
		return "", fmt.Errorf("%w: %q", ErrNoWorkdir, req.Project.Name)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: %s", ErrMissingDir, dir)
	}
	return dir, nil
}

// buildEnvironment is the environment a launched CLI gets. patch is applied last,
// so an adapter's value beats both the inherited environment and these defaults.
func buildEnvironment(m Machine, project Project, patch EnvPatch) Env {
	env := m.Env.Clone()
	env["TERM"] = "xterm-256color"
	if env["LANG"] == "" {
		env["LANG"] = "en_US.UTF-8"
	}
	// Agents gate OSC 8 hyperlinks on the terminal being on a hard-coded emulator
	// list CodeBay is not on; these two are the documented opt-in.
	env["FORCE_HYPERLINK"] = "1"
	env["PI_FORCE_HYPERLINKS"] = "1"
	// pi draws its own cursor -- one inverse cell that holds still -- unless it
	// is told to place the terminal's cursor and show it: PI_HARDWARE_CURSOR is
	// pi's documented opt-in, and the terminal blinks that cursor with the shape
	// the settings name, which a painted cell never does.
	env["PI_HARDWARE_CURSOR"] = "1"
	if project.Path != "" {
		env["CODEBAY_PROJECT"] = project.Path
	}
	for name, value := range patch {
		if value == nil {
			delete(env, name)
			continue
		}
		env[name] = *value
	}
	return env
}
