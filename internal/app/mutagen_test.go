package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

func TestBuildSyncArgs(t *testing.T) {
	p := projects.Project{ID: "ABCD", Name: "proj", Path: "/srv/proj", Remote: "user@host", LocalMirror: "/Users/u/CodeBayMirrors/proj"}
	args := buildSyncArgs(p, []string{"node_modules", ".git/**/*.lock", "  ", ""})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"sync create",
		"--name=cb-ABCD",
		"--sync-mode=two-way-resolved",
		"--ignore-vcs=false",
		"--symlink-mode=portable",
		"--watch-mode=portable",
		"--compression=deflate",
		"--ignore=node_modules",
		"--ignore=.git/**/*.lock",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %v", want, args)
		}
	}
	for _, a := range args {
		if a == "--ignore=" {
			t.Fatalf("blank ignore kept: %v", args)
		}
	}
	for _, want := range []string{"pkg/mod", ".build-helpers"} {
		found := false
		for _, g := range defaultSyncIgnore {
			if g == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("defaultSyncIgnore missing %q", want)
		}
	}
	if args[len(args)-2] != p.LocalMirror {
		t.Fatalf("alpha not Mac mirror: %v", args)
	}
	if args[len(args)-1] != "user@host:/srv/proj" {
		t.Fatalf("beta wrong: %v", args)
	}
}

func TestDefaultLocalMirror(t *testing.T) {
	if got := defaultLocalMirror("/Users/u/CodeBayMirrors", "proj"); got != "/Users/u/CodeBayMirrors/proj" {
		t.Fatalf("got %q", got)
	}
}

func TestMutagenDataDir(t *testing.T) {
	if got := mutagenDataDir(); got != filepath.Join(homeDir(), ".codebay", "mutagen") {
		t.Fatalf("got %q", got)
	}
}

// mutagenCommand must pin MUTAGEN_DATA_DIRECTORY so the auto-started daemon is
// CodeBay's own. A fake mutagen on PATH guarantees resolution even before the
// bundle is built.
func TestMutagenCommandEnv(t *testing.T) {
	tmp := t.TempDir()
	fake := filepath.Join(tmp, "mutagen")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tmp)
	cmd, err := mutagenCommand(context.Background(), "version")
	if err != nil {
		t.Fatal(err)
	}
	want := "MUTAGEN_DATA_DIRECTORY=" + mutagenDataDir()
	for _, e := range cmd.Env {
		if e == want {
			return
		}
	}
	t.Fatalf("env missing %q", want)
}

func TestSyncIgnoreList(t *testing.T) {
	a := &App{settingsValues: map[string]any{"remote": map[string]any{"syncIgnore": "foo, , bar"}}}
	got := a.syncIgnoreList()
	joined := strings.Join(got, ",")
	for _, want := range []string{"node_modules", ".git/**/*.lock", "foo", "bar"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in %v", want, got)
		}
	}
	for _, g := range got {
		if g == "" {
			t.Fatalf("blank kept: %v", got)
		}
	}
}

func TestMirrorRoot(t *testing.T) {
	a := &App{settingsValues: map[string]any{}}
	if got := a.mirrorRoot(); got != filepath.Join(homeDir(), "CodeBayMirrors") {
		t.Fatalf("default got %q", got)
	}
	a.settingsValues = map[string]any{"remote": map[string]any{"mirrorRoot": "~/Mirrors"}}
	if got := a.mirrorRoot(); got != filepath.Join(homeDir(), "Mirrors") {
		t.Fatalf("tilde expansion got %q", got)
	}
}
