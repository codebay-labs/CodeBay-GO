package contextlaunch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const codexLoopbackConfig = `model = "provider-a/flash"
model_provider = "gateway"
[model_providers.gateway]
name = "Local fixture"
base_url = "http://127.0.0.1:3425/v1"
env_key = "FIXTURE_KEY"
wire_api = "responses"
requires_openai_auth = false
stream_max_retries = 2
[model_providers.other]
name = "Unrelated"
base_url = "http://127.0.0.1:19231/v1"
wire_api = "responses"
`

func TestWrapCodexLoopbackProvider(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	cfg := filepath.Join(home, "config.toml")
	if err := os.WriteFile(cfg, []byte(codexLoopbackConfig), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"CODEX_HOME=" + home, "MODEL_PROVIDER=gateway", `CODEX_CONFIG={"approval_policy":"never"}`}
	envMap, _ := envToMap(env)
	calls := 0
	bound, err := wrapCodexLoopbackProvider(cwd, []string{"codex-acp"}, env, envMap, func(upstream, protocol string) (string, error) {
		calls++
		if upstream != "http://127.0.0.1:3425/v1" || protocol != "openai" {
			t.Fatalf("wrong binding %q %q", upstream, protocol)
		}
		return "http://127.0.0.1:40000/ctx/fixture/v1", nil
	})
	if !bound || err != nil || calls != 1 {
		t.Fatalf("bind=%v count=%d err=%v", bound, calls, err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(envMap["CODEX_CONFIG"]), &out); err != nil {
		t.Fatal(err)
	}
	providers := out["model_providers"].(map[string]any)
	p := providers["gateway"].(map[string]any)
	if len(providers) != 1 || out["model_provider"] != "gateway" || out["approval_policy"] != "never" || p["env_key"] != "FIXTURE_KEY" || p["wire_api"] != "responses" || p["requires_openai_auth"] != false || p["stream_max_retries"] != float64(2) || p["base_url"] != "http://127.0.0.1:40000/ctx/fixture/v1" {
		t.Fatalf("auth/provider/override lost: %#v", out)
	}
	data, err := os.ReadFile(cfg)
	if err != nil || string(data) != codexLoopbackConfig {
		t.Fatal("source config changed")
	}
}

func TestWrapCodexLoopbackProviderRefusesAmbiguity(t *testing.T) {
	for name, tc := range map[string]struct {
		config string
		extra  []string
		argv   []string
	}{
		"private_network":          {strings.Replace(codexLoopbackConfig, "127.0.0.1:3425", "192.168.1.42:3425", 1), nil, nil},
		"external":                 {strings.Replace(codexLoopbackConfig, "127.0.0.1:3425", "remote.example:3425", 1), nil, nil},
		"auth_url":                 {strings.Replace(codexLoopbackConfig, "127.0.0.1:3425", "user:secret@127.0.0.1:3425", 1), nil, nil},
		"query":                    {strings.Replace(codexLoopbackConfig, "3425/v1", "3425/v1?secret=x", 1), nil, nil},
		"literal_bearer":           {strings.Replace(codexLoopbackConfig, `wire_api = "responses"`, `wire_api = "responses"`+"\n"+`experimental_bearer_token = "fixture-secret"`, 1), nil, nil},
		"official_auth":            {strings.Replace(codexLoopbackConfig, "requires_openai_auth = false", "requires_openai_auth = true", 1), nil, nil},
		"profile_override":         {codexLoopbackConfig, nil, []string{"codex-acp", "--profile", "other"}},
		"provider_env_conflict":    {codexLoopbackConfig, []string{"MODEL_PROVIDER=other"}, nil},
		"config_provider_conflict": {codexLoopbackConfig, []string{`CODEX_CONFIG={"model_provider":"other"}`}, nil},
		"nested_provider_override": {codexLoopbackConfig, []string{`CODEX_CONFIG={"model_providers":{"gateway":{"base_url":"http://localhost:9999"}}}`}, nil},
		"dotted_provider_override": {codexLoopbackConfig, []string{`CODEX_CONFIG={"model_providers.gateway.base_url":"http://localhost:9999"}`}, nil},
		"wrong_api":                {strings.Replace(codexLoopbackConfig, `wire_api = "responses"`, `wire_api = "chat"`, 1), nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			home, cwd := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			env := append([]string{"CODEX_HOME=" + home}, tc.extra...)
			envMap, _ := envToMap(env)
			argv := tc.argv
			if len(argv) == 0 {
				argv = []string{"codex-acp"}
			}
			bound, err := wrapCodexLoopbackProvider(cwd, argv, env, envMap, func(string, string) (string, error) { t.Fatal("unsafe bind"); return "", nil })
			if bound || err != nil {
				t.Fatalf("unsafe bound=%v err=%v", bound, err)
			}
		})
	}
}

func TestPrepareBuiltinCodexLoopbackPreservesControlProxy(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(codexLoopbackConfig), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"CODEX_HOME=" + home, "HTTPS_PROXY=http://original.example:8080", "NO_PROXY=original.example"}
	count := 0
	target := BuiltinTarget{MITM: true, ProxyOrigin: "http://127.0.0.1:9999", BindURL: func(upstream, protocol string) (string, error) {
		count++
		if upstream != "http://127.0.0.1:3425/v1" || protocol != "openai" {
			t.Fatalf("unexpected route %s %s", upstream, protocol)
		}
		return "http://127.0.0.1:40000/ctx/fixture/v1", nil
	}}
	prep, err := PrepareBuiltinAgent(t.TempDir(), "fixture", "codex", cwd, []string{"codex-acp"}, env, target)
	if err != nil || prep.Direct || count != 1 {
		t.Fatalf("route=%v bind=%d err=%v", prep.Direct, count, err)
	}
	out, _ := envToMap(prep.Env)
	if out["HTTPS_PROXY"] != "http://original.example:8080" || !strings.Contains(out["NO_PROXY"], "original.example") || !strings.Contains(out["NO_PROXY"], "127.0.0.1") || !strings.Contains(out["CODEX_CONFIG"], "40000/ctx/fixture/v1") {
		t.Fatal("direct provider route altered original control proxy")
	}
}
