package ai

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Save writes the key with the file mode the app and the daemon expect, or
// removes the file when the key is empty. The write is atomic: a crash during a
// save leaves the previous key, never half of a new one.
func (s KeyStore) Save(key string) error {
	key = strings.TrimSpace(key)
	directory := filepath.Dir(s.path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	if key == "" {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	temporary, err := os.CreateTemp(directory, ".ai-key-*")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if err := temporary.Chmod(KeyFileMode); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.WriteString(key + "\n"); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(name, s.path)
}
