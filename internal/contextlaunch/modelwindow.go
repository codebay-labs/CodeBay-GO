package contextlaunch

import (
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const maxKnownContextWindow = 1 << 30

// CodexModelWindow is the executor's known effective model budget, not the
// cumulative amount of history the context engine can maintain.
type CodexModelWindow struct {
	Model     string
	Window    int
	MaxOutput int
}

type codexWindowConfig struct {
	Model          string `toml:"model"`
	Provider       string `toml:"model_provider"`
	Profile        string `toml:"profile"`
	Catalog        string `toml:"model_catalog_json"`
	Window         int    `toml:"model_context_window"`
	MaxOutput      int    `toml:"model_max_output_tokens"`
	OpenAIBaseURL  string `toml:"openai_base_url"`
	ChatGPTBaseURL string `toml:"chatgpt_base_url"`
	Providers      map[string]struct {
		BaseURL string `toml:"base_url"`
	} `toml:"model_providers"`
}

type codexCatalogModel struct {
	Slug             string `json:"slug"`
	ContextWindow    int    `json:"context_window"`
	MaxContextWindow int    `json:"max_context_window"`
	EffectivePercent *int   `json:"effective_context_window_percent"`
	MaxOutput        int    `json:"max_output_tokens"`
}

// CodexWindowCatalog contains only non-sensitive, provider-scoped model
// metadata. It never reads auth.json or writes the user's Codex home.
type CodexWindowCatalog struct {
	cfg    codexWindowConfig
	models map[string]codexCatalogModel
}

// CodexModelName accepts the ACP canonical JSON string or a bare model id.
// Composite provider/model options deliberately don't share an official
// model's budget just because they have the same slug.
func CodexModelName(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "\"") {
		var decoded string
		if json.Unmarshal([]byte(value), &decoded) != nil {
			return ""
		}
		value = decoded
	}
	if value == "" || len(value) > 128 {
		return ""
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return ""
		}
	}
	return value
}

func readBudgetFile(path string, max int64) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > max {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, os.ErrInvalid
	}
	return b, nil
}

func fileAbsent(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

// readCodexLaunchConfig uses only config layers whose precedence is known.
// The lifecycle is scoped to this process; do not resolve a config on a
// different host or read dotenv/auth credentials to infer the model provider.
func readCodexLaunchConfig(cwd string, argv, baseEnv []string) (codexWindowConfig, toml.MetaData, string, map[string]string, bool) {
	fail := func() (codexWindowConfig, toml.MetaData, string, map[string]string, bool) {
		return codexWindowConfig{}, toml.MetaData{}, "", nil, false
	}
	env := baseEnvOrProcess(baseEnv)
	envMap, _ := envToMap(env)
	for _, key := range []string{"CHATGPT_BASE_URL", "CODEX_MODEL", "CODEX_MODEL_PROVIDER"} {
		if strings.TrimSpace(envMap[key]) != "" {
			return fail()
		}
	}
	if len(argv) == 0 {
		return fail()
	}
	for _, arg := range argv[1:] {
		// The ACP adapter's argument forwarding depends on its version.
		// An explicit override/profile must not be mistaken for base config.
		if arg == "-c" || arg == "-p" || arg == "-m" || arg == "--oss" || arg == "--" ||
			arg == "--profile" || arg == "--config" || arg == "--model" || arg == "--local-provider" || arg == "--remote" ||
			strings.HasPrefix(arg, "-c=") || strings.HasPrefix(arg, "-p=") || strings.HasPrefix(arg, "-m=") ||
			strings.HasPrefix(arg, "--config=") || strings.HasPrefix(arg, "--profile=") || strings.HasPrefix(arg, "--model=") ||
			strings.HasPrefix(arg, "--local-provider=") || strings.HasPrefix(arg, "--remote=") {
			return fail()
		}
	}
	home := strings.TrimSpace(envMap["CODEX_HOME"])
	if home == "" {
		base := strings.TrimSpace(envMap["HOME"])
		if base == "" {
			base = strings.TrimSpace(envMap["USERPROFILE"])
		}
		if !filepath.IsAbs(base) {
			return fail()
		}
		home = filepath.Join(base, ".codex")
	}
	if !filepath.IsAbs(home) || !filepath.IsAbs(cwd) {
		return fail()
	}
	home = filepath.Clean(home)
	cfgPath := filepath.Join(home, "config.toml")
	if !fileAbsent(filepath.Join(home, ".env")) {
		return fail()
	}
	for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
		project := filepath.Join(dir, ".codex", "config.toml")
		if project != cfgPath && !fileAbsent(project) {
			return fail()
		}
		if parent := filepath.Dir(dir); parent == dir {
			break
		}
	}
	cfg := codexWindowConfig{}
	var md toml.MetaData
	if raw, err := readBudgetFile(cfgPath, 256<<10); err == nil {
		decoded, err := toml.Decode(string(raw), &cfg)
		if err != nil {
			return fail()
		}
		md = decoded
	} else if !os.IsNotExist(err) {
		return fail()
	}
	if cfg.Profile != "" || md.IsDefined("models", "new_thread") {
		return fail()
	}
	return cfg, md, home, envMap, true
}

// ReadCodexWindowCatalog resolves the model catalog on the executing host.
// Ambiguous profile/CLI/project config, a custom provider, or invalid metadata
// leaves the route observe-only until the agent reports its actual window.
func ReadCodexWindowCatalog(cwd string, argv, baseEnv []string) *CodexWindowCatalog {
	cfg, md, home, envMap, ok := readCodexLaunchConfig(cwd, argv, baseEnv)
	if !ok || strings.TrimSpace(envMap["OPENAI_BASE_URL"]) != "" ||
		md.IsDefined("model_providers", "openai") || md.IsDefined("openai_base_url") ||
		md.IsDefined("chatgpt_base_url") || (cfg.Provider != "" && cfg.Provider != "openai") {
		return nil
	}

	if cfg.Window < 0 || cfg.Window > maxKnownContextWindow || cfg.MaxOutput < 0 || cfg.MaxOutput > maxKnownContextWindow {
		return nil
	}
	catalog := filepath.Join(home, "models_cache.json")
	if cfg.Catalog != "" {
		// A relative path's base can vary by Codex configuration layer.
		if !filepath.IsAbs(cfg.Catalog) {
			return nil
		}
		catalog = cfg.Catalog
	}
	raw, err := readBudgetFile(catalog, 8<<20)
	if err != nil {
		return nil
	}
	var parsed struct {
		Models []codexCatalogModel `json:"models"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return nil
	}
	models := make(map[string]codexCatalogModel, len(parsed.Models))
	invalid := make(map[string]bool)
	for _, entry := range parsed.Models {
		name := CodexModelName(entry.Slug)
		if name == "" || name != entry.Slug || invalid[name] {
			continue
		}
		if _, dup := models[name]; dup {
			delete(models, name)
			invalid[name] = true
			continue
		}
		models[name] = entry
	}
	if len(models) == 0 {
		return nil
	}
	return &CodexWindowCatalog{cfg: cfg, models: models}
}

func (c *CodexWindowCatalog) Resolve(model string) CodexModelWindow {
	if c == nil {
		return CodexModelWindow{}
	}
	if strings.TrimSpace(model) == "" {
		model = c.cfg.Model
	}
	name := CodexModelName(model)
	entry, ok := c.models[name]
	if !ok {
		return CodexModelWindow{Model: name}
	}
	if entry.ContextWindow <= 0 || entry.ContextWindow > maxKnownContextWindow || entry.MaxContextWindow < 0 || entry.MaxContextWindow > maxKnownContextWindow {
		return CodexModelWindow{Model: name}
	}
	window := entry.ContextWindow
	if c.cfg.Window > 0 {
		// Without a catalog maximum there is no evidence that the configured
		// window can exceed the model's advertised default.
		cap := entry.MaxContextWindow
		if cap == 0 {
			cap = entry.ContextWindow
		}
		window = min(c.cfg.Window, cap)
	} else if entry.MaxContextWindow > 0 {
		window = min(window, entry.MaxContextWindow)
	}
	pct := 95 // Codex's default effective_context_window_percent.
	if entry.EffectivePercent != nil {
		pct = *entry.EffectivePercent
	}
	if pct < 1 || pct > 100 {
		return CodexModelWindow{Model: name}
	}
	window = int(int64(window) * int64(pct) / 100)
	if window < 1024 {
		return CodexModelWindow{Model: name}
	}
	maxOutput := entry.MaxOutput
	if c.cfg.MaxOutput > 0 {
		if maxOutput > 0 {
			maxOutput = min(c.cfg.MaxOutput, maxOutput)
		} else {
			maxOutput = c.cfg.MaxOutput
		}
	}
	if maxOutput <= 0 || maxOutput >= window {
		maxOutput = 0
	}
	return CodexModelWindow{Model: name, Window: window, MaxOutput: maxOutput}
}

// CodexModelUpstream returns the HTTPS origin of the executor's explicitly
// selected model provider, without changing its auth mode. The path is not
// returned, since a custom provider path can itself contain a credential. Ambiguous and loopback/plain-HTTP routes are not
// added to the MITM allowlist. An explicitly configured private IP literal can
// be bound; the caller still enforces public DNS/IP policy for hostnames.
func CodexModelUpstream(cwd string, argv, baseEnv []string) string {
	cfg, md, _, envMap, ok := readCodexLaunchConfig(cwd, argv, baseEnv)
	if !ok {
		return ""
	}
	provider := cfg.Provider
	if provider == "" {
		provider = "openai"
	}
	var raw string
	envBase := strings.TrimSpace(envMap["OPENAI_BASE_URL"])
	if provider == "openai" && !md.IsDefined("model_providers", "openai") {
		raw = strings.TrimSpace(cfg.OpenAIBaseURL)
		if raw != "" && envBase != "" && raw != envBase {
			return "" // don't guess the adapter's override precedence
		}
		if raw == "" {
			raw = envBase
		}
	} else {
		if envBase != "" || cfg.OpenAIBaseURL != "" {
			return ""
		}
		raw = strings.TrimSpace(cfg.Providers[provider].BaseURL)
	}
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" ||
		u.Opaque != "" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "\r\n\x00") {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && (!ip.IsGlobalUnicast() || ip.IsLoopback()) {
		return ""
	}
	return "https://" + u.Host
}
