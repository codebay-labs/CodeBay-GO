package contextlaunch

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// wrapCodexLoopbackProvider uses the ACP adapter's session-scoped CODEX_CONFIG
// override for an explicitly selected, local HTTP Responses provider. The
// original TOML and authentication mode remain untouched. Unlike the HTTPS
// CONNECT path, loopback HTTP is intentionally routed through a direct binding.
func wrapCodexLoopbackProvider(cwd string, argv, env []string, envMap map[string]string, wrap func(string, string) (string, error)) (bool, error) {
	cfg, _, home, _, ok := readCodexLaunchConfig(cwd, argv, env)
	if !ok || cfg.Provider == "" || cfg.Provider == "openai" || cfg.OpenAIBaseURL != "" || strings.TrimSpace(envMap["OPENAI_BASE_URL"]) != "" {
		return false, nil
	}
	provider := cfg.Provider
	for _, r := range provider {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false, nil
		}
	}
	if selected := strings.TrimSpace(envMap["MODEL_PROVIDER"]); selected != "" && selected != provider {
		return false, nil
	}
	raw := strings.TrimSpace(cfg.Providers[provider].BaseURL)
	if !safeCodexLoopback(raw) {
		return false, nil
	}
	var config map[string]any
	if text := strings.TrimSpace(envMap["CODEX_CONFIG"]); text != "" {
		if json.Unmarshal([]byte(text), &config) != nil || config == nil {
			return false, nil
		}
		for k, v := range config {
			if k == "model_provider" && v != provider {
				return false, nil
			}
			if k == "model_providers" || strings.HasPrefix(k, "model_providers.") || k == "openai_base_url" || k == "chatgpt_base_url" {
				return false, nil
			}
		}
	} else {
		config = map[string]any{}
	}
	// The adapter supplies a complete provider table to app-server startup, so
	// copying only base_url would drop required metadata or env-key auth. Decode
	// exactly that table, allow only fields whose semantics need no secrets copied.
	data, err := readBudgetFile(filepath.Join(home, "config.toml"), 256<<10)
	if err != nil {
		return false, nil
	}
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return false, nil
	}
	providers, ok := doc["model_providers"].(map[string]any)
	if !ok {
		return false, nil
	}
	def, ok := providers[provider].(map[string]any)
	if !ok {
		return false, nil
	}
	if def["base_url"] != raw || def["wire_api"] != "responses" {
		return false, nil
	}
	if auth, exists := def["requires_openai_auth"]; exists && auth != false {
		return false, nil
	}
	if name, ok := def["name"].(string); !ok || strings.TrimSpace(name) == "" {
		return false, nil
	}
	for k, v := range def {
		// Literal bearer tokens/headers and unknown options are not copied into
		// CODEX_CONFIG (the adapter may log this variable). Refuse rather than
		// silently drop any configured authentication or transport semantics.
		switch k {
		case "name", "base_url", "env_key", "wire_api":
			if _, ok := v.(string); !ok {
				return false, nil
			}
		case "requires_openai_auth", "supports_websockets":
			if _, ok := v.(bool); !ok {
				return false, nil
			}
		case "request_max_retries", "stream_max_retries", "stream_idle_timeout_ms":
			if _, ok := v.(int64); !ok {
				return false, nil
			}
		case "env_http_headers":
			headers, ok := v.(map[string]any)
			if !ok {
				return false, nil
			}
			for _, ref := range headers {
				if name, ok := ref.(string); !ok || !validEnvReference(name) {
					return false, nil
				}
			}
		default:
			return false, nil
		}
	}
	if ref, ok := def["env_key"].(string); ok && !validEnvReference(ref) {
		return false, nil
	}
	wrapped, err := wrap(raw, "openai")
	if err != nil {
		return false, fmt.Errorf("bind codex loopback provider: %w", err)
	}
	def["base_url"] = wrapped
	config["model_provider"] = provider
	config["model_providers"] = map[string]any{provider: def}
	encoded, err := json.Marshal(config)
	if err != nil {
		return false, fmt.Errorf("encode codex loopback provider override: %w", err)
	}
	envMap["CODEX_CONFIG"] = string(encoded)
	return true, nil
}

func validEnvReference(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r == '_' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// Only literal IP loopback or the standard localhost name, with conventional
// API paths, may be wrapped. No URL userinfo/query/fragment or arbitrary
// private-network hosts are accepted, including encoded credential paths.
func safeCodexLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || strings.ContainsAny(raw, "\r\n\x00") {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return false
	}
	switch u.Path {
	case "", "/", "/v1", "/v1/":
		return true
	default:
		return false
	}
}
