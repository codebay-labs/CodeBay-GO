package acpservice_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

// Real CLI processes, isolated profiles and a loopback-only model fixture.
// The sink rejects generation after capturing the outbound prompt.
func TestLocalChannelPromptWire(t *testing.T) {
	if os.Getenv("CODEBAY_LOCAL_PROMPT_PROBE") != "1" {
		t.Skip("requires locally installed ACP binaries")
	}
	for _, tc := range []struct{ kind, exe string }{{"claudeCode", "claude-agent-acp"}, {"codex", "codex-acp"}, {"deepSeek", "dsh"}, {"omp", "omp"}, {"openCode", "opencode"}, {"antigravity", "agy"}} {
		t.Run(tc.kind, func(t *testing.T) {
			path, err := exec.LookPath(tc.exe)
			if err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			work := filepath.Join(home, "workspace")
			if err := os.MkdirAll(work, 0700); err != nil {
				t.Fatal(err)
			}
			const marker = "CHANNEL_TURN_PROBE"
			const native = "ORIGINAL_RULE_PROBE"
			rules := (channels.TurnRequest{}).SessionInstructions()
			type capture struct{ system, user, location string }
			fullRules := strings.TrimSpace(rules)
			const header = "[CodeBay Channel Instructions]"
			wire := make(chan capture, 8)
			const model = "gemini-4-neon-low"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "CONNECT" || r.URL.IsAbs() {
					w.WriteHeader(403)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1internal:fetchAvailableModels":
					_ = json.NewEncoder(w).Encode(map[string]any{"models": map[string]any{model: map[string]any{"displayName": "Fixture", "maxTokens": 1048576, "maxOutputTokens": 4096, "model": "MODEL_GOOGLE_GEMINI_2_5_FLASH", "apiProvider": "API_PROVIDER_GOOGLE_GEMINI"}}, "defaultAgentModelId": model, "agentModelSorts": []any{map[string]any{"displayName": "Fixture", "groups": []any{map[string]any{"displayName": "Fixture", "modelIds": []string{model}}}}}})
					return
				case "/v1internal:loadCodeAssist", "/v1internal:listExperiments", "/v1internal:retrieveUserQuotaSummary", "/v1internal:fetchUserInfo", "/v1internal:fetchAdminControls":
					fmt.Fprint(w, `{"cloudaicompanionProject":"fixture","currentTier":{"id":"free-tier","name":"Fixture"},"allowedTiers":[]}`)
					return
				}
				type message struct {
					Role    string
					Content any
				}
				var payload struct {
					Tools        []any
					System       any
					Instructions string
					Messages     []message
					Input        []message
					Request      struct {
						SystemInstruction any
						Contents          any
					}
					RequestType string
				}
				if json.NewDecoder(r.Body).Decode(&payload) == nil {
					var c capture
					addSystem := func(location string, content any) {
						text := fmt.Sprint(content)
						c.system += text
						if strings.Contains(text, fullRules) {
							c.location = location
						}
					}
					// Anthropic uses top-level system blocks. Responses separates
					// base instructions from developer messages.
					addSystem("instructions", payload.Instructions)
					if payload.System != nil {
						addSystem("system", payload.System)
					}
					for _, m := range append(payload.Messages, payload.Input...) {
						switch m.Role {
						case "system", "developer":
							addSystem(m.Role, m.Content)
						case "user":
							c.user += fmt.Sprint(m.Content)
						}
					}
					if payload.RequestType == "agent" {
						addSystem("systemInstruction", payload.Request.SystemInstruction)
						c.user = fmt.Sprint(payload.Request.Contents)
					}
					// OpenCode also sends a title request containing the user text.
					if strings.Contains(c.user, marker) && ((tc.exe != "opencode" && tc.exe != "claude-agent-acp") || len(payload.Tools) > 0) {
						select {
						case wire <- c:
						default:
						}
					}
				}
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":{"code":400,"message":"fixture complete","status":"INVALID_ARGUMENT"}}`)
			}))
			defer server.Close()
			env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TERM=dumb", "XDG_CONFIG_HOME=" + home + "/config", "XDG_CACHE_HOME=" + home + "/cache", "XDG_DATA_HOME=" + home + "/data", "XDG_STATE_HOME=" + home + "/state", "CODEBAY_DATA_DIR=" + home + "/data", "NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1", "npm_config_offline=true"}
			for _, key := range []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy"} {
				env = append(env, key+"="+server.URL)
			}
			write := func(name, data string) {
				file := filepath.Join(home, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			argv := []string{path, "acp"}
			selected := ""
			switch tc.exe {
			case "claude-agent-acp":
				argv = []string{path}
				write(".claude.json", `{"hasCompletedOnboarding":true}`)
				write(".claude/settings.json", `{"model":"claude-sonnet-4-5"}`)
				write("workspace/CLAUDE.md", native)
				env = append(env, "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"), "ANTHROPIC_BASE_URL="+server.URL, "ANTHROPIC_AUTH_TOKEN=fixture", "ANTHROPIC_MODEL=claude-sonnet-4-5", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1")
			case "codex-acp":
				argv = []string{path}
				write(".codex/config.toml", fmt.Sprintf(`model = "gpt-5.2"
model_provider = "fixture"
developer_instructions = %q
approval_policy = "never"
sandbox_mode = "read-only"
[model_providers.fixture]
name = "Local fixture"
base_url = "%s/v1"
env_key = "FIXTURE_API_KEY"
wire_api = "responses"
requires_openai_auth = false
`, native, server.URL))
				env = append(env, "CODEX_HOME="+filepath.Join(home, ".codex"), "FIXTURE_API_KEY=fixture", "MODEL_PROVIDER=fixture", "NO_BROWSER=1", "INITIAL_AGENT_MODE=read-only")
			case "dsh":
				argv = []string{path, "--profile", "acp"}
				env = append(env, "DSH_HOME="+home+"/.dsh", "TEST_MODEL_KEY=fixture")
				const profile = ".dsh/profiles/acp/"
				write(profile+"package.json", `{"name":"dsh-profile-acp","private":true,"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-acp-app"]}}}`)
				write(profile+"cordis.yml", "[]\n")
				write(profile+"pnpm-workspace.yaml", "packages: []\n")
				write(profile+"cordis.patch.yml", fmt.Sprintf(`- id: system-prompt
  config:
    personaPrefix: ORIGINAL_RULE_PROBE
    personaSuffix: SUFFIX_PROBE
- id: llm-pi-ai
  config:
    providers:
      fixture:
        displayName: Fixture
        apiKeyEnv: TEST_MODEL_KEY
        api: openai-completions
        baseURL: %s/v1
        models:
          - id: test-model
            name: Test model
            contextWindow: 128000
            input: [text]
        defaultMaxTokens: 1024
- id: agent-default-model
  config:
    provider: fixture
    model: test-model
- id: acp
  config:
    provider: fixture
    model: test-model
`, server.URL))
			case "omp":
				env = append(env, "PI_CODING_AGENT_DIR="+home+"/.omp/agent", "FIXTURE_API_KEY=fixture")
				write("workspace/extra.md", "CUSTOM_OMP_APPEND")
				argv = append(argv, "--append-system-prompt=extra.md", "--offline", "--model=fixture/test-model", "--api-key=fixture")
				write("workspace/AGENTS.md", native)
				write(".omp/agent/models.yml", fmt.Sprintf(`providers:
  fixture:
    api: openai-completions
    baseUrl: %s/v1
    apiKey: FIXTURE_API_KEY
    models:
      - id: test-model
        name: Test model
        reasoning: false
        input: [text]
        contextWindow: 128000
        maxTokens: 1024
`, server.URL))
			case "opencode":
				selected = "fixture/test-model"
				env = append(env, "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1")
				write("config/opencode/AGENTS.md", native)
				write("config/opencode/opencode.json", fmt.Sprintf(`{"model":"fixture/test-model","enabled_providers":["fixture"],"provider":{"fixture":{"npm":"@ai-sdk/openai-compatible","name":"Fixture","options":{"baseURL":"%s/v1","apiKey":"fixture"},"models":{"test-model":{"name":"Test model","limit":{"context":128000,"output":1024}}}}}}`, server.URL))
			case "agy":
				if os.Getenv("CODEBAY_NATIVE_AGY_EXISTING_AUTH") == "1" {
					authHome, err := os.UserHomeDir()
					if err != nil {
						t.Fatal(err)
					}
					env[0] = "HOME=" + authHome
					if err := os.MkdirAll(filepath.Join(home, "gemini"), 0700); err != nil {
						t.Fatal(err)
					}
					argv = append(argv, "--gemini-dir", filepath.Join(home, "gemini"))
				}
				env = append(env, "CLOUD_CODE_URL="+server.URL, "AGY_CLI_DISABLE_AUTO_UPDATE=1", "AGY_CLI_MODEL_API_MAX_RETRIES=1")
				argv = append(argv, "--disable-telemetry", "--include-default-customizations=false")
				selected = model
			}
			defer func() {
				deadline := time.Now().Add(2 * time.Second)
				for os.RemoveAll(home) != nil && time.Now().Before(deadline) {
					time.Sleep(25 * time.Millisecond)
				}
			}()
			var sessionID string
			run := func(instructions, turn, resume string) capture {
				ev := make(chan any, 512)
				s := acpservice.New(func(_ string, p any) {
					select {
					case ev <- p:
					default:
					}
				})
				defer s.CloseAll()
				if err := s.StartOwnedChannel(acpservice.StartParams{ID: "chan:c:t:m", ProjectID: "ch:c", Agent: tc.kind, Cwd: work, Argv: argv, Env: env, Model: selected, Resume: resume, ChannelInstructions: instructions, Prompt: instructions + marker + turn}); err != nil {
					t.Fatal(err)
				}
				timeout := time.After(28 * time.Second)
				for {
					select {
					case got := <-wire:
						if strings.Contains(got.user, marker+turn) {
							return got
						}
					case v := <-ev:
						if x, ok := v.(acpservice.StatusEvent); ok && x.SessionID != "" {
							sessionID = x.SessionID
						}
						if x, ok := v.(acpservice.StatusEvent); ok && x.Status == acpservice.StatusFailed {
							t.Fatal("agent setup failed before capture")
						}
					case <-timeout:
						t.Fatal("missing model request")
					}
				}
			}
			baseline := run("", "_CONTROL", "")
			got := run(rules, "_APPEND", "")
			expected := "system"
			switch tc.exe {
			case "codex-acp":
				expected = "developer"
			case "agy":
				expected = "systemInstruction"
			}
			if strings.Contains(baseline.system+baseline.user, header) {
				t.Error("control already contains channel instructions")
			}
			t.Logf("location=%s system copies=%d user copies=%d turn copies=%d", got.location, strings.Count(got.system, header), strings.Count(got.user, header), strings.Count(got.user, marker+"_APPEND"))
			if strings.Count(got.user, marker+"_APPEND") != 1 || strings.Contains(got.system, marker+"_APPEND") {
				t.Error("turn repeated, missing or promoted to system instructions")
			}
			if got.location != expected || strings.Count(got.system, header) != 1 {
				t.Errorf("expected one complete instruction block in %s", expected)
			}
			// Also catch a second copy that lost its heading.
			for _, line := range strings.Split(fullRules, "\n") {
				if line != "" && (strings.Contains(got.user, line) || strings.Count(got.system, line) != 1) {
					t.Fatal("missing or duplicated channel instruction line")
				}
			}
			// Session IDs, dates and absolute configuration paths can change.
			matched := 0
			for _, line := range strings.Split(baseline.system, "\n") {
				if strings.Contains(got.system, line) {
					matched += len(line)
				}
			}
			if len(baseline.system) < 300 || matched < len(baseline.system)*8/10 {
				t.Errorf("native instructions lost: %d common bytes", matched)
			}
			if tc.exe == "claude-agent-acp" {
				if !strings.Contains(got.user+got.system, native) {
					t.Error("missing project CLAUDE.md")
				}
			} else if tc.exe != "agy" && !strings.Contains(got.system, native) {
				t.Error("missing original user configuration")
			}
			if tc.exe == "omp" && !strings.Contains(got.system, "CUSTOM_OMP_APPEND") {
				t.Error("lost explicit OMP instructions")
			}
			if tc.exe == "dsh" && !strings.Contains(got.system, "SUFFIX_PROBE") {
				t.Error("missing user suffix")
			}

			if tc.exe == "agy" {
				saved := sessionID
				if saved == "" {
					t.Fatal("missing AGY session ID")
				}
				reopened := run(rules, "_RESUME", saved)
				if saved != sessionID || strings.Count(reopened.system, "[CodeBay Channel Instructions]") != 1 || strings.Contains(reopened.user, "[CodeBay Channel Instructions]") {
					t.Fatalf("resume same=%t copies=%d", saved == sessionID, strings.Count(reopened.system, "[CodeBay Channel Instructions]"))
				}
			}

		})
	}
}
