package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
)

type stubTailscale struct {
	status chatbridge.TailscaleStatus
	err    error
	calls  int
}

func (s *stubTailscale) Status(context.Context) (chatbridge.TailscaleStatus, error) {
	s.calls++
	if s.err != nil {
		return chatbridge.TailscaleStatus{}, s.err
	}
	return s.status, nil
}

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

func TestServeVerifiesLocalTailscaleBeforeListening(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chatbridge.token")
	if err := chatbridge.WriteTokenFile(path, false); err != nil {
		t.Fatalf("write token: %v", err)
	}
	self := netip.MustParseAddr("100.64.0.1")
	cases := []struct {
		name      string
		stub      *stubTailscale
		wantErr   error
		wantCalls int
	}{
		{
			name:      "status error",
			stub:      &stubTailscale{err: errors.New("secret-node-name")},
			wantErr:   chatbridge.ErrTailscaleUnavailable,
			wantCalls: 1,
		},
		{
			name: "stopped node",
			stub: &stubTailscale{status: chatbridge.TailscaleStatus{
				Running: false,
				SelfIPs: []netip.Addr{self},
			}},
			wantErr:   chatbridge.ErrNotTailscaleNode,
			wantCalls: 1,
		},
		{
			name: "address mismatch",
			stub: &stubTailscale{status: chatbridge.TailscaleStatus{
				Running: true,
				SelfIPs: []netip.Addr{netip.MustParseAddr("100.64.0.99")},
			}},
			wantErr:   chatbridge.ErrNotTailscaleNode,
			wantCalls: 1,
		},
	}
	for _, tc := range cases {
		var out, errOut bytes.Buffer
		err := runServe([]string{
			"--listen", "100.64.0.1:8787", "--token-file", path,
		}, &errOut, tc.stub)
		if err == nil {
			t.Fatalf("%s: runServe succeeded", tc.name)
		}
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
		}
		if tc.stub.calls != tc.wantCalls {
			t.Fatalf("%s: tailscale calls = %d, want %d", tc.name, tc.stub.calls, tc.wantCalls)
		}
		combined := err.Error() + out.String() + errOut.String()
		if strings.Contains(combined, "secret-node-name") {
			t.Fatalf("%s leaked identity: %s", tc.name, combined)
		}
	}

	var out, errOut bytes.Buffer
	if err := run([]string{
		"serve", "--listen", "100.64.0.1:8787", "--token-file", path, "--tailscale-bin", " ",
	}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "tailscale-bin") {
		t.Fatalf("empty tailscale-bin err = %v", err)
	}
}
