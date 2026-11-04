package ai

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/paths"
)

// KeyFileName is the file under DataDir the API key is read from.
const KeyFileName = "ai-key"

// KeyFileMode is the mode the key file carries: 0600, in a directory only its
// owner can reach. Load does not adjust it; writing is the client's job.
const KeyFileMode os.FileMode = 0o600

// KeyStore reads the API key at DataDir()/ai-key.
type KeyStore struct {
	path string
}

// NewKeyStore points at the key file the app and the daemon share.
func NewKeyStore() KeyStore { return KeyStoreIn(paths.DataDir()) }

// KeyStoreIn points at a key file in an arbitrary directory, for tests and for a
// caller with its own data directory.
func KeyStoreIn(directory string) KeyStore {
	return KeyStore{path: filepath.Join(directory, KeyFileName)}
}

// Path is the file this store reads.
func (s KeyStore) Path() string { return s.path }

// Load returns the trimmed key, or "" when there is none. A missing, unreadable
// or non-UTF-8 file is the same answer: the caller can only ask for a key.
func (s KeyStore) Load() string {
	data, err := os.ReadFile(s.path)
	if err != nil || !utf8.Valid(data) {
		return ""
	}
	return strings.TrimSpace(string(data))
}
