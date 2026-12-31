//go:build !codebay_relay

package main

import "testing"

func TestDaemonFlagRunsTheDaemon(t *testing.T) {
	if !daemonRequested([]string{"--daemon"}) {
		t.Fatal("--daemon must run the daemon instead of the window")
	}
}

func TestWithoutTheFlagTheWindowOpens(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"--daemon=true"}, {"project.txt"}, {"-psn_0_123"}} {
		if daemonRequested(args) {
			t.Fatalf("args %v must open the window", args)
		}
	}
}

func TestCommandRouting(t *testing.T) {
	tests := []struct {
		program string
		args    []string
		local   bool
		want    string
	}{
		{"codebay", nil, true, "window"},
		{"codebay-go", nil, false, "daemon"},
		{"codebayd", []string{"--daemon"}, false, "daemon"},
		{"codebay", []string{"daemon", "--socket", "example.sock"}, true, "daemon"},
		{"codebay-go", []string{"--daemon-stdio"}, false, "stdio"},
		{"codebay-go", []string{"daemon", "stdio"}, false, "stdio"},
		{"codebay-go", []string{"--daemon-exec", "mode", "payload"}, false, "exec"},
		{"codebay-go", []string{"--vfs-agent", "socket", "mount"}, false, "vfs"},
		{"cbvfsagent", []string{"socket", "mount"}, false, "vfs"},
		{"codebay-go", []string{"--git-sequence-editor", "todo"}, false, "git-editor"},
		{"codebay-go", []string{"--git-message-editor", "message"}, false, "git-editor"},
		{"codebay", []string{"--context-mcp", "socket"}, true, "context-mcp"},
		{"codebay-go", []string{"--channel-mcp", "ticket"}, false, "channel-mcp"},
		{"codebay", []string{"session", "list"}, true, "session"},
		{"codebayctl.exe", []string{"list"}, false, "cli"},
		{"codebay", []string{"rpc", "ping"}, true, "cli"},
		{"codebay", []string{"channel", "list"}, false, "cli"},
		{"codebay", []string{"cron", "list"}, true, "cli"},
		{"codebay-relay", []string{"-listen", ":8787"}, false, "relay"},
		{"codebay", []string{"relay"}, true, "relay"},
		{"codebay", []string{"--help"}, true, "help"},
		{"codebay-go", []string{"unknown"}, false, "invalid"},
		{"codebay", []string{"project.txt", "--daemon"}, true, "window"},
	}
	for _, test := range tests {
		if c := parseCommand(test.program, test.args, test.local); c.name != test.want {
			t.Errorf("%s %v role local=%v -> %s; want %s", test.program, test.args, test.local, c.name, test.want)
		}
	}
}
