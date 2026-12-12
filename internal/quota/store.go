package quota

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/paths"
)

const (
	sourcesFileName = "quota-sources.json"
	secretsFileName = "quota-secrets.json"
)

// Store persists user-defined quota sources and their secret tokens separately,
// keeping tokens in a 0600 file rather than settings.json.
type Store struct {
	mu          sync.Mutex
	sourcesPath string
	secretsPath string
}

// NewStore opens the default quota store under paths.DataDir().
func NewStore() *Store {
	return StoreIn(paths.DataDir())
}

// StoreIn opens a quota store inside dir, for tests and custom data dirs.
func StoreIn(dir string) *Store {
	return &Store{
		sourcesPath: filepath.Join(dir, sourcesFileName),
		secretsPath: filepath.Join(dir, secretsFileName),
	}
}

// List returns all saved custom sources with their Secret field left empty.
func (s *Store) List() ([]CustomSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSourcesLocked()
}

// ListWithSecrets returns all saved custom sources populated with their tokens,
// ready for HTTP requests or remote RPC forwarding.
func (s *Store) ListWithSecrets() ([]CustomSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadSourcesLocked()
	if err != nil {
		return nil, err
	}
	secrets := s.loadSecretsLocked()
	for i := range list {
		list[i].Secret = secrets[list[i].ID]
	}
	return list, nil
}

// Secret returns the stored token for one custom source ID.
func (s *Store) Secret(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSecretsLocked()[id]
}

// Save creates or updates a custom source. When secret is non-empty (or
// replaceSecret is true), the secret store is updated too.
func (s *Store) Save(src CustomSource, secret string, replaceSecret bool) (CustomSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src.Name = strings.TrimSpace(src.Name)
	src.BaseURL = strings.TrimRight(strings.TrimSpace(src.BaseURL), "/")
	src.UserID = strings.TrimSpace(src.UserID)
	src.RemoteHost = strings.TrimSpace(src.RemoteHost)
	src.Secret = "" // never persisted in sources file
	if src.Protocol != KindNewAPI && src.Protocol != KindAPIKey {
		src.Protocol = KindNewAPI
	}
	if src.Name == "" {
		return CustomSource{}, errors.New("name is required")
	}
	if src.BaseURL == "" {
		return CustomSource{}, errors.New("base URL is required")
	}
	if src.ID == "" {
		src.ID = newSourceID()
	}

	list, err := s.loadSourcesLocked()
	if err != nil {
		return CustomSource{}, err
	}
	replaced := false
	for i := range list {
		if list[i].ID == src.ID {
			list[i] = src
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, src)
	}
	if err := s.writeJSONLocked(s.sourcesPath, list, 0o644); err != nil {
		return CustomSource{}, err
	}
	if replaceSecret || strings.TrimSpace(secret) != "" {
		secrets := s.loadSecretsLocked()
		trimmed := strings.TrimSpace(secret)
		if trimmed == "" {
			delete(secrets, src.ID)
		} else {
			secrets[src.ID] = trimmed
		}
		if err := s.writeJSONLocked(s.secretsPath, secrets, 0o600); err != nil {
			return CustomSource{}, err
		}
	}
	return src, nil
}

// Delete removes one custom source and its stored secret.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.loadSourcesLocked()
	if err != nil {
		return err
	}
	out := make([]CustomSource, 0, len(list))
	for _, item := range list {
		if item.ID != id {
			out = append(out, item)
		}
	}
	if err := s.writeJSONLocked(s.sourcesPath, out, 0o644); err != nil {
		return err
	}
	secrets := s.loadSecretsLocked()
	if _, ok := secrets[id]; ok {
		delete(secrets, id)
		_ = s.writeJSONLocked(s.secretsPath, secrets, 0o600)
	}
	return nil
}

func (s *Store) loadSourcesLocked() ([]CustomSource, error) {
	raw, err := os.ReadFile(s.sourcesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var list []CustomSource
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Secret = ""
	}
	return list, nil
}

func (s *Store) loadSecretsLocked() map[string]string {
	raw, err := os.ReadFile(s.secretsPath)
	if err != nil {
		return map[string]string{}
	}
	var out map[string]string
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]string{}
	}
	return out
}

func (s *Store) writeJSONLocked(path string, v any, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, perm); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func newSourceID() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return "src-" + hex.EncodeToString(buf[:])
}
