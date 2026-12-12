package launch

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func testMachine() Machine {
	return Machine{
		GOOS: runtime.GOOS,
		Home: "/home/test",
		Env:  Env{"PATH": "/usr/bin:/bin", "HOME": "/home/test"},
	}
}

// request needs only a project that exists; the executable override keeps the
// tests independent of which CLIs this machine has.
func request(t *testing.T, kind Kind) Request {
	t.Helper()
	agent, err := Builtin(kind)
	if err != nil {
		t.Fatalf("Builtin(%q): %v", kind, err)
	}
	return Request{
		Machine:  testMachine(),
		Agent:    agent,
		Project:  Project{Name: "Demo App", Path: t.TempDir()},
		Settings: Settings{ExecutablePath: "/bin/sh", ExtraArguments: []string{"--verbose"}},
	}
}

func TestBuiltinCommands(t *testing.T) {
	tests := []struct {
		kind   Kind
		resume []string
		fresh  []string
	}{
		{Claude, []string{"--resume", "s-1", "--verbose"}, []string{"--verbose", "fix it"}},
		{Codex, []string{"resume", "s-1", "--verbose"}, []string{"--verbose", "fix it"}},
		{OpenCode, []string{"--session", "s-1", "--verbose"}, []string{"--prompt", "fix it", "--verbose"}},
		{DeepSeek, []string{"--profile", "dsh-tui", "--verbose"}, []string{"--profile", "dsh-tui", "fix it", "--verbose"}},
		{Antigravity, []string{"--conversation", "s-1", "--verbose"}, []string{"-i", "fix it", "--verbose"}},
		{OMP, []string{"--resume", "s-1", "--verbose"}, []string{"--verbose", "fix it"}},
		{Pi, []string{"--session", "s-1", "--verbose"}, []string{"--verbose", "fix it"}},
	}
	for _, tc := range tests {
		t.Run(string(tc.kind), func(t *testing.T) {
			req := request(t, tc.kind)
			resumed, err := Resume(req, Session{ID: "s-1"})
			if err != nil {
				t.Fatalf("Resume: %v", err)
			}
			if got := resumed.Argv[1:]; !slices.Equal(got, tc.resume) {
				t.Errorf("resume argv %q, want %q", got, tc.resume)
			}
			fresh, err := New(req, "  fix it  ")
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if got := fresh.Argv[1:]; !slices.Equal(got, tc.fresh) {
				t.Errorf("fresh argv %q, want %q", got, tc.fresh)
			}
			if fresh.Prompt != "fix it" || fresh.Session != nil || resumed.Session == nil {
				t.Errorf("prompt/session metadata wrong: %+v", fresh)
			}
		})
	}
}

func TestBuiltinKindsAreAllLaunchable(t *testing.T) {
	if len(BuiltinKinds()) != 7 {
		t.Fatalf("got %d built-ins, want 7", len(BuiltinKinds()))
	}
	for _, kind := range BuiltinKinds() {
		if _, err := Builtin(kind); err != nil {
			t.Errorf("%q: %v", kind, err)
		}
	}
	if !SupportsACP(Antigravity) {
		t.Fatal("expected Antigravity to support ACP")
	}
	if hint := ACPLoginHint(Antigravity); hint != "agy login" {
		t.Fatalf("ACPLoginHint(Antigravity) = %q, want agy login", hint)
	}
	ag, _ := Builtin(Antigravity)
	argv, err := ag.ACPCommand(Settings{})
	if err != nil || !slices.Equal(argv, []string{"agy", "acp"}) {
		t.Fatalf("Antigravity ACPCommand = %v, %v", argv, err)
	}
}

func TestUnknownAgentIsRefused(t *testing.T) {
	if _, err := Builtin("nope"); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("Builtin: %v", err)
	}
	req := request(t, Claude)
	req.Agent = Agent{Kind: "nope", Name: "Nope", Executable: "/bin/sh"}
	if _, err := New(req, ""); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("New: %v", err)
	}
}

func TestEnvironmentDefaultsAndPatch(t *testing.T) {
	req := request(t, DeepSeek)
	req.Machine.Env["DSH_TUI_RESUME_SESSION"] = "inherited"
	resumed, err := Resume(req, Session{ID: "s-1"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := resumed.Env["DSH_TUI_RESUME_SESSION"]; got != "s-1" {
		t.Errorf("resume env %q, want s-1", got)
	}
	if resumed.Env["TERM"] != "xterm-256color" || resumed.Env["LANG"] != "en_US.UTF-8" {
		t.Errorf("defaults missing: %v", resumed.Env)
	}
	if resumed.Env["FORCE_HYPERLINK"] != "1" || resumed.Env["PI_FORCE_HYPERLINKS"] != "1" {
		t.Errorf("hyperlink opt-in missing: %v", resumed.Env)
	}
	// pi paints its own cursor unless it is told to show the terminal's: the
	// opt-in is what makes the cursor blink with the shape the settings name.
	if resumed.Env["PI_HARDWARE_CURSOR"] != "1" {
		t.Errorf("hardware cursor opt-in missing: %v", resumed.Env)
	}
	if resumed.Env["CODEBAY_PROJECT"] != req.Project.Path {
		t.Errorf("project env %q", resumed.Env["CODEBAY_PROJECT"])
	}
	// A leaked variable must not reopen a conversation the user did not pick.
	fresh, err := New(req, "")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := fresh.Env["DSH_TUI_RESUME_SESSION"]; ok {
		t.Error("fresh launch kept DSH_TUI_RESUME_SESSION")
	}
	if _, ok := req.Machine.Env["DSH_TUI_RESUME_SESSION"]; !ok {
		t.Error("base environment was mutated")
	}
	if fresh.Env["LANG"] == "" {
		t.Error("LANG default missing")
	}
}

func TestWrongWorkingDirectoryIsRefused(t *testing.T) {
	req := request(t, Claude)
	req.Project.Path = ""
	if _, err := New(req, ""); !errors.Is(err, ErrNoWorkdir) {
		t.Fatalf("empty path: %v", err)
	}
	req.Project.Path = filepath.Join(t.TempDir(), "gone")
	if _, err := New(req, ""); !errors.Is(err, ErrMissingDir) {
		t.Fatalf("missing path: %v", err)
	}
}

func TestWorktreeDirectsTheSession(t *testing.T) {
	req := request(t, Claude)
	worktree := t.TempDir()
	req.Project.Path = "/tmp/Demo App"
	req.Directory = worktree
	spec, err := New(req, "")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if spec.Cwd != worktree || spec.WorkspacePath != worktree {
		t.Errorf("cwd %q, workspace %q", spec.Cwd, spec.WorkspacePath)
	}
	if spec.ProjectPath != "/tmp/Demo App" {
		t.Errorf("project path %q", spec.ProjectPath)
	}
}

func TestExecutableOverrideAndMissingTool(t *testing.T) {
	spec, err := New(request(t, Claude), "")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if spec.Executable() != "/bin/sh" || spec.Argv[0] != "/bin/sh" {
		t.Errorf("executable %q", spec.Executable())
	}
	req := request(t, Claude)
	req.Settings.ExecutablePath = "/nope/claude"
	if _, err := New(req, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing executable: %v", err)
	}
}

func TestSessionDirIsPinnedForOMPAndPi(t *testing.T) {
	for _, tc := range []struct {
		kind Kind
		slug func(string, Machine) string
	}{
		{OMP, ompSessionSlug},
		{Pi, piSessionSlug},
	} {
		req := request(t, tc.kind)
		req.Settings.SessionsRoot = t.TempDir()
		req.Project.Path = "/tmp/Demo App"
		req.Directory = t.TempDir()
		spec, err := New(req, "hi")
		if err != nil {
			t.Fatalf("%s: %v", tc.kind, err)
		}
		want := filepath.Join(req.Settings.SessionsRoot, tc.slug("/tmp/Demo App", req.Machine))
		if len(spec.Argv) < 4 || spec.Argv[1] != "--session-dir" || spec.Argv[2] != want {
			t.Fatalf("%s argv %q, want --session-dir %s", tc.kind, spec.Argv, want)
		}
		// The prompt still lands last, after the user's own arguments.
		if got := spec.Argv[len(spec.Argv)-1]; got != "hi" {
			t.Errorf("%s prompt position: %q", tc.kind, got)
		}
	}
}

func TestResumeByTranscriptPath(t *testing.T) {
	req := request(t, Pi)
	spec, err := Resume(req, Session{ID: "s-1", FilePath: "/store/sessions/s-1.jsonl"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := spec.Argv[1:]; !slices.Equal(got, []string{"--session", "/store/sessions/s-1.jsonl", "--verbose"}) {
		t.Errorf("argv %q", got)
	}
}

func TestCustomAgentTemplates(t *testing.T) {
	agent := CustomAgent("custom:aider", "Aider", Template{
		Executable:      "/bin/sh",
		NewArguments:    []string{"chat", "{project-slug}"},
		ResumeArguments: []string{"resume", "{id}", "{project-slug}"},
	})
	req := Request{
		Machine:   testMachine(),
		Agent:     agent,
		Project:   Project{Name: "Demo App", Path: "/tmp/Demo App"},
		Directory: t.TempDir(),
		Settings:  Settings{ExtraArguments: []string{"--verbose"}},
	}
	resumed, err := Resume(req, Session{ID: "s-1"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := resumed.Argv[1:]; !slices.Equal(got, []string{"resume", "s-1", "-tmp-Demo-App", "--verbose"}) {
		t.Errorf("resume argv %q", got)
	}
	fresh, err := New(req, "fix it")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := fresh.Argv[1:]; !slices.Equal(got, []string{"chat", "-tmp-Demo-App", "fix it", "--verbose"}) {
		t.Errorf("fresh argv %q", got)
	}

	// The default resume shape is --resume {id}.
	req.Agent = CustomAgent("custom:plain", "Plain", Template{
		Executable:   "/bin/sh",
		NewArguments: []string{"{prompt}"},
	})
	plain, err := Resume(req, Session{ID: "s-2"})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := plain.Argv[1:]; !slices.Equal(got, []string{"--resume", "s-2", "--verbose"}) {
		t.Errorf("default resume argv %q", got)
	}
	// An explicit {prompt} token substitutes instead of appending.
	withPrompt, err := New(req, "hello")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := withPrompt.Argv[1:]; !slices.Equal(got, []string{"hello", "--verbose"}) {
		t.Errorf("prompt template argv %q", got)
	}
}

func TestPlaceholders(t *testing.T) {
	values := map[string]string{
		TokenID:          "s-1",
		TokenProjectSlug: "-tmp-Demo",
		TokenHome:        "/home/test",
	}
	got := expandArguments(values, []string{"resume", "{id}", "{unknown}", "x{id}y", "{home}"})
	if want := []string{"resume", "s-1", "{unknown}", "xs-1y", "/home/test"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if slug := projectSlug("/Users/me/Work/My App"); slug != "-Users-me-Work-My-App" {
		t.Errorf("slug %q", slug)
	}
}
