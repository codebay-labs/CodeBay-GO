package launch

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestACPCommands(t *testing.T) {
	// Hermetic home: no desktop profile patch to overlay.
	t.Setenv("HOME", t.TempDir())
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
	if SupportsACP(Pi) {
		t.Fatal("pi has no ACP server and must not claim one")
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
	if err := os.WriteFile(patch, []byte("[]"), 0o644); err != nil {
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
	// Remote keeps its own home; the local overlay must not leak into ssh.
	argv, err = agent.ACPCommand(Settings{RemoteHost: "user@host"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(argv, " "), "--patch") {
		t.Fatalf("local overlay leaked into remote: %v", argv)
	}
}

func TestACPCommandRemoteSSH(t *testing.T) {
	agent, _ := Builtin(Claude)
	argv, err := agent.ACPCommand(Settings{RemoteHost: "user@host", RemoteCwd: "/srv/proj"})
	if err != nil {
		t.Fatal(err)
	}
	if argv[0] != "ssh" {
		t.Fatalf("argv[0] = %q, want ssh", argv[0])
	}
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "BatchMode=yes") || !strings.Contains(joined, "user@host") {
		t.Fatalf("ssh flags/host missing: %v", argv)
	}
	last := argv[len(argv)-1]
	if !strings.HasPrefix(last, "bash -c ") {
		t.Fatalf("remote command not non-login bash: %q", last)
	}
	if !strings.Contains(last, "/srv/proj") || !strings.Contains(last, "claude-agent-acp") {
		t.Fatalf("remote cwd/adapter missing: %q", last)
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("plain"); got != "'plain'" {
		t.Fatalf("plain: %q", got)
	}
	if got := shellQuote("a'b"); got != "'a'\\''b'" {
		t.Fatalf("embedded quote: %q", got)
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
	agent, _ := Builtin(Claude)
	argv, _ := agent.ACPCommand(Settings{RemoteHost: "127.0.0.1:2200"})
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "-p 2200") || strings.Contains(joined, "127.0.0.1:2200") {
		t.Fatalf("port not split: %v", argv)
	}
}

