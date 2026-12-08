package app

import (
	"context"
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
	if args[len(args)-2] != p.LocalMirror {
		t.Fatalf("alpha not Mac mirror: %v", args)
	}
	if args[len(args)-1] != "ssh://user@host/srv/proj" {
		t.Fatalf("beta wrong: %v", args)
	}
}

func TestDefaultLocalMirror(t *testing.T) {
	if got := defaultLocalMirror("/Users/u/CodeBayMirrors", "proj"); got != "/Users/u/CodeBayMirrors/proj" {
		t.Fatalf("got %q", got)
	}
}

func TestEnsureMutagenMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := ensureMutagen(context.Background()); err == nil || !strings.Contains(err.Error(), "brew install mutagen-io/mutagen/mutagen") {
		t.Fatalf("want brew guidance, got %v", err)
	}
}
