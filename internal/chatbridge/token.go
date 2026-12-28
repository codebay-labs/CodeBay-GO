package chatbridge

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// MinTokenBytes is the minimum accepted bearer token length in bytes.
	MinTokenBytes = 32
	// MaxTokenBytes bounds token file reads and bearer header comparisons.
	MaxTokenBytes = 512
	// minTokenClasses is the minimum number of distinct byte values in a token.
	minTokenClasses = 8
)

var (
	// ErrWeakToken reports a missing, short, or low-diversity token.
	ErrWeakToken = errors.New("token is missing or too weak")
	// ErrTokenFile reports a token file that is not a private regular file.
	ErrTokenFile = errors.New("token file must be a private regular file")
)

// ValidateToken enforces high-entropy bearer token rules without logging it.
func ValidateToken(token string) error {
	if len(token) < MinTokenBytes || len(token) > MaxTokenBytes {
		return ErrWeakToken
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return ErrWeakToken
	}
	seen := make(map[byte]struct{}, 16)
	for i := 0; i < len(token); i++ {
		seen[token[i]] = struct{}{}
	}
	if len(seen) < minTokenClasses {
		return ErrWeakToken
	}
	return nil
}

// GenerateToken returns 256 bits of fresh randomness as a hex bearer token.
func GenerateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// WriteTokenFile generates a token and writes it to path with private mode.
// It refuses to replace an existing file unless force is true.
func WriteTokenFile(path string, force bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("token file path is required")
	}
	if !force {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("token file already exists: %s (use --force to replace)", path)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("inspect token file: %w", err)
		}
	}
	token, err := GenerateToken()
	if err != nil {
		return err
	}
	return writePrivateFile(path, []byte(token+"\n"))
}

func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create token directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".chatbridge-*")
	if err != nil {
		return fmt.Errorf("create token temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("set token file mode: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write token file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close token file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("install token file: %w", err)
	}
	return nil
}

// LoadTokenFile reads and validates a private owner-only token file.
func LoadTokenFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("token file path is required")
	}
	raw, err := readPrivateFile(path, MaxTokenBytes+2)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxTokenBytes+1 {
		return "", ErrWeakToken
	}
	token := strings.TrimSpace(string(raw))
	if err := ValidateToken(token); err != nil {
		return "", err
	}
	return token, nil
}

func readPrivateFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, ErrTokenFile
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%w: mode %o must be 0600", ErrTokenFile, info.Mode().Perm())
	}
	if !tokenOwnedByCurrentUser(info) {
		return nil, fmt.Errorf("%w: owner must be the current user", ErrTokenFile)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open token file: %w", err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, ErrTokenFile
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	return raw, nil
}
