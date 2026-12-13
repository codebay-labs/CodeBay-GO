package launch

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestACPCommands(t *testing.T) {
	// Hermetic home: no desktop profile patch to overlay.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DSH_HOME", "")
	cases := []struct {
		kind Kind
		want []string
	}{
		{DeepSeek, []string{"dsh", "--profile", "acp"}},
		{OpenCode, []string{"opencode", "acp"}},
		{OMP, []string{"omp", "acp"}},
		{Claude, []string{"npx", "-y", claudeACP}},
		{Codex, []string{"npx", "-y", codexACP}},
	}
	for _, c := range cases {
		agent, err := Builtin(c.kind)
		if err != nil {
			t.Fatalf("%s: %v", c.kind, err)
		}
		if !SupportsACP(c.kind) {
			t.Fatalf("%s: no ACP support reported", c.kind)
		}
		argv, err := agent.ACPCommand(Settings{})
		if err != nil {
			t.Fatalf("%s: %v", c.kind, err)
		}
		if !reflect.DeepEqual(argv, c.want) {
			t.Fatalf("%s: argv %v, want %v", c.kind, argv, c.want)
		}
	}
	if SupportsACP(Kind("unknown")) {
		t.Fatal("unknown kind must not claim ACP support")
	}
}

func TestACPCommandAppliesOverrides(t *testing.T) {
	agent, _ := Builtin(OpenCode)
	argv, err := agent.ACPCommand(Settings{ExecutablePath: "/opt/opencode", ExtraArguments: []string{"--verbose"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/opt/opencode", "acp", "--verbose"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %v, want %v", argv, want)
	}
	// The npx adapters are packages: a custom executable is the adapter
	// itself, so the package arguments go away.
	claude, _ := Builtin(Claude)
	argv, err = claude.ACPCommand(Settings{ExecutablePath: "/opt/claude-agent-acp"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(argv, []string{"/opt/claude-agent-acp"}) {
		t.Fatalf("claude argv %v", argv)
	}
}

func TestACPCommandOverlaysDesktopProviders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", "")
	agent, _ := Builtin(DeepSeek)
	argv, err := agent.ACPCommand(Settings{})
	if err != nil {
		t.Fatal(err)
	}
	if len(argv) != 3 {
		t.Fatalf("without a desktop patch argv = %v, want the bare profile", argv)
	}
	patch := home + "/.dsh/profiles/desktop/cordis.patch.yml"
	if err := os.MkdirAll(home+"/.dsh/profiles/desktop", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(patch, []byte("- id: llm-pi-ai\n  config:\n    providers: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	argv, err = agent.ACPCommand(Settings{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"dsh", "--profile", "acp", "--patch", patch}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %v, want %v", argv, want)
	}
}

// TestACPCommandFallsBackToTheWebProviders covers a headless server: it has no
// desktop profile, but the web profile carries the user's model providers.
func TestACPCommandFallsBackToTheWebProviders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", "")
	agent, _ := Builtin(DeepSeek)
	desktop := home + "/.dsh/profiles/desktop/cordis.patch.yml"
	web := home + "/.dsh/profiles/web/cordis.patch.yml"
	for _, path := range []string{desktop, web} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// An empty desktop layer carries no providers; the web one does.
	if err := os.WriteFile(desktop, []byte("[]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(web, []byte("- id: llm-pi-ai\n  config:\n    providers: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	argv, err := agent.ACPCommand(Settings{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"dsh", "--profile", "acp", "--patch", web}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %v, want the web providers %v", argv, want)
	}
}

// TestACPCommandPrefersTheDesktopProviders keeps the GUI's layer authoritative
// when both a desktop and a web profile would answer.
func TestACPCommandPrefersTheDesktopProviders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DSH_HOME", "")
	agent, _ := Builtin(DeepSeek)
	desktop := home + "/.dsh/profiles/desktop/cordis.patch.yml"
	web := home + "/.dsh/profiles/web/cordis.patch.yml"
	for _, path := range []string{desktop, web} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("- id: llm-pi-ai\n  config:\n    providers: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	argv, err := agent.ACPCommand(Settings{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"dsh", "--profile", "acp", "--patch", desktop}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("argv %v, want the desktop providers %v", argv, want)
	}
}

func TestSplitSSHPort(t *testing.T) {
	cases := []struct{ in, host, port string }{
		{"127.0.0.1:2200", "127.0.0.1", "2200"},
		{"user@host:22", "user@host", "22"},
		{"user@host", "user@host", ""},
		{"[::1]:2200", "[::1]", "2200"},
		{"host", "host", ""},
	}
	for _, c := range cases {
		h, p := SplitSSHPort(c.in)
		if h != c.host || p != c.port {
			t.Fatalf("%q -> (%q,%q) want (%q,%q)", c.in, h, p, c.host, c.port)
		}
	}
}
