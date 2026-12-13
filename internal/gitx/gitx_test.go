package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A lookup that quietly finds the wrong git, or a read that hangs on a pipe, is
// invisible until it is a user's broken panel.

func TestLocatePrefersTheConfiguredPath(t *testing.T) {
	path, err := Locate(LocateOptions{
		Configured: "/custom/git",
		GOOS:       "darwin",
		Look:       fakeLook("/custom/git", "/usr/bin/git"),
	})
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if path != "/custom/git" {
		t.Errorf("path = %q, want the configured one", path)
	}
}

func TestLocateFallsThroughAMissingConfiguredPath(t *testing.T) {
	// A configured path that has gone missing must not disable git for the app.
	path, err := Locate(LocateOptions{
		Configured: "/gone/git",
		GOOS:       "darwin",
		Look:       fakeLook("/usr/bin/git"),
	})
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if path != "/usr/bin/git" {
		t.Errorf("path = %q", path)
	}
}

func TestLocateOrderPerPlatform(t *testing.T) {
	tests := []struct {
		name    string
		goos    string
		env     map[string]string
		present []string
		want    string
	}{
		{name: "darwin homebrew first", goos: "darwin",
			present: []string{"/usr/bin/git", "/opt/homebrew/bin/git"},
			want:    "/opt/homebrew/bin/git"},
		{name: "darwin system", goos: "darwin",
			present: []string{"/usr/bin/git"}, want: "/usr/bin/git"},
		{name: "linux local first", goos: "linux",
			present: []string{"/usr/bin/git", "/usr/local/bin/git"},
			want:    "/usr/local/bin/git"},
		{name: "windows program files", goos: "windows",
			env:     map[string]string{"PROGRAMFILES": "C:\\Program Files"},
			present: []string{"C:\\Program Files\\Git\\cmd\\git.exe"},
			want:    "C:\\Program Files\\Git\\cmd\\git.exe"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env
			if env == nil {
				env = map[string]string{}
			}
			path, err := Locate(LocateOptions{
				GOOS: tc.goos, Env: env, Look: fakeLook(tc.present...),
			})
			if err != nil {
				t.Fatalf("locate: %v", err)
			}
			if path != tc.want {
				t.Errorf("path = %q, want %q", path, tc.want)
			}
		})
	}
}

func TestLocateSearchesPathInOrder(t *testing.T) {
	// A GUI process often has a minimal PATH, so install directories come first —
	// but PATH is still walked, in its own order, when they are empty.
	path, err := Locate(LocateOptions{
		GOOS: "linux", Env: map[string]string{"PATH": "/one:/two:/one"},
		Look: fakeLook("/two/git"),
	})
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if path != "/two/git" {
		t.Errorf("path = %q", path)
	}
}

func TestLocateWindowsUsesPATHEXT(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		look string
	}{
		{name: "declared", env: map[string]string{"PATH": "C:\\tools", "PATHEXT": ".COM;.EXE;.CMD"},
			look: "C:\\tools\\git.cmd"},
		{name: "default", env: map[string]string{"PATH": "C:\\tools"},
			look: "C:\\tools\\git.exe"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path, err := Locate(LocateOptions{
				GOOS: "windows", Env: tc.env, Look: fakeLook(tc.look),
			})
			if err != nil {
				t.Fatalf("locate: %v", err)
			}
			if path != tc.look {
				t.Errorf("path = %q, want %q", path, tc.look)
			}
		})
	}
}

func TestLocateMissing(t *testing.T) {
	_, err := Locate(LocateOptions{GOOS: "darwin", Look: fakeLook()})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestTierTimeouts(t *testing.T) {
	if TierQuick.Timeout() >= TierRead.Timeout() {
		t.Error("a quick read is not quicker than a working-tree read")
	}
	if TierRead.Timeout() >= TierPatch.Timeout() {
		t.Error("a working-tree read is not quicker than a patch")
	}
}

func TestFailureTextPrefersStderr(t *testing.T) {
	output := Output{Status: 128, Stdout: "on stdout", Stderr: "fatal: not a repository"}
	if got := output.FailureText(); got != "fatal: not a repository" {
		t.Errorf("text = %q", got)
	}
	if got := (Output{Status: 1, Stdout: "  on stdout  "}).FailureText(); got != "on stdout" {
		t.Errorf("fallback = %q", got)
	}
	if got := (Output{Status: 3}).FailureText(); got != "git exited with status 3" {
		t.Errorf("last resort = %q", got)
	}
}

func TestRunMissingExecutable(t *testing.T) {
	if _, err := (Runner{}).Run(context.Background(), Options{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestRunCapturesBothStreams(t *testing.T) {
	runner := Runner{Executable: fakeGit(t, "printf 'out'; printf 'err' >&2; exit 7")}
	output, err := runner.Run(context.Background(), Options{})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if output.Stdout != "out" || output.Stderr != "err" {
		t.Errorf("streams = %q / %q", output.Stdout, output.Stderr)
	}
	if output.Status != 7 {
		t.Errorf("status = %d, want 7", output.Status)
	}
}

func TestRunLimitKillsTheProcess(t *testing.T) {
	started := time.Now()
	runner := Runner{Executable: fakeGit(t, "while :; do printf 'xxxxxxxxxxxxxxxx'; done")}
	output, err := runner.Run(context.Background(),
		Options{Limit: 4096, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Error("the read did not stop at its ceiling")
	}
	if !output.Truncated {
		t.Error("truncated = false")
	}
	if len(output.Stdout) > 8192 {
		t.Errorf("kept %d bytes past a 4096 ceiling", len(output.Stdout))
	}
}

func TestRunKeepsStdoutBelowTheLimit(t *testing.T) {
	runner := Runner{Executable: fakeGit(t, "printf 'small answer'")}
	output, err := runner.Run(context.Background(), Options{Limit: 1024})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if output.Truncated || output.Stdout != "small answer" {
		t.Errorf("truncated = %v stdout = %q", output.Truncated, output.Stdout)
	}
}

func TestRunTimesOut(t *testing.T) {
	started := time.Now()
	runner := Runner{Executable: fakeGit(t, "sleep 30")}
	_, err := runner.Run(context.Background(), Options{Timeout: 200 * time.Millisecond})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if time.Since(started) > 5*time.Second {
		t.Error("the timeout did not stop the process")
	}
}

func TestRunDrainsALargeAnswer(t *testing.T) {
	// A command whose output fills a pipe buffer deadlocks against Wait unless both
	// streams are read concurrently.
	answer := "i=0; while [ $i -lt 20000 ]; do printf 'line %s\\n' $i; i=$((i+1)); done"
	runner := Runner{Executable: fakeGit(t, answer)}
	output, err := runner.Run(context.Background(), Options{Timeout: 20 * time.Second})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if lines := strings.Count(output.Stdout, "\n"); lines != 20000 {
		t.Errorf("lines = %d, want 20000", lines)
	}
}

func TestQueryReportsANonZeroExitAsAStatus(t *testing.T) {
	// git refusing is an answer some callers have to read, so it is a status
	// rather than an error; the words travel with it.
	runner := Runner{Executable: fakeGit(t, "printf 'fatal: nope' >&2; exit 128")}
	output, err := runner.Query(context.Background(), "", TierQuick, "status")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if output.Status != 128 {
		t.Errorf("status = %d, want 128", output.Status)
	}
	if !strings.Contains(output.FailureText(), "fatal: nope") {
		t.Errorf("failure text = %q, want git's own words", output.FailureText())
	}
}

func TestQueryPassesTheReadFlags(t *testing.T) {
	// -C carries the directory, so the child keeps our own working directory, and
	// the read flags sit between it and the caller's words.
	runner := Runner{Executable: fakeGit(t, "printf '%s' \"$*\"")}
	output, err := runner.Query(context.Background(), "/repo", TierQuick, "status")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	want := "-C /repo -c core.quotePath=false --no-optional-locks status"
	if output.Stdout != want {
		t.Errorf("args = %q, want %q", output.Stdout, want)
	}
}

func TestQueryLimitedBoundsStdout(t *testing.T) {
	runner := Runner{Executable: fakeGit(t, "while :; do printf 'xxxxxxxxxxxxxxxx'; done")}
	output, err := runner.QueryLimited(context.Background(), "", TierQuick, 2048)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !output.Truncated {
		t.Error("truncated = false")
	}
}

func TestArgumentsOrder(t *testing.T) {
	args := arguments(Options{Dir: "/repo", Args: []string{"status"}, ReadOnly: true})
	want := []string{"-C", "/repo", "-c", "core.quotePath=false", "--no-optional-locks", "status"}
	if !equalArgs(args, want) {
		t.Fatalf("args = %v, want %v", args, want)
	}
	// Without ReadOnly the flags are absent: a command that has to write cannot
	// carry them.
	if extra := arguments(Options{Dir: "/repo", Args: []string{"status"}}); len(extra) != 3 {
		t.Errorf("args = %v, want just -C and the command", extra)
	}
}

func TestGitEnvForcesTerminalPromptOff(t *testing.T) {
	env := gitEnv([]string{"PATH=/bin", "GIT_TERMINAL_PROMPT=1"})
	found := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, "GIT_TERMINAL_PROMPT=") {
			if found != "" {
				t.Fatalf("duplicate GIT_TERMINAL_PROMPT entries: %v", env)
			}
			found = entry
		}
	}
	if found != "GIT_TERMINAL_PROMPT=0" {
		t.Errorf("entry = %q, want GIT_TERMINAL_PROMPT=0", found)
	}
}

// git only folds non-ASCII case in a UTF-8 locale, so a desktop launch with no
// locale must still get one; a locale the user already set is left alone.
func TestGitEnvForcesUTF8Locale(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"no locale", []string{"PATH=/bin"}, "LC_ALL=C.UTF-8"},
		{"C locale", []string{"LC_ALL=C"}, "LC_ALL=C.UTF-8"},
		{"latin1", []string{"LANG=en_US.ISO8859-1"}, "LC_ALL=C.UTF-8"},
		{"utf8 lang", []string{"LANG=zh_CN.UTF-8"}, ""},
		{"utf8 ctype", []string{"LANG=C", "LC_CTYPE=en_US.UTF-8"}, ""},
		{"LC_ALL beats ctype", []string{"LC_CTYPE=en_US.UTF-8", "LC_ALL=C"}, "LC_ALL=C.UTF-8"},
		{"empty is unset", []string{"LC_CTYPE=en_US.UTF-8", "LC_ALL="}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			for _, entry := range gitEnv(tc.env) {
				if entry == "LC_ALL=C.UTF-8" {
					got = entry
				}
			}
			if got != tc.want {
				t.Fatalf("LC_ALL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCommandName(t *testing.T) {
	if got := commandName([]string{"status", "--porcelain=v2"}); got != "status" {
		t.Errorf("name = %q", got)
	}
	if got := commandName(nil); got != "git" {
		t.Errorf("name = %q", got)
	}
}

func TestRunEnvLayersCallerLast(t *testing.T) {
	// The call site's environment wins over the runner's, and the forced prompt
	// setting still wins over both: an inherited GIT_TERMINAL_PROMPT=1 cannot turn
	// a background command into a question nobody can answer.
	runner := Runner{
		Executable: fakeGit(t,
			`printf '%s|%s|%s' "$CODEBAY_LAYER" "$CODEBAY_KEPT" "$GIT_TERMINAL_PROMPT"`),
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			"CODEBAY_LAYER=runner",
			"CODEBAY_KEPT=runner",
			"GIT_TERMINAL_PROMPT=1",
		},
	}
	output, err := runner.Run(context.Background(), Options{
		Env: []string{"CODEBAY_LAYER=caller", "GIT_TERMINAL_PROMPT=1"},
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if output.Stdout != "caller|runner|0" {
		t.Errorf("env = %q, want the caller's value, the runner's kept value, prompt off",
			output.Stdout)
	}
}

func TestGitEnvMergesLayersByKey(t *testing.T) {
	env := gitEnv(
		[]string{"PATH=/bin", "SHARED=runner", "GIT_TERMINAL_PROMPT=1"},
		[]string{"SHARED=caller", "ONLY_CALLER=1"},
	)
	seen := make(map[string]string, len(env))
	counts := make(map[string]int, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("entry without '=': %q", entry)
		}
		seen[key] = value
		counts[key]++
	}
	if counts["SHARED"] != 1 || seen["SHARED"] != "caller" {
		t.Errorf("SHARED = %q (x%d), want one caller value", seen["SHARED"], counts["SHARED"])
	}
	if seen["PATH"] != "/bin" || seen["ONLY_CALLER"] != "1" {
		t.Errorf("other layers were not merged: %v", env)
	}
	if seen["GIT_TERMINAL_PROMPT"] != "0" || counts["GIT_TERMINAL_PROMPT"] != 1 {
		t.Errorf("prompt entry = %q (x%d), want exactly 0", seen["GIT_TERMINAL_PROMPT"],
			counts["GIT_TERMINAL_PROMPT"])
	}
}

// fakeLook reports the given paths as executable files.
func fakeLook(present ...string) func(string) bool {
	set := make(map[string]bool, len(present))
	for _, path := range present {
		set[path] = true
	}
	return func(path string) bool { return set[path] }
}

// fakeGit writes a shell script standing in for git, so the runner is exercised
// without a repository.
func fakeGit(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in executable is a shell script")
	}
	path := filepath.Join(t.TempDir(), "fake-git")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func equalArgs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}
