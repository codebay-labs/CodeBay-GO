package acpservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestExtractBrokenNPXDir(t *testing.T) {
	cases := []struct {
		name   string
		stderr string
		want   string
	}{
		{
			name: "real linux npm ENOENT stderr",
			stderr: `npm error code ENOENT
npm error syscall open
npm error path /home/market/.npm/_npx/502fb7e2473feb34/package.json
npm error errno -2
npm error enoent Could not read package.json: Error: ENOENT: no such file or directory, open '/home/market/.npm/_npx/502fb7e2473feb34/package.json'`,
			want: "/home/market/.npm/_npx/502fb7e2473feb34",
		},
		{
			name:   "single-quoted open format",
			stderr: "ENOENT: open '/tmp/cache/_npx/abc123def456/package.json'",
			want:   "/tmp/cache/_npx/abc123def456",
		},
		{
			name:   "windows path format",
			stderr: `ENOENT path C:\Users\dev\AppData\Local\npm-cache\_npx\9f8e7d6c5b4a\package.json`,
			want:   `C:\Users\dev\AppData\Local\npm-cache\_npx\9f8e7d6c5b4a`,
		},
		{
			name:   "reject unrelated package.json",
			stderr: "ENOENT: open '/home/market/project/package.json'",
			want:   "",
		},
		{
			name:   "reject traversal segment",
			stderr: "ENOENT: open '/home/market/.npm/_npx/../evil/package.json'",
			want:   "",
		},
		{
			name:   "reject non-ENOENT error",
			stderr: "EACCES: open '/home/market/.npm/_npx/502fb7e2473feb34/package.json'",
			want:   "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractBrokenNPXDir(tc.stderr); got != tc.want {
				t.Fatalf("extractBrokenNPXDir() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCleanBrokenNPXDirs(t *testing.T) {
	cache := t.TempDir()
	npxRoot := filepath.Join(cache, "_npx")
	broken := filepath.Join(npxRoot, "502fb7e2473feb34")
	lockedIncomplete := filepath.Join(npxRoot, "deadbeef01234567")
	healthy := filepath.Join(npxRoot, "0123456789abcdef")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lockedIncomplete, "concurrency.lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockedIncomplete, "package.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(healthy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(healthy, "package.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}

	removed := cleanBrokenNPXDirs([]string{"npm_config_cache=" + cache})
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	if _, err := os.Stat(broken); !os.IsNotExist(err) {
		t.Fatalf("expected broken dir removed, stat err = %v", err)
	}
	if _, err := os.Stat(lockedIncomplete); !os.IsNotExist(err) {
		t.Fatalf("expected locked incomplete dir removed, stat err = %v", err)
	}
	if _, err := os.Stat(healthy); err != nil {
		t.Fatalf("expected healthy dir preserved, stat err = %v", err)
	}
}

func TestServiceNPXCorruptedCacheAutoRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell stub for fake npx")
	}
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "npm-cache")
	badDir := filepath.Join(cacheDir, "_npx", "502fb7e2473feb34")
	marker := filepath.Join(dir, "attempt1")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-populate package.json so pre-clean leaves it alone and the stub
	// forces the stderr ENOENT -> delete -> retry path.
	if err := os.WriteFile(filepath.Join(badDir, "package.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeNPX := filepath.Join(dir, "npx")
	script := fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  echo "npm error code ENOENT" >&2
  echo "npm error path %s/package.json" >&2
  exit 254
fi
while IFS= read -r line; do
  case "$line" in
    *'"initialize"'*)
      printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n'
      ;;
    *'"session/new"'*)
      printf '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"s-healed"}}\n'
      ;;
  esac
done
`, marker, marker, badDir)
	if err := os.WriteFile(fakeNPX, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	events := make(chan emitted, 128)
	svc := newFakeService(events)
	t.Cleanup(svc.CloseAll)
	if _, err := svc.Start(context.Background(), mustJSON(t, StartParams{
		ID:        "npx-heal-tab",
		ProjectID: "p1",
		Agent:     "claudeCode",
		Cwd:       dir,
		Argv:      []string{fakeNPX, "-y", "@agentclientprotocol/claude-agent-acp@0.113.0"},
		Env:       append(os.Environ(), "npm_config_cache="+cacheDir),
	})); err != nil {
		t.Fatal(err)
	}

	st := waitFor(t, events, protocol.EventAgentStatus, func(v any) bool {
		ev := v.(StatusEvent)
		return ev.ID == "npx-heal-tab" && (ev.Status == StatusReady || ev.Status == StatusFailed)
	}).(StatusEvent)
	if st.Status != StatusReady {
		t.Fatalf("expected StatusReady after npx auto-heal retry, got %s (%s)", st.Status, st.Error)
	}
	if _, err := os.Stat(badDir); !os.IsNotExist(err) {
		t.Fatalf("expected corrupted dir deleted, stat err = %v", err)
	}
}
