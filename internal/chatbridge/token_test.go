package chatbridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenValidation(t *testing.T) {
	if err := ValidateToken(testToken); err != nil {
		t.Fatalf("testToken rejected: %v", err)
	}
	for _, weak := range []string{
		"",
		strings.Repeat("a", 64),
		"short-token",
		"0123456789abcdef",
		"01234567",
		strings.Repeat("0123456789abcdef", 4)[:31],
		testToken + " ",
		testToken + "\n",
		testToken + "\t",
		"valid-token-with-space 0123456789abcdef",
	} {
		if err := ValidateToken(weak); !errors.Is(err, ErrWeakToken) {
			t.Fatalf("ValidateToken(%q) = %v, want ErrWeakToken", weak, err)
		}
	}
}

func TestWriteAndLoadTokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chatbridge.token")
	if err := WriteTokenFile(path, false); err != nil {
		t.Fatalf("WriteTokenFile: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	token, err := LoadTokenFile(path)
	if err != nil {
		t.Fatalf("LoadTokenFile: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("token length = %d, want 64", len(token))
	}
	if err := ValidateToken(token); err != nil {
		t.Fatalf("generated token rejected: %v", err)
	}

	if err := WriteTokenFile(path, false); err == nil {
		t.Fatal("expected refusal to overwrite existing token")
	}
	if err := WriteTokenFile(path, true); err != nil {
		t.Fatalf("WriteTokenFile force: %v", err)
	}
	rotated, err := LoadTokenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if rotated == token {
		t.Fatal("token did not change after rotation")
	}
	// File permission must stay private after rotation.
	info, err = os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("rotated mode = %o, want 600", info.Mode().Perm())
	}
}

func TestLoadTokenFileRejectsUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := os.WriteFile(path, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokenFile(path); err != nil {
		t.Fatalf("baseline load: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokenFile(path); !errors.Is(err, ErrTokenFile) {
		t.Fatalf("world-readable token err = %v, want ErrTokenFile", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("weak\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokenFile(path); !errors.Is(err, ErrWeakToken) {
		t.Fatalf("weak token err = %v, want ErrWeakToken", err)
	}
	// Symlinks are rejected even when pointing at a private token file.
	good := filepath.Join(dir, "good")
	if err := os.WriteFile(good, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokenFile(link); !errors.Is(err, ErrTokenFile) {
		t.Fatalf("symlink err = %v, want ErrTokenFile", err)
	}
	if _, err := LoadTokenFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected missing token file error")
	}
	if _, err := LoadTokenFile(""); err == nil {
		t.Fatal("expected empty token path error")
	}
}

func TestGenerateTokenDistinct(t *testing.T) {
	a, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) != 64 || len(b) != 64 {
		t.Fatalf("tokens a=%d b=%d equal=%v", len(a), len(b), a == b)
	}
}

func TestNewServerRejectsWeakToken(t *testing.T) {
	backend := newFakeBackend()
	for _, token := range []string{"", "short", strings.Repeat("a", 64)} {
		if _, err := NewServer(Config{Backend: backend, Token: token}); !errors.Is(err, ErrWeakToken) {
			t.Fatalf("NewServer token %q err = %v, want ErrWeakToken", token, err)
		}
	}
	if _, err := NewServer(Config{Token: testToken}); err == nil {
		t.Fatal("expected missing backend error")
	}
}
