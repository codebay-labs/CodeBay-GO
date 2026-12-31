package contextlaunch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type launchConfig struct {
	baseDir string
	home    string
}

func (m *launchConfig) overlaysDir() string { return filepath.Join(m.baseDir, "overlays") }

func (m *launchConfig) userHome() string {
	if m.home != "" {
		return m.home
	}
	h, _ := os.UserHomeDir()
	return h
}

func (m *launchConfig) dshHomeDir(extraEnv []string) string {
	if v, ok := envLookup(extraEnv, "DSH_HOME"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if m.home == "" {
		if v := strings.TrimSpace(os.Getenv("DSH_HOME")); v != "" {
			return v
		}
	}
	if home := m.userHome(); home != "" {
		return filepath.Join(home, ".dsh")
	}
	return ""
}

func envLookup(env []string, key string) (string, bool) {
	var val string
	found := false
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && k == key {
			val = v
			found = true
		}
	}
	return val, found
}

func baseEnvOrProcess(base []string) []string {
	if len(base) == 0 {
		return os.Environ()
	}
	return append([]string(nil), base...)
}

func envToMap(env []string) (map[string]string, []string) {
	m := make(map[string]string, len(env))
	order := make([]string, 0, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, exists := m[k]; !exists {
			order = append(order, k)
		}
		m[k] = v
	}
	return m, order
}

func mapToEnv(m map[string]string, order []string) []string {
	seen := make(map[string]bool, len(m))
	out := make([]string, 0, len(m))
	for _, k := range order {
		if v, ok := m[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, k+"="+v)
		}
	}
	var extras []string
	for k := range m {
		if !seen[k] {
			extras = append(extras, k)
		}
	}
	sort.Strings(extras)
	for _, k := range extras {
		out = append(out, k+"="+m[k])
	}
	return out
}

func readJSONMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(stripJSONC(data), &out); err != nil {
		return nil, err
	}
	return out, nil
}
