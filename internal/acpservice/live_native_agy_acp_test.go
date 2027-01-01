package acpservice_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/contextengine"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/testfixture/channelcontext"
)

// TestLiveNativeAGYACP is explicitly opt-in. It uses a fresh HOME, real
// production channel prompt and actual MCP executable. No prompt is sent
// until the selected native model and effort have both been verified.
// Only a non-secret credential namespace marker can be copied automatically;
// no existing conversation, login token, or user settings are copied.
func TestLiveNativeAGYACP(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_NATIVE_AGY") != "1" {
		t.Skip("opt-in native AGY ACP")
	}
	exe, err := exec.LookPath("agy")
	if err != nil {
		t.Fatal("AGY missing")
	}
	mcpExe := os.Getenv("CODEBAY_MAGPIE_MCP_EXE")
	if mcpExe == "" {
		t.Fatal("real isolated headless CodeBay required")
	}
	home := t.TempDir()
	authHome := home
	nativeHome := os.Getenv("CODEBAY_NATIVE_AGY_EXISTING_AUTH") == "1"
	if nativeHome {
		var err error
		authHome, err = os.UserHomeDir()
		if err != nil || authHome == home {
			t.Fatal("existing native account HOME unavailable")
		}
	}
	t.Setenv("CODEBAY_DATA_DIR", filepath.Join(home, "codebay"))
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + authHome, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "CODEBAY_DATA_DIR=" + filepath.Join(home, "codebay"), "TERM=dumb", "AGY_CLI_MODEL_API_MAX_RETRIES=1", "AGY_CLI_DISABLE_AUTO_UPDATE=1"}
	// Preserve existing native network proxy settings, never copy unrelated environment or credentials.
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		if val, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+val)
		}
	}
	if scopeFile := os.Getenv("CODEBAY_NATIVE_AGY_SCOPE_FILE"); scopeFile != "" {
		info, err := os.Stat(scopeFile)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 128 {
			t.Fatal("invalid credential namespace marker")
		}
		raw, err := os.ReadFile(scopeFile)
		if err != nil || len(raw) == 0 {
			t.Fatal("credential namespace marker unavailable")
		}
		scope := strings.TrimSpace(string(raw))
		if strings.ContainsAny(scope, "\r\n") {
			t.Fatal("invalid credential namespace marker")
		}
		scopeDir := filepath.Join(home, "Library", "Application Support", "antigravity")
		if err := os.MkdirAll(scopeDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scopeDir, "credential-user-scope"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		env = append(env, "ANTIGRAVITY_CREDENTIAL_SCOPE="+scope)
	}
	localMock := os.Getenv("CODEBAY_NATIVE_AGY_LOCAL_MOCK") == "1"
	managed := os.Getenv("CODEBAY_NATIVE_AGY_DIRECT") != "1"
	fixture := channelcontext.New(t, "antigravity", managed)
	req := fixture.Cold
	events := make(chan any, 1024)
	s := acpservice.New(func(_ string, payload any) {
		select {
		case events <- payload:
		default:
		}
	})
	s.MCP.Executable = mcpExe
	var capabilityCalls atomic.Int64
	s.MCP.SetDirectHandler(func(ticket channelmcp.Ticket, c channelmcp.Call) channelmcp.Result {
		if c.Name == "_capabilities" {
			capabilityCalls.Add(1)
		}
		return fixture.Tool(ticket, c)
	})
	e := contextengine.New(contextengine.Options{Dir: filepath.Join(home, "engine"), Exe: mcpExe})
	s.SetContextEngine(acpservice.NewBuiltinContextEngine(e))
	defer e.Close()
	defer s.CloseAll()
	engineKind := ""
	if managed {
		engineKind = acpservice.ContextEngineBuiltin
	}
	// The actual native agy models catalog includes Gemini Neon (Low).
	const model = "gemini-4-neon"
	const effort = "low"
	chosenModel, chosenEffort := model, effort
	var mainCalls, checkpointCalls, blockedCalls atomic.Int64
	var originalOnWire atomic.Bool
	if localMock {
		chosenModel, chosenEffort = model+"-low", ""
		syntheticModel := chosenModel
		catalog := map[string]any{"models": map[string]any{syntheticModel: map[string]any{"displayName": "Fixture Neon Low", "supportsImages": true, "supportsThinking": false, "maxTokens": 1048576, "maxOutputTokens": 4096, "model": "MODEL_GOOGLE_GEMINI_2_5_FLASH", "apiProvider": "API_PROVIDER_GOOGLE_GEMINI"}}, "defaultAgentModelId": syntheticModel, "agentModelSorts": []any{map[string]any{"displayName": "Fixture", "groups": []any{map[string]any{"displayName": "Fixture", "modelIds": []string{syntheticModel}}}}}}
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "CONNECT" || r.URL.IsAbs() {
				blockedCalls.Add(1)
				http.Error(w, "blocked fixture outbound request", 403)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1internal:fetchAvailableModels":
				_ = json.NewEncoder(w).Encode(catalog)
			case "/v1internal:loadCodeAssist", "/v1internal:listExperiments", "/v1internal:retrieveUserQuotaSummary", "/v1internal:fetchUserInfo", "/v1internal:fetchAdminControls":
				_ = json.NewEncoder(w).Encode(map[string]any{"cloudaicompanionProject": "fixture-project", "currentTier": map[string]any{"id": "free-tier", "name": "Fixture"}, "allowedTiers": []any{}})
			case "/v1internal:streamGenerateContent", "/v1internal:generateContent":
				raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
				if err != nil || len(raw) == 8<<20 {
					t.Error("invalid bounded native mock body")
					http.Error(w, "invalid fixture body", 400)
					return
				}
				var outer struct {
					Model   string `json:"model"`
					Type    string `json:"requestType"`
					Request struct {
						Contents []struct {
							Parts []struct {
								Text string `json:"text"`
							} `json:"parts"`
						} `json:"contents"`
					} `json:"request"`
				}
				if json.Unmarshal(raw, &outer) != nil || outer.Model != syntheticModel || len(outer.Request.Contents) == 0 {
					t.Error("native mock envelope mismatch")
					http.Error(w, "invalid native envelope", 400)
					return
				}
				reply := "Fixture title"
				in, out := 19, 3
				switch outer.Type {
				case "agent":
					mainCalls.Add(1)
					reply = channelcontext.ColdMarker
					in, out = 42, 5
					for _, c := range outer.Request.Contents {
						for _, p := range c.Parts {
							if strings.Contains(p.Text, req.Prompt) {
								originalOnWire.Store(true)
							}
						}
					}
				case "checkpoint":
					checkpointCalls.Add(1)
				default:
					t.Error("unknown native mock request type")
					http.Error(w, "unknown fixture request type", 400)
					return
				}
				body := map[string]any{"response": map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": reply}}}, "finishReason": "STOP", "index": 0}}, "usageMetadata": map[string]any{"promptTokenCount": in, "candidatesTokenCount": out, "totalTokenCount": in + out}}}
				w.Header().Set("Content-Type", "text/event-stream")
				b, _ := json.Marshal(body)
				_, _ = w.Write(append(append([]byte("data: "), b...), []byte("\n\n")...))
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{})
			}
		}))
		defer mock.Close()
		// All external proxy paths go to this blocking local server, so native
		// mock mode cannot send a model prompt to the real account/provider.
		for i := len(env) - 1; i >= 0; i-- {
			key, _, _ := strings.Cut(env[i], "=")
			switch strings.ToLower(key) {
			case "http_proxy", "https_proxy", "all_proxy", "no_proxy":
				env = append(env[:i], env[i+1:]...)
			}
		}
		for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
			env = append(env, key+"="+mock.URL)
		}
		env = append(env, "NO_PROXY=127.0.0.1,localhost", "no_proxy=127.0.0.1,localhost", "CLOUD_CODE_URL="+mock.URL)
	}
	argv := []string{exe, "acp", "--disable-telemetry", "--include-default-customizations=false"}
	isolatedGemini := ""
	if nativeHome {
		// The user's existing credential store remains untouched. The program's
		// Gemini data directory is explicitly redirected away from the existing
		// sessions and customizations, while account auth can resolve real HOME.
		isolatedGemini = filepath.Join(home, "gemini")
		if err := os.MkdirAll(isolatedGemini, 0700); err != nil {
			t.Fatal(err)
		}
		argv = append(argv, "--gemini-dir", isolatedGemini)
	}
	id := req.SessionKey
	started := time.Now()
	var ready, promptSent time.Time
	sent := false
	timeline := map[int]acp.Entry{}
	if err := s.StartOwnedChannel(acpservice.StartParams{ID: id, ProjectID: "ch:" + req.Channel.ID, ChannelAttempt: req.Attempt, ChannelTurn: req.MessageID, Agent: "antigravity", Cwd: req.EffectiveWorkDir, Argv: argv, Env: env, Model: chosenModel, ThoughtLevel: chosenEffort, Policies: channels.MemberEffectivePolicies(req.Channel, req.Member), TurnPolicies: channels.ReadOnlyTurnPolicies(req.Member.Remote), BillionContext: managed, ContextEngine: engineKind}); err != nil {
		t.Fatal("isolated native AGY launch failed")
	}
	deadline := time.After(45 * time.Second)
	for {
		select {
		case ev := <-events:
			switch event := ev.(type) {
			case acpservice.EntryEvent:
				timeline[event.Index] = event.Entry
			case acpservice.AppendEvent:
				entry := timeline[event.Index]
				entry.Text += event.Text
				timeline[event.Index] = entry
			case acpservice.SnapshotEvent:
				timeline = map[int]acp.Entry{}
				for i, entry := range event.Entries {
					timeline[i] = entry
				}
			}
			status, ok := ev.(acpservice.StatusEvent)
			if !ok {
				continue
			}
			if status.Status == acpservice.StatusFailed {
				diag := strings.ToLower(status.Error)
				var categories []string
				for _, word := range []string{"auth", "login", "session", "initialize", "permission", "timeout", "deadline", "mcp", "model", "provider", "connect", "unavailable", "eof", "configuration", "401", "403", "429"} {
					if strings.Contains(diag, word) {
						categories = append(categories, word)
					}
				}
				t.Fatalf("native AGY failure after %dms categories=%v prompt_sent=%t", time.Since(started).Milliseconds(), categories, sent)
			}
			if status.Status == acpservice.StatusReady && !sent {
				ready = time.Now()
				cfg, _, _, ok := s.SessionConfigOptions(id)
				selected := false
				lowerEffort := localMock
				if opt, ok := acp.FindConfig(cfg, "model"); ok {
					selected = strings.Trim(opt.CurrentValue, "\"") == chosenModel
				}
				if opt, ok := acp.FindConfig(cfg, "thought_level"); ok {
					lowerEffort = localMock || strings.Trim(opt.CurrentValue, "\"") == chosenEffort
				}
				t.Logf("NATIVE AGY READY managed=%t startup_ms=%d model_verified=%t low_effort=%t capability_calls=%d", managed, ready.Sub(started).Milliseconds(), selected, lowerEffort, capabilityCalls.Load())
				if nativeHome {
					info, err := os.Stat(filepath.Join(isolatedGemini, "antigravity-cli"))
					if err != nil || !info.IsDir() {
						t.Fatal("native AGY did not honor isolated Gemini directory; no prompt")
					}
				}
				if !ok || !selected || !lowerEffort || capabilityCalls.Load() == 0 {
					t.Fatal("native Neon Low not verified; no prompt")
				}
				// Setup is the default for an opt-in test. The second flag expressly
				// authorizes the one small original-context model request.
				if !localMock && os.Getenv("CODEBAY_NATIVE_AGY_SEND") != "1" {
					return
				}
				sent = true
				promptSent = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: req.Attempt, ChannelTurn: req.MessageID, Text: req.Prompt, TurnPolicies: channels.ReadOnlyTurnPolicies(req.Member.Remote)}); err != nil {
					t.Fatal("original prompt rejected")
				}
				continue
			}
			if status.Reason != protocol.ReasonTurnComplete || !sent {
				continue
			}
			var reply string
			for i := 0; i < len(timeline); i++ {
				entry := timeline[i]
				if entry.Kind == acp.EntryAgent {
					reply += entry.Text
				}
			}
			correct := channelcontext.VerifyReply(reply, channelcontext.ColdMarker)
			snap := status.Context
			if snap == nil {
				t.Fatalf("native AGY missing context, marker_correct=%t", correct)
			}
			t.Logf("NATIVE AGY LIVE managed=%t reply_ms=%d total_ms=%d marker_correct=%t used=%d window=%d proxy=%s input=%d output=%d health=%s reason=%s folds=%d", managed, time.Since(promptSent).Milliseconds(), time.Since(started).Milliseconds(), correct, snap.Used, snap.Size, snap.ProxyUsage, snap.ProxyInput, snap.ProxyOutput, snap.BuiltinHealth, snap.BuiltinReason, snap.FoldedItems)
			if managed {
				reading := e.Usage(context.Background(), contextengine.UsageQuery{SessionID: id, ProviderID: status.SessionID, Start: promptSent.UnixMilli(), End: time.Now().UnixMilli()})
				t.Logf("NATIVE AGY ROUTE effective_engine_window=%d measured=%s", reading.Window, reading.ProxyUsage)
				if localMock && reading.Window != 1048576 {
					t.Fatal("mock native engine window not resolved")
				}
			}
			if !correct || snap.Managed != managed {
				t.Fatal("native AGY original channel reply or managed state not verified")
			}
			if localMock {
				t.Logf("NATIVE AGY LOCAL MOCK main=%d checkpoint=%d outbound_blocked=%d original_exact=%t", mainCalls.Load(), checkpointCalls.Load(), blockedCalls.Load(), originalOnWire.Load())
				if mainCalls.Load() == 0 || checkpointCalls.Load() == 0 || !originalOnWire.Load() {
					t.Fatal("native mock envelope or original prompt missing")
				}
				if managed && (snap.ProxyUsage != "measured" || snap.ProxyInput != 42 || snap.ProxyOutput != 5 || snap.BuiltinHealth != "ok" || snap.BuiltinReason != "") {
					t.Fatal("native wrapper did not enter normal managed path")
				}
			}
			return
		case <-deadline:
			t.Fatalf("native AGY bounded timeout; prompt_sent=%t", sent)
		}
	}
}
