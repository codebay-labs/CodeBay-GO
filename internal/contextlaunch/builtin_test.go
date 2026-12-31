package contextlaunch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareBuiltinClaudeKeepsNativeCompaction(t *testing.T) {
	base := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cwd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://custom.example","CLAUDE_CODE_USE_VERTEX":"1","ANTHROPIC_VERTEX_BASE_URL":"https://vertex.example"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bound := map[string]string{}
	target := BuiltinTarget{BindURL: func(upstream, protocol string) (string, error) {
		bound[upstream] = protocol
		return "http://127.0.0.1:5555/ctx/tok/" + protocol + "/" + strings.TrimPrefix(upstream, "https://"), nil
	}}
	prep, err := PrepareBuiltinAgent(base, "sess-1", "claudeCode", cwd,
		[]string{"claude-acp"},
		[]string{"HOME=" + home, "ANTHROPIC_API_KEY=secret", "NO_PROXY=corp.local"},
		target)
	if err != nil {
		t.Fatal(err)
	}
	if prep.Direct {
		t.Fatal("claude should not be direct")
	}
	if bound["https://custom.example"] != "anthropic" || bound["https://vertex.example"] != "anthropic" {
		t.Fatalf("bind got %v", bound)
	}
	env, _ := envToMap(prep.Env)
	if !strings.HasPrefix(env["ANTHROPIC_BASE_URL"], "http://127.0.0.1:5555/ctx/tok/") {
		t.Fatalf("ANTHROPIC_BASE_URL = %q", env["ANTHROPIC_BASE_URL"])
	}
	if !strings.Contains(env["NO_PROXY"], "127.0.0.1") || !strings.Contains(env["NO_PROXY"], "corp.local") {
		t.Fatalf("NO_PROXY = %q", env["NO_PROXY"])
	}
	for _, banned := range []string{"DISABLE_AUTO_COMPACT", "CLAUDE_CODE_GATEWAY_HINT_HEADERS"} {
		if _, ok := env[banned]; ok {
			t.Fatalf("builtin path must not set legacy %s", banned)
		}
	}
	if env["ANTHROPIC_API_KEY"] != "secret" {
		t.Fatal("base env lost")
	}
	if prep.SessionMeta == nil {
		t.Fatal("missing claude session meta")
	}
	raw, _ := prep.SessionMeta["claudeCode"].(map[string]any)
	opts, _ := raw["options"].(map[string]any)
	settings, _ := opts["settings"].(map[string]any)
	metaEnv, _ := settings["env"].(map[string]string)
	if metaEnv["ANTHROPIC_BASE_URL"] != env["ANTHROPIC_BASE_URL"] {
		t.Fatalf("meta env base url = %v", metaEnv["ANTHROPIC_BASE_URL"])
	}
	if metaEnv["ANTHROPIC_VERTEX_BASE_URL"] == "" {
		t.Fatal("missing vertex wrapped url")
	}
	for _, banned := range []string{"DISABLE_AUTO_COMPACT"} {
		if _, ok := metaEnv[banned]; ok {
			t.Fatalf("meta env leaked %s", banned)
		}
	}
}

func TestPrepareBuiltinOpenCodeKeepsCompactionAndDirectWhenNoLoopback(t *testing.T) {
	base := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"compaction":{"auto":true},"provider":{"local":{"options":{"baseURL":"http://127.0.0.1:3425/v1"}},"remote":{"options":{"baseURL":"https://api.example.com/v1"}}}}`
	if err := os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	target := BuiltinTarget{BindURL: func(upstream, protocol string) (string, error) {
		return "http://127.0.0.1:7777/ctx/tok/" + upstream, nil
	}}
	prep, err := PrepareBuiltinAgent(base, "sess-2", "openCode", t.TempDir(),
		[]string{"opencode"}, []string{"HOME=" + home}, target)
	if err != nil {
		t.Fatal(err)
	}
	if prep.Direct {
		t.Fatal("loopback provider should be rewritten")
	}
	if prep.Cleanup != nil {
		defer prep.Cleanup()
	}
	env, _ := envToMap(prep.Env)
	overlay := env["OPENCODE_CONFIG"]
	if overlay == "" {
		t.Fatal("OPENCODE_CONFIG not set")
	}
	raw, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"auto": false`) || strings.Contains(string(raw), `"auto":false`) {
		t.Fatalf("builtin overlay disabled native compaction: %s", raw)
	}
	if !strings.Contains(string(raw), "http://127.0.0.1:7777/ctx/tok/http://127.0.0.1:3425/v1") {
		t.Fatalf("loopback provider not rewritten: %s", raw)
	}
	if prep.SessionMeta != nil {
		t.Fatal("unexpected session meta")
	}

	// No loopback provider and no MITM: pass through unchanged.
	if err := os.WriteFile(filepath.Join(home, ".config", "opencode", "opencode.json"), []byte(`{"provider":{"remote":{"options":{"baseURL":"https://api.example.com/v1"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	origArgv := []string{"opencode", "--x"}
	origEnv := []string{"HOME=" + home}
	prep, err = PrepareBuiltinAgent(base, "sess-3", "openCode", t.TempDir(), origArgv, origEnv, target)
	if err != nil {
		t.Fatal(err)
	}
	if !prep.Direct || strings.Join(prep.Argv, " ") != "opencode --x" || strings.Join(prep.Env, "\x00") != strings.Join(origEnv, "\x00") {
		t.Fatalf("expected direct pass-through, got %+v", prep)
	}
}

func TestPrepareBuiltinDeepSeekRewritesLoopbackWithoutNativePlugin(t *testing.T) {
	base := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dshHome := filepath.Join(home, ".dsh")
	profileDir := filepath.Join(dshHome, "profiles", "default")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	patch := "- id: llm-pi-ai\n  name: pi\n  config:\n    providers:\n      local:\n        baseURL: http://127.0.0.1:3425/v1\n        apiKey: k\n      remote:\n        baseURL: https://api.example.com/v1\n"
	if err := os.WriteFile(filepath.Join(profileDir, "cordis.patch.yml"), []byte(patch), 0o644); err != nil {
		t.Fatal(err)
	}
	var bound []string
	target := BuiltinTarget{BindURL: func(upstream, protocol string) (string, error) {
		bound = append(bound, upstream)
		return "http://127.0.0.1:8888/ctx/tok/" + upstream, nil
	}}
	prep, err := PrepareBuiltinAgent(base, "sess-4", "deepSeek", t.TempDir(),
		[]string{"dsh", "--profile", "default"}, []string{"HOME=" + home, "DSH_HOME=" + dshHome}, target)
	if err != nil {
		t.Fatal(err)
	}
	if prep.Direct {
		t.Fatal("dsh loopback provider should be rewritten")
	}
	if prep.Cleanup != nil {
		defer prep.Cleanup()
	}
	if len(bound) != 1 || bound[0] != "http://127.0.0.1:3425/v1" {
		t.Fatalf("bound = %v", bound)
	}
	if len(prep.Argv) < 3 || prep.Argv[len(prep.Argv)-2] != "--patch" {
		t.Fatalf("missing --patch: %v", prep.Argv)
	}
	raw, err := os.ReadFile(prep.Argv[len(prep.Argv)-1])
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	if !strings.Contains(out, "http://127.0.0.1:8888/ctx/tok/http://127.0.0.1:3425/v1") {
		t.Fatalf("patch not rewritten: %s", out)
	}
	if !strings.Contains(out, "apiKey: k") || !strings.Contains(out, "https://api.example.com/v1") {
		t.Fatalf("patch lost provider config: %s", out)
	}
	_ = base
}

func TestPrepareBuiltinCodexDirectOrMITM(t *testing.T) {
	base := t.TempDir()
	argv := []string{"codex-acp"}
	env := []string{"HOME=" + t.TempDir()}
	target := BuiltinTarget{BindURL: func(upstream, protocol string) (string, error) { return "http://127.0.0.1/x", nil }}
	prep, err := PrepareBuiltinAgent(base, "s1", "codex", t.TempDir(), argv, env, target)
	if err != nil {
		t.Fatal(err)
	}
	if !prep.Direct {
		t.Fatal("codex without MITM must pass through")
	}
	target.MITM = true
	target.ProxyOrigin = "http://127.0.0.1:9999"
	target.RootCA = filepath.Join(base, "root.pem")
	target.CombinedCA = filepath.Join(base, "combined.pem")
	prep, err = PrepareBuiltinAgent(base, "s2", "codex", t.TempDir(), argv, env, target)
	if err != nil {
		t.Fatal(err)
	}
	if prep.Direct {
		t.Fatal("codex with MITM should be routed")
	}
	em, _ := envToMap(prep.Env)
	if em["HTTPS_PROXY"] != target.ProxyOrigin || em["SSL_CERT_FILE"] != target.CombinedCA || em["NODE_EXTRA_CA_CERTS"] != target.RootCA {
		t.Fatalf("proxy env = %#v", em)
	}
}

func TestPrepareBuiltinAntigravity(t *testing.T) {
	base := t.TempDir()
	var gotUp, gotProto string
	target := BuiltinTarget{BindURL: func(upstream, protocol string) (string, error) {
		gotUp, gotProto = upstream, protocol
		return "http://127.0.0.1:9999/ctx/tok/" + protocol + "/" + upstream, nil
	}}
	prep, err := PrepareBuiltinAgent(base, "s5", "antigravity", t.TempDir(),
		[]string{"agy"}, []string{"HOME=" + t.TempDir()}, target)
	if err != nil {
		t.Fatal(err)
	}
	if prep.Direct {
		t.Fatal("antigravity should be routed")
	}
	if gotUp != "https://daily-cloudcode-pa.googleapis.com" || gotProto != "google" {
		t.Fatalf("bind = %q %q", gotUp, gotProto)
	}
	em, _ := envToMap(prep.Env)
	if !strings.HasPrefix(em["CLOUD_CODE_URL"], "http://127.0.0.1:9999/ctx/tok/google/") {
		t.Fatalf("CLOUD_CODE_URL = %q", em["CLOUD_CODE_URL"])
	}
}

func TestPrepareBuiltinOMPAndUnsupportedPreserveNativeEnvironment(t *testing.T) {
	base, home := t.TempDir(), t.TempDir()
	argv := []string{"omp", "--session", "mock"}
	env := []string{"HOME=" + home, "OPENAI_API_KEY=synthetic", "NO_PROXY=fixture.example", "OMP_CONFIG=unchanged"}
	target := BuiltinTarget{}
	prep, err := PrepareBuiltinAgent(base, "mock", "omp", home, argv, env, target)
	if err != nil || !prep.Direct {
		t.Fatalf("direct: %#v %v", prep, err)
	}
	target.MITM = true
	target.ProxyOrigin = "http://codebay-ctx:fixture@127.0.0.1:9999"
	target.RootCA = "/fixture/root.pem"
	target.CombinedCA = "/fixture/combined.pem"
	prep, err = PrepareBuiltinAgent(base, "mock", "omp", home, argv, env, target)
	if err != nil || prep.Direct {
		t.Fatalf("MITM: %#v %v", prep, err)
	}
	em, _ := envToMap(prep.Env)
	if em["OPENAI_API_KEY"] != "synthetic" || em["OMP_CONFIG"] != "unchanged" || em["HTTPS_PROXY"] != target.ProxyOrigin || !strings.Contains(em["NO_PROXY"], "fixture.example") {
		t.Fatal("OMP auth/settings not preserved")
	}
	prep, err = PrepareBuiltinAgent(base, "mock", "unknown", home, argv, env, target)
	if err != nil || !prep.Direct {
		t.Fatalf("unsupported engine should remain native: %#v %v", prep, err)
	}
}

func TestPrepareBuiltinCodexExplicitHTTPSProviderPreservesAuth(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	config := "model_provider = \"fixture\"\n[model_providers.fixture]\nbase_url = \"https://model.example/v1\"\n"
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	target := BuiltinTarget{MITM: true, ProxyOrigin: "http://codebay-ctx:fixture@127.0.0.1:9999"}
	var origins []string
	target.BindURL = func(upstream, protocol string) (string, error) {
		origins = append(origins, upstream+"|"+protocol)
		return "http://127.0.0.1/ctx", nil
	}
	prep, err := PrepareBuiltinAgent(t.TempDir(), "mock", "codex", cwd, []string{"codex-acp"}, []string{"HOME=" + home, "OPENAI_API_KEY=synthetic"}, target)
	if err != nil || prep.Direct || len(origins) != 1 || origins[0] != "https://model.example|openai" {
		t.Fatalf("origin binding: %v %v", origins, err)
	}
	em, _ := envToMap(prep.Env)
	if em["OPENAI_API_KEY"] != "synthetic" || em["OPENAI_BASE_URL"] != "" || em["HTTPS_PROXY"] != target.ProxyOrigin {
		t.Fatal("provider or auth overwritten")
	}
}
