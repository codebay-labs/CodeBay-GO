package launch

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSearchPathsKeepPATHFirstAndDropDuplicates(t *testing.T) {
	m := Machine{GOOS: "darwin", Home: "/home/test", Env: Env{"PATH": "/usr/bin:/opt/homebrew/bin:"}}
	paths := Resolver{Machine: m}.SearchPaths()
	if paths[0] != "/usr/bin" {
		t.Fatalf("first search path %q, want the inherited PATH", paths[0])
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if path == "" {
			t.Error("empty search path")
		}
		if seen[path] {
			t.Errorf("duplicate %q", path)
		}
		seen[path] = true
	}
	if !seen["/home/test/.local/bin"] || !seen["/usr/local/bin"] {
		t.Errorf("install directories missing: %q", paths)
	}
}

func TestResolveHonoursAbsolutePathAndReportsMissing(t *testing.T) {
	resolver := Resolver{Machine: Machine{GOOS: "darwin", Home: "/home/test", Env: Env{}}}
	path, err := resolver.Resolve("/bin/sh")
	if err != nil || path != "/bin/sh" {
		t.Fatalf("absolute: %q %v", path, err)
	}
	if _, err := resolver.Resolve("/nope/sh"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing absolute: %v", err)
	}
	if _, err := resolver.Resolve("codebay-definitely-not-installed"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing name: %v", err)
	}
	if _, err := resolver.Resolve(""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty name: %v", err)
	}
}

func TestResolveFindsToolsOutsidePATH(t *testing.T) {
	// A login-style minimal PATH still finds the well-known directories.
	resolver := Resolver{Machine: Machine{
		GOOS: "darwin", Home: "/home/test", Env: Env{"PATH": "/nonexistent"},
	}}
	path, err := resolver.Resolve("sh")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if path != "/bin/sh" && path != "/usr/bin/sh" {
		t.Fatalf("got %q", path)
	}
}

func TestWindowsPATHEXT(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude.CMD"), []byte("@echo off"), 0o644); err != nil {
		t.Fatal(err)
	}
	// No execute bit: Windows has no such notion.
	resolver := Resolver{Machine: Machine{
		GOOS: "windows", Home: dir, Env: Env{"PATH": dir, "PATHEXT": ".EXE;.CMD"},
	}}
	path, err := resolver.Resolve("claude")
	if err != nil || path != filepath.Join(dir, "claude.CMD") {
		t.Fatalf("got %q %v", path, err)
	}
	// A PATHEXT that does not list CMD must not match it.
	strict := Resolver{Machine: Machine{
		GOOS: "windows", Home: dir, Env: Env{"PATH": dir, "PATHEXT": ".EXE"},
	}}
	if _, err := strict.Resolve("claude"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PATHEXT filter: %v", err)
	}
	// A name with its own extension is used verbatim.
	if _, err := strict.Resolve("claude.CMD"); err != nil {
		t.Fatalf("explicit extension: %v", err)
	}
}

func TestWindowsInstallDirectories(t *testing.T) {
	m := Machine{GOOS: "windows", Home: "C:/Users/test", Env: Env{
		"LOCALAPPDATA": "C:/Users/test/AppData/Local",
		"APPDATA":      "C:/Users/test/AppData/Roaming",
	}}
	paths := Resolver{Machine: m}.SearchPaths()
	var found bool
	for _, path := range paths {
		if filepath.Base(path) == "npm" {
			found = true
		}
	}
	if !found {
		t.Fatalf("roaming npm directory missing: %q", paths)
	}
}

// TestResolveFindsNodeVersionTools covers pi: fnm's login-shell PATH can name a
// per-shell directory, so the stable installation directory must be searched.
func TestResolveFindsNodeVersionTools(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "share", "fnm", "node-versions", "v24.14.0", "installation", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	tool := filepath.Join(bin, "pi")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := Machine{GOOS: "darwin", Home: home, Env: map[string]string{"PATH": "/usr/bin:/bin"}}
	if got, err := (Resolver{Machine: m}).Resolve("pi"); err != nil || got != tool {
		t.Fatalf("Resolve(pi) = %q, %v; want %q", got, err, tool)
	}
}
