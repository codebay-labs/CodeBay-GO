package launch

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func execFile(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestInstalledUsesPreferredPathsAndEtcShells(t *testing.T) {
	dir := t.TempDir()
	extra := execFile(t, dir, "zsh")
	shellsFile := filepath.Join(dir, "shells")
	body := "# valid login shells\n\n" + extra + "\n" + extra + "\n"
	if err := os.WriteFile(shellsFile, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	catalog := Catalog{
		Machine:    Machine{GOOS: "darwin", Home: dir, Env: Env{}},
		ShellsFile: shellsFile,
	}
	installed := catalog.Installed()
	if len(installed) == 0 {
		t.Fatal("no shells")
	}
	seen := map[string]bool{}
	for _, shell := range installed {
		if seen[shell.Path] {
			t.Errorf("duplicate %q", shell.Path)
		}
		seen[shell.Path] = true
		if shell.Name != filepath.Base(shell.Path) {
			t.Errorf("name %q for %q", shell.Name, shell.Path)
		}
	}
	if !seen[extra] {
		t.Fatalf("%q missing from %+v", extra, installed)
	}
}

func TestResolveFallsBackToLoginShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shells only")
	}
	catalog := Catalog{Machine: Machine{GOOS: runtime.GOOS, Home: "/home/test", Env: Env{"SHELL": "/bin/sh"}}}
	if got := catalog.Resolve("/nope/zsh"); got != "/bin/sh" {
		t.Fatalf("got %q, want the login shell", got)
	}
	// With nothing to fall back to, the answer is still a shell that exists.
	bare := Catalog{Machine: Machine{GOOS: runtime.GOOS, Home: "/home/test", Env: Env{}}}
	if got := bare.Resolve(""); got == "" || !isExecutable(got, runtime.GOOS) {
		t.Fatalf("got %q", got)
	}
}

func TestWindowsShellCandidates(t *testing.T) {
	dir := t.TempDir()
	cmd := filepath.Join(dir, "cmd.EXE")
	if err := os.WriteFile(cmd, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	catalog := Catalog{Machine: Machine{GOOS: "windows", Home: dir, Env: Env{"PATH": dir}}}
	installed := catalog.Installed()
	if len(installed) != 1 || installed[0].Path != cmd {
		t.Fatalf("got %+v, want just cmd", installed)
	}
	if got := catalog.Resolve(""); got != cmd {
		t.Fatalf("Resolve: %q", got)
	}
	if args := catalog.LoginArguments(); args != nil {
		t.Fatalf("windows login arguments %q", args)
	}
	if args := (Catalog{Machine: Machine{GOOS: "darwin"}}).LoginArguments(); len(args) != 1 || args[0] != "-l" {
		t.Fatalf("unix login arguments %q", args)
	}
}
