package contextlaunch

import (
	"os"
	"path/filepath"
	"testing"
)

const sampleCodexCatalog = `{"models":[{"slug":"gpt-6.3-astra","context_window":272000,"max_context_window":872000,"effective_context_window_percent":95,"max_output_tokens":64000},{"slug":"gpt-6.2-astra","context_window":120000,"max_context_window":160000}]}`

func TestCodexWindowCatalog(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	codex := filepath.Join(home, ".codex")
	if err := os.Mkdir(codex, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, val string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(codex, name), []byte(val), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("models_cache.json", sampleCodexCatalog)
	env := []string{"HOME=" + home}
	argv := []string{"npx", "-y", "@agentclientprotocol/codex-acp@2.12.1"}
	write("config.toml", `model = "gpt-6.3-astra" # official model
model_context_window = 1_000_000
[model_providers.other]
base_url = "https://example.invalid/v1"
`)
	cat := ReadCodexWindowCatalog(cwd, argv, env)
	if cat == nil {
		t.Fatal("catalog missing")
	}
	if got := cat.Resolve(""); got != (CodexModelWindow{"gpt-6.3-astra", 828400, 64000}) {
		t.Fatalf("max clamp: %+v", got)
	}
	if got := cat.Resolve(`"gpt-6.2-astra"`); got != (CodexModelWindow{"gpt-6.2-astra", 152000, 0}) {
		t.Fatalf("model switch: %+v", got)
	}
	for _, model := range []string{"other/gpt-6.3-astra", `["other","gpt-6.3-astra"]`, "gpt-6.3-astra-other"} {
		if got := cat.Resolve(model); got.Window != 0 {
			t.Errorf("provider/alias reused: %s %+v", model, got)
		}
	}
	write("config.toml", `model = "gpt-6.3-astra"`)
	if got := ReadCodexWindowCatalog(cwd, argv, env).Resolve(""); got.Window != 258400 {
		t.Fatalf("default effective: %+v", got)
	}
	write("config.toml", `model_provider="custom"`)
	if got := ReadCodexWindowCatalog(cwd, argv, env); got != nil {
		t.Fatal("custom provider reused official catalog")
	}
	write("config.toml", `model = "gpt-6.3-astra"
[model_providers.openai]
base_url = "https://example.invalid/v1"`)
	if got := ReadCodexWindowCatalog(cwd, argv, env); got != nil {
		t.Fatal("openai provider overridden")
	}
	write("config.toml", `profile = "other"`)
	if got := ReadCodexWindowCatalog(cwd, argv, env); got != nil {
		t.Fatal("unknown profile guessed")
	}
	write("config.toml", `model = "gpt-6.3-astra"`)
	if got := ReadCodexWindowCatalog(cwd, append(argv, "-c", "model_provider=custom"), env); got != nil {
		t.Fatal("CLI override ignored")
	}
	if got := ReadCodexWindowCatalog(cwd, argv, append(env, "OPENAI_BASE_URL=https://example.invalid")); got != nil {
		t.Fatal("environment provider override ignored")
	}
	if err := os.Mkdir(filepath.Join(cwd, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".codex", "config.toml"), []byte("model_provider = 'custom'"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ReadCodexWindowCatalog(cwd, argv, env); got != nil {
		t.Fatal("project precedence guessed")
	}
}

func TestCodexWindowCatalogMissingOrInvalidMetadata(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	env := []string{"CODEX_HOME=" + home, "HOME=" + t.TempDir()}
	argv := []string{"codex"}
	if got := ReadCodexWindowCatalog(cwd, argv, env); got != nil {
		t.Fatal("missing catalog guessed")
	}
	path := filepath.Join(home, "models_cache.json")
	cases := []string{
		`{"models":[{"slug":"a","context_window":-1}]}`,
		`{"models":[{"slug":"a","context_window":1000000,"max_context_window":10000,"effective_context_window_percent":101}]}`,
		`{"models":[{"slug":"a","context_window":1}]}`,
		`{"models":[{"slug":"a","context_window":10000},{"slug":"a","context_window":20000}]}`,
		`{"models":[`,
	}
	for _, raw := range cases {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if got := ReadCodexWindowCatalog(cwd, argv, env).Resolve("a"); got.Window != 0 {
			t.Errorf("malformed catalog guessed: %+v", got)
		}
	}
}

func TestCodexModelUpstreamExplicitProviderOnly(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	argv := []string{"npx", "-y", "@agentclientprotocol/codex-acp@2.12.1"}
	env := []string{"CODEX_HOME=" + home}
	config := filepath.Join(home, "config.toml")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(config, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`model_provider="custom"
[model_providers.custom]
base_url="https://model.example/v1"
env_key="CUSTOM_API_KEY"
[model_providers.other]
base_url="https://other.example/v1"`)
	if got := CodexModelUpstream(cwd, argv, env); got != "https://model.example" {
		t.Fatalf("selected provider route=%q", got)
	}
	if got := ReadCodexWindowCatalog(cwd, argv, env); got != nil {
		t.Fatal("custom provider should never use standard catalog")
	}
	for _, raw := range []string{"http://model.example/v1", "https://localhost:9999/v1", "https://127.0.0.1/v1", "https://user:secret@model.example/v1", "https://model.example/v1?key=abc", "https://model.example/v1#frag"} {
		write("model_provider=\"custom\"\n[model_providers.custom]\nbase_url=\"" + raw + "\"")
		if got := CodexModelUpstream(cwd, argv, env); got != "" {
			t.Errorf("unsafe route accepted %q", raw)
		}
	}
	write(`model_provider="custom"
[model_providers.custom]
base_url="https://192.168.1.1:8443/v1"`)
	if got := CodexModelUpstream(cwd, argv, env); got != "https://192.168.1.1:8443" {
		t.Fatalf("explicit private provider origin=%q", got)
	}
	write(`openai_base_url="https://model.example/v1"`)
	if got := CodexModelUpstream(cwd, argv, env); got != "https://model.example" {
		t.Fatalf("official override=%q", got)
	}
	if got := CodexModelUpstream(cwd, argv, append(env, "OPENAI_BASE_URL=https://other.example/v1")); got != "" {
		t.Fatal("ambiguous precedence guessed")
	}
	if got := CodexModelUpstream(cwd, append(argv, "--profile", "other"), env); got != "" {
		t.Fatal("profile override ignored")
	}
	write("")
	if got := CodexModelUpstream(cwd, argv, append(env, "OPENAI_BASE_URL=https://model.example/v1")); got != "https://model.example" {
		t.Fatalf("env URL=%q", got)
	}
}
