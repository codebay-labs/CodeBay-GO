package gitx

import (
	"errors"
	"slices"
	"testing"
)

func TestRemoteReadArgumentsRejectMutationAndOptionInjection(t *testing.T) {
	denied := [][]string{
		{"config", "user.name", "changed"}, {"-c", "alias.status=!touch /tmp/example", "status"},
		{"checkout", "HEAD"}, {"branch", "-D", "main"}, {"branch", "new"}, {"worktree", "add", "/tmp/w"},
		{"remote", "add", "origin", "example"}, {"stash", "pop"}, {"log", "--output=/tmp/unsafe"},
		{"show", "--ext-diff", "HEAD"}, {"rev-parse", "--verify", "--quiet", "--git-dir"},
		{"diff", "--no-index", "--", "/dev/null", "/outside/secret"},
		{"diff", "--", "../secret"}, {"diff", "--", "a/../../secret"},
		{"log", "--format=%H", "--", "/outside"}, {"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--unknown"},
		{"log", "--max-count=999999999"}, {"diff", "-U999999999"},
	}
	for _, args := range denied {
		if _, err := RemoteReadArguments(Options{Dir: "/repo", Args: args, ReadOnly: true}); !errors.Is(err, ErrUnsafeRemoteRead) {
			t.Errorf("accepted %q: %v", args, err)
		}
	}
	for _, opt := range []Options{{Dir: "relative", Args: []string{"remote", "-v"}, ReadOnly: true}, {Dir: "/repo", Args: []string{"remote", "-v"}}, {Dir: "/repo", Args: []string{"remote", "-v"}, ReadOnly: true, Env: []string{"GIT_DIR=/other"}}} {
		if _, err := RemoteReadArguments(opt); !errors.Is(err, ErrUnsafeRemoteRead) {
			t.Errorf("accepted %+v", opt)
		}
	}
	args, err := RemoteReadArguments(Options{Dir: "/repo with 'quotes'", Args: []string{"diff", "--", "weird [name].txt"}, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--literal-pathspecs", "--no-optional-locks", "--no-ext-diff", "--no-textconv", "core.fsmonitor=false", "protocol.allow=never"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %q", flag)
		}
	}
	if !slices.Contains(args, "/repo with 'quotes'") || !slices.Contains(args, "weird [name].txt") {
		t.Fatal("argv boundaries lost")
	}
}
