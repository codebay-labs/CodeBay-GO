package app

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSSHResolve covers what the alias expansion is for: a name in hosts.json
// reaching the ssh command as the address its config names, and everything
// else coming back untouched.
func TestSSHResolve(t *testing.T) {
	dir := t.TempDir()
	extra := filepath.Join(dir, "extra.conf")
	if err := os.WriteFile(extra, []byte("Host included\n  HostName 10.0.0.9\n  Port 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config")
	body := "Host jump-box\n  HostName 39.98.187.247\n  User wujianhua\n\n" +
		"Host prod\n  HostName prod.example.com\n  Port 2200\n\n" +
		"Host *\n  ServerAliveInterval 30\n\n" +
		"Include " + extra + "\n"
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"jump-box":    "39.98.187.247",
		"jump-box:22": "39.98.187.247:22",
		"prod":        "prod.example.com:2200",
		"included":    "10.0.0.9:2222",
		"192.168.1.5": "192.168.1.5",
		"user@prod":   "user@prod.example.com:2200",
		"/abs/path":   "/abs/path",
		"unknown":     "unknown",
	}
	for in, want := range cases {
		if got := sshResolveFrom(in, config); got != want {
			t.Fatalf("sshResolveFrom(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sshResolveFrom("prod", filepath.Join(dir, "missing")); got != "prod" {
		t.Fatalf("missing config changed the destination to %q", got)
	}
}

// TestSSHResolveGlobAndNegation pins the pattern rules: * matches, ! excludes,
// and the first matching block wins.
func TestSSHResolveGlobAndNegation(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config")
	body := "Host *.internal !secret.internal\n  HostName gateway.internal\n\n" +
		"Host secret.internal\n  HostName secret.internal\n"
	if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sshResolveFrom("db.internal", config); got != "gateway.internal" {
		t.Fatalf("glob = %q, want gateway.internal", got)
	}
	if got := sshResolveFrom("secret.internal", config); got != "secret.internal" {
		t.Fatalf("negated name = %q, want it unchanged", got)
	}
}
