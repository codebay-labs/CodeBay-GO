package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenGenerateAndShow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chatbridge.token")

	var out, errOut bytes.Buffer
	if err := run([]string{"token", "generate", "--token-file", path}, &out, &errOut); err != nil {
		t.Fatalf("generate: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat token: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	token, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read token: %v", err)
	}
	secret := strings.TrimSpace(string(token))
	if strings.Contains(out.String(), secret) || strings.Contains(errOut.String(), secret) {
		t.Fatal("generate output must not echo the token")
	}

	// A second generate must not overwrite an existing token.
	if err := run([]string{"token", "generate", "--token-file", path}, &out, &errOut); err == nil {
		t.Fatal("second generate without --force succeeded")
	}

	out.Reset()
	errOut.Reset()
	if err := run([]string{"token", "show", "--token-file", path}, &out, &errOut); err != nil {
		t.Fatalf("show: %v", err)
	}
	if got := strings.TrimSpace(out.String()); got != secret {
		t.Fatal("show output does not match generated token")
	}
}

func TestServeRejectsUnsafeConfigurationBeforeListening(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chatbridge.token")
	if err := os.WriteFile(path, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"serve"},
		{"serve", "--listen", "0.0.0.0:8787", "--token-file", path},
		{"serve", "--listen", "127.0.0.1:8787", "--token-file", path},
		{"serve", "--listen", "100.64.0.1", "--token-file", path},
		{"serve", "--listen", "100.64.0.1:8787", "--token-file", filepath.Join(dir, "missing.token")},
		{"serve", "--listen", "100.64.0.1:8787", "--token-file", path},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		if err := run(args, &out, &errOut); err == nil {
			t.Fatalf("args %v succeeded", args)
		}
	}
}
