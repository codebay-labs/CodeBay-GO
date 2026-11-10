package dshembed

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManagerSessionURL(t *testing.T) {
	m := New(Options{Home: t.TempDir(), Logf: t.Logf})
	if got := m.SessionURL("abc"); got != "" {
		t.Fatalf("SessionURL before Ensure = %q, want empty", got)
	}

	m.endpoint = &Endpoint{Origin: "http://127.0.0.1:4321"}
	const sessionID = "a b/c?d=1&e#f"
	got := m.SessionURL(sessionID)
	want := "http://127.0.0.1:4321/?embed=1&session=" + url.QueryEscape(sessionID)
	if got != want {
		t.Fatalf("SessionURL(%q) = %q, want %q", sessionID, got, want)
	}
	if !strings.Contains(got, "?embed=1&session=") {
		t.Fatalf("embed query is missing from %q", got)
	}
	if strings.Contains(got, " ") || strings.Contains(got, "#") {
		t.Fatalf("session id is not escaped: %q", got)
	}
}

func TestManagerProfileDir(t *testing.T) {
	t.Run("explicit options", func(t *testing.T) {
		m := New(Options{Home: "/tmp/dsh-home", Profile: "other"})
		want := filepath.Join("/tmp/dsh-home", "profiles", "other")
		if got := m.ProfileDir(); got != want {
			t.Fatalf("ProfileDir() = %q, want %q", got, want)
		}
	})

	t.Run("default profile name", func(t *testing.T) {
		m := New(Options{Home: "/tmp/dsh-home"})
		want := filepath.Join("/tmp/dsh-home", "profiles", "codebay")
		if got := m.ProfileDir(); got != want {
			t.Fatalf("ProfileDir() = %q, want %q", got, want)
		}
	})

	t.Run("home from the environment", func(t *testing.T) {
		t.Setenv("DSH_HOME", "/tmp/dsh-env-home")
		m := New(Options{})
		want := filepath.Join("/tmp/dsh-env-home", "profiles", "codebay")
		if got := m.ProfileDir(); got != want {
			t.Fatalf("ProfileDir() = %q, want %q", got, want)
		}
	})

	t.Run("home falls back to ~/.dsh", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("UserHomeDir reads USERPROFILE on Windows")
		}
		fakeHome := t.TempDir()
		t.Setenv("DSH_HOME", "")
		t.Setenv("HOME", fakeHome)
		m := New(Options{})
		want := filepath.Join(fakeHome, ".dsh", "profiles", "codebay")
		if got := m.ProfileDir(); got != want {
			t.Fatalf("ProfileDir() = %q, want %q", got, want)
		}
	})
}

func TestManagerAvailable(t *testing.T) {
	t.Run("unresolvable executable", func(t *testing.T) {
		m := New(Options{Executable: filepath.Join(t.TempDir(), "definitely-not-dsh")})
		if m.Available() {
			t.Fatal("Available() = true for a missing executable")
		}
	})

	t.Run("executable file", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), "dsh")
		if err := os.WriteFile(name, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		m := New(Options{Executable: name})
		if !m.Available() {
			t.Fatal("Available() = false for an executable file")
		}
	})
}

func TestTailBuffer(t *testing.T) {
	buf := newTailBuffer(8)
	if _, err := buf.Write([]byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "23456789" {
		t.Fatalf("tailBuffer.String() = %q, want %q", got, "23456789")
	}
	if _, err := buf.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	// The buffer keeps exactly the last size bytes: "23456789"+"abc" drops the
	// oldest three bytes.
	if got := buf.String(); got != "56789abc" {
		t.Fatalf("tailBuffer.String() = %q, want %q", got, "56789abc")
	}
}
