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
	"github.com/codebay-labs/codebay-go/internal/policy"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/testfixture/channelcontext"
)

// TestLiveMagpieAGYACP exercises an actual AGY ACP process in a new HOME.
// Native CLI custom-model config is not honored by ACP 1.6.7. Its gateway
// mode does expose the requested model while using the Gemini HTTP base.
// Mock mode never accesses the real gateway and does not need credentials.
func TestLiveMagpieAGYACP(t *testing.T) {
	runLiveMagpieAGYACP(t, false, false)
}

// The original-context regression requires a real channel Hub fixture but
// a synthetic upstream. It never sends the full channel prompt to a model.
func TestLiveMagpieAGYOriginalContextACP(t *testing.T) {
	if os.Getenv("CODEBAY_MAGPIE_AGY_ORIGINAL") != "1" {
		t.Skip("opt-in original-context ACP mock")
	}
	runLiveMagpieAGYACP(t, true, false)
}

// Actual AGY round-trip with a synthetic signed tool call; separate from
// the production prompt (which explicitly asks for no tools).
func TestLiveMagpieAGYSignedToolACP(t *testing.T) {
	if os.Getenv("CODEBAY_MAGPIE_AGY_SIGNED") != "1" {
		t.Skip("opt-in signed Google tool mock")
	}
	runLiveMagpieAGYACP(t, false, true)
}
func runLiveMagpieAGYACP(t *testing.T, original, signed bool) {
	if os.Getenv("CODEBAY_LIVE_MAGPIE_AGY_ACP") != "1" {
		t.Skip("opt-in real AGY ACP smoke")
	}
	exe, err := exec.LookPath("agy")
	if err != nil {
		t.Fatal("AGY missing")
	}
	mcpExe := os.Getenv("CODEBAY_MAGPIE_MCP_EXE")
	if mcpExe == "" {
		t.Fatal("real isolated headless CodeBay required")
	}
	mock := os.Getenv("CODEBAY_MAGPIE_AGY_LOCAL_MOCK") == "1"
	setupOnly := os.Getenv("CODEBAY_MAGPIE_AGY_SETUP_ONLY") == "1"
	legacy := os.Getenv("CODEBAY_MAGPIE_AGY_NATIVE_CONFIG") == "1"
	key := os.Getenv("CODEBAY_MAGPIE_KEY")
	if (original || signed) && !mock {
		t.Fatal("original-context regression must use local mock")
	}
	if mock {
		key = "synthetic-key"
	} else if key == "" {
		t.Fatal("authorized gateway key required")
	}
	home := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", filepath.Join(home, "codebay"))
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	model := os.Getenv("CODEBAY_MAGPIE_MODEL")
	if mock {
		model = "provider-a/deepseek-flash"
	}
	if model == "" || strings.ContainsAny(model, "\r\n\"") {
		t.Fatal("authorized gateway model required")
	}
	picker := "magpie/" + model
	managed := os.Getenv("CODEBAY_MAGPIE_AGY_DIRECT") != "1"
	var originalFixture *channelcontext.Fixture
	var req channels.TurnRequest
	if original {
		originalFixture = channelcontext.New(t, "antigravity", managed)
		req = originalFixture.Cold
	}
	coldMarker, warmMarker := "CODEBAY-AGY-ALPHA", "CODEBAY-ORIGINAL-WARM-73"
	if original {
		coldMarker = "CODEBAY-ORIGINAL-COLD-42"
	}
	var coldWire, warmWire, recoveryWire, channelWire, coldExact, warmExact atomic.Bool
	var expectedCold, expectedWarm atomic.Value
	if original {
		expectedCold.Store(req.Prompt)
	}
	var maxRequestBytes atomic.Int64
	var maxContents atomic.Int64
	var sentTool, gotSignature, gotToolResult atomic.Bool
	var toolCalls atomic.Int64
	const signature = "Zml4dHVyZS1zaWc="
	const toolResult = "CODEBAY-SIGNED-TOOL-RESULT"

	gatewayURL := "http://127.0.0.1:3425"
	geminiURL := gatewayURL
	var geminiCalls, gatewayCalls atomic.Int64
	if mock {
		// Independent origins establish which variable controls model HTTP calls.
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gatewayCalls.Add(1)
			http.Error(w, "wrong fixture endpoint", 400)
		}))
		defer gateway.Close()
		gatewayURL = gateway.URL
		gemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			geminiCalls.Add(1)
			if r.Method != "POST" || r.URL.Path != "/v1beta/models/"+model+":streamGenerateContent" {
				t.Errorf("unexpected mock request path")
				http.Error(w, "incorrect route", 400)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
			if err != nil || len(raw) == 8<<20 {
				t.Errorf("mock request exceeds bound")
				http.Error(w, "fixture body", 400)
				return
			}
			if n := int64(len(raw)); n > maxRequestBytes.Load() {
				maxRequestBytes.Store(n)
			}
			var wire struct {
				Contents []json.RawMessage `json:"contents"`
				System   json.RawMessage   `json:"systemInstruction"`
				Tools    []struct {
					Declarations []struct {
						Name string `json:"name"`
					} `json:"functionDeclarations"`
				} `json:"tools"`
			}
			if json.Unmarshal(raw, &wire) != nil {
				t.Error("invalid Google wire JSON")
				http.Error(w, "fixture body", 400)
				return
			}
			if n := int64(len(wire.Contents)); n > maxContents.Load() {
				maxContents.Store(n)
			}
			// AGY does not advertise every MCP tool as a separate function. It
			// advertises call_mcp_tool and enumerates the servers/tools in its system
			// instruction. Validate both halves, not just a mention in the user prompt.
			genericMCP := false
			for _, tool := range wire.Tools {
				for _, f := range tool.Declarations {
					if f.Name == "call_mcp_tool" {
						genericMCP = true
					}
					if strings.Contains(f.Name, "context_read") {
						recoveryWire.Store(true)
					}
					if strings.Contains(f.Name, "channel") {
						channelWire.Store(true)
					}
				}
			}
			system := string(wire.System)
			if genericMCP && strings.Contains(system, "codebay-channel") {
				channelWire.Store(true)
			}
			if genericMCP && strings.Contains(system, "codebay-context") && strings.Contains(system, "context_read") {
				recoveryWire.Store(true)
			}
			text := string(raw)
			if original {
				for _, entry := range wire.Contents {
					var content struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					}
					if json.Unmarshal(entry, &content) != nil {
						continue
					}
					for _, part := range content.Parts {
						if cold, ok := expectedCold.Load().(string); ok && strings.Contains(part.Text, cold) {
							coldExact.Store(true)
						}
						if warm, ok := expectedWarm.Load().(string); ok && strings.Contains(part.Text, warm) {
							warmExact.Store(true)
						}
					}
				}
			}
			reply := coldMarker
			if strings.Contains(text, coldMarker) {
				coldWire.Store(true)
			}
			if original && strings.Contains(text, warmMarker) {
				warmWire.Store(true)
				reply = warmMarker
			}
			w.Header().Set("Content-Type", "text/event-stream")
			// Smooth normal Google stream with an actual usage sample.
			res := map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"text": reply}}}, "finishReason": "STOP", "index": 0}}, "usageMetadata": map[string]any{"promptTokenCount": 42, "candidatesTokenCount": 5, "totalTokenCount": 47}}
			if signed && genericMCP && sentTool.CompareAndSwap(false, true) {
				res = map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"role": "model", "parts": []any{map[string]any{"functionCall": map[string]any{"name": "call_mcp_tool", "args": map[string]any{"ServerName": "codebay-channel", "ToolName": "member_list", "Arguments": map[string]any{}}}, "thoughtSignature": signature}}}, "finishReason": "STOP", "index": 0}}, "usageMetadata": map[string]any{"promptTokenCount": 42, "candidatesTokenCount": 5, "totalTokenCount": 47}}
			} else if signed && genericMCP {
				if strings.Contains(text, signature) {
					gotSignature.Store(true)
				}
				if strings.Contains(text, toolResult) {
					gotToolResult.Store(true)
				}
			}
			body, _ := json.Marshal(res)
			w.Write(append(append([]byte("data: "), body...), []byte("\n\n")...))
		}))
		defer gemini.Close()
		geminiURL = gemini.URL
	}
	// Match only the genuine Magpie-generated entry, without copying a user's
	// actual AGY settings, customizations, login, conversation or project.
	config := map[string]any{"model": picker, "modelProvider": "gemini", "customModelsConfig": map[string]any{"customModels": map[string]any{picker: map[string]any{"apiProvider": "API_PROVIDER_GOOGLE_GEMINI", "maxTokens": 1000000, "modelName": model}}}}
	raw, _ := json.Marshal(config)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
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
		if original {
			if c.Name == "_capabilities" {
				capabilityCalls.Add(1)
			}
			return originalFixture.Tool(ticket, c)
		}
		if c.Name == "_capabilities" {
			capabilityCalls.Add(1)
			return channelmcp.Result{Text: `{"shared_chat":true,"shared_workspace":true,"shared_files":false,"relay":false,"cron":false}`}
		}
		if signed && c.Name == "member_list" {
			toolCalls.Add(1)
			return channelmcp.Result{Text: toolResult}
		}
		return channelmcp.Result{Error: "synthetic fixture denies channel data"}
	})
	e := contextengine.New(contextengine.Options{Dir: filepath.Join(home, "engine"), Exe: mcpExe})
	s.SetContextEngine(acpservice.NewBuiltinContextEngine(e))
	defer e.Close()
	defer s.CloseAll()
	engineKind := ""
	if managed {
		engineKind = acpservice.ContextEngineBuiltin
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "CODEBAY_DATA_DIR=" + filepath.Join(home, "codebay"), "GEMINI_API_KEY=" + key, "GOOGLE_GEMINI_BASE_URL=" + geminiURL, "TERM=dumb"}
	selectedModel := model
	if legacy {
		selectedModel = picker
	} else {
		env = append(env, "AGY_ACP_ENABLE_GATEWAY_AUTH=1", "AGY_LLM_GATEWAY_URL="+gatewayURL+"/v1", "AGY_LLM_GATEWAY_API_KEY="+key, "AGY_LLM_GATEWAY_MODELS="+model)
	}
	id := "chan:fixture:topic:member"
	project, attempt, cwd, turn, prompt := "ch:fixture", "fixture", t.TempDir(), int64(1), "Do not use tools. Reply exactly "+coldMarker+"."
	if original {
		id = req.SessionKey
		project = "ch:" + req.Channel.ID
		attempt = req.Attempt
		cwd = req.EffectiveWorkDir
		turn = req.MessageID
		prompt = req.Prompt
	}
	if signed {
		prompt = "Call the synthetic channel member_list read-only MCP tool, then reply " + coldMarker + "."
	}
	var hardRules, turnRules []policy.Rule
	rounds := 1
	if original {
		hardRules = channels.MemberEffectivePolicies(req.Channel, req.Member)
		turnRules = channels.ReadOnlyTurnPolicies(req.Member.Remote)
		rounds = 2
	}
	completed := 0

	start := time.Now()
	var ready, promptStart time.Time
	sent := false
	entryStart := 0
	timeline := map[int]acp.Entry{}
	if err := s.StartOwnedChannel(acpservice.StartParams{ID: id, ProjectID: project, ChannelAttempt: attempt, ChannelTurn: turn, Agent: "antigravity", Cwd: cwd, Argv: []string{exe, "acp", "--disable-telemetry", "--include-default-customizations=false"}, Env: env, Model: selectedModel, BillionContext: managed, ContextEngine: engineKind, AutoApprove: signed, Policies: hardRules, TurnPolicies: turnRules}); err != nil {
		t.Fatal("cannot start isolated AGY")
	}
	deadline := time.After(65 * time.Second)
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
				var words []string
				for _, word := range []string{"initialize", "session", "permission", "authentication", "login", "timeout", "deadline", "mcp", "invalid", "model", "provider", "connect", "unavailable", "eof", "closed", "missing", "unsupported", "failed", "configuration", "not found", "400", "401", "403", "404", "429", "500", "502", "503"} {
					if strings.Contains(diag, word) {
						words = append(words, word)
					}
				}
				t.Fatalf("AGY failed after %dms categories=%v requests=%d", time.Since(start).Milliseconds(), words, geminiCalls.Load())
			}
			if status.Status == acpservice.StatusReady && !sent {
				ready = time.Now()
				cfg, _, _, _ := s.SessionConfigOptions(id)
				selected := false
				effortPresent := false
				if opt, ok := acp.FindConfig(cfg, "model"); ok {
					selected = strings.Trim(opt.CurrentValue, "\"") == selectedModel
				}
				_, effortPresent = acp.FindConfig(cfg, "thought_level")
				entryStart = len(timeline)
				attached := capabilityCalls.Load() > 0
				t.Logf("AGY READY managed=%t setup_ms=%d model_verified=%t effort_option=%t mcp_attached=%t capability_calls=%d", managed, ready.Sub(start).Milliseconds(), selected, effortPresent, attached, capabilityCalls.Load())
				if !attached || capabilityCalls.Load() == 0 {
					t.Fatal("channel MCP not verified")
				}
				if legacy {
					if selected {
						t.Fatal("native CLI config unexpectedly recognized by ACP; update fixture")
					}
					return
				}
				if !selected {
					t.Fatal("requested DeepSeek model not selected; no prompt")
				}
				if setupOnly {
					return
				}
				sent = true
				promptStart = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: attempt, ChannelTurn: turn, Text: prompt, TurnPolicies: turnRules}); err != nil {
					t.Fatal("prompt rejected")
				}
				continue
			}
			if status.Reason != protocol.ReasonTurnComplete || !sent {
				continue
			}
			fact := false
			replyText := ""
			marker := coldMarker
			if completed > 0 {
				marker = warmMarker
			}
			for i := entryStart; i < len(timeline); i++ {
				entry := timeline[i]
				if entry.Kind == acp.EntryAgent {
					replyText += entry.Text
				}
				if entry.Kind == acp.EntryAgent && strings.Contains(entry.Text, marker) {
					fact = true
				}
			}
			provider := status.SessionID
			entryStart = len(timeline)
			snap := status.Context
			if snap == nil {
				t.Fatalf("AGY missing context, fact=%t", fact)
			}
			t.Logf("AGY LIVE round=%d managed=%t setup_ms=%d reply_ms=%d total_ms=%d fact=%t used=%d window=%d proxy=%s input=%d output=%d health=%s reason=%s folds=%d mock=%t gemini_calls=%d gateway_calls=%d", completed+1, managed, ready.Sub(start).Milliseconds(), time.Since(promptStart).Milliseconds(), time.Since(start).Milliseconds(), fact, snap.Used, snap.Size, snap.ProxyUsage, snap.ProxyInput, snap.ProxyOutput, snap.BuiltinHealth, snap.BuiltinReason, snap.FoldedItems, mock, geminiCalls.Load(), gatewayCalls.Load())
			if managed {
				reading := e.Usage(context.Background(), contextengine.UsageQuery{SessionID: id, ProviderID: provider, Start: promptStart.UnixMilli(), End: time.Now().UnixMilli()})
				t.Logf("AGY ROUTE effective_engine_window=%d measured=%s", reading.Window, reading.ProxyUsage)
			}
			if mock && (gatewayCalls.Load() != 0 || geminiCalls.Load() == 0) {
				t.Fatal("AGY did not use configured Gemini base")
			}
			if !fact || (original && !channelcontext.VerifyReply(replyText, marker)) || snap.Managed != managed || managed && (snap.ProxyUsage != "measured" || snap.ProxyInput == 0) {
				t.Fatal("AGY answer or engine accounting failed")
			}
			completed++
			if completed >= rounds {
				if signed {
					t.Logf("AGY SIGNED synthetic_tool_calls=%d signature_preserved=%t tool_result_preserved=%t", toolCalls.Load(), gotSignature.Load(), gotToolResult.Load())
					if toolCalls.Load() != 1 || !gotSignature.Load() || !gotToolResult.Load() {
						t.Fatal("signed AGY MCP history did not round trip")
					}
				}
				if original {
					t.Logf("AGY ORIGINAL wire cold=%t warm=%t channel_schema=%t recovery_schema=%t exact_cold=%t exact_warm=%t max_request_bytes=%d max_contents=%d", coldWire.Load(), warmWire.Load(), channelWire.Load(), recoveryWire.Load(), coldExact.Load(), warmExact.Load(), maxRequestBytes.Load(), maxContents.Load())
					if !coldWire.Load() || !warmWire.Load() || !coldExact.Load() || !warmExact.Load() || !channelWire.Load() || recoveryWire.Load() != managed {
						t.Fatal("original channel prompt or MCP tool schemas missing from wire")
					}
				}
				return
			}
			req = originalFixture.CompleteColdAndNextWithReply(t, replyText)
			expectedWarm.Store(req.Prompt)
			promptStart = time.Now()
			if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: req.Attempt, ChannelTurn: req.MessageID, Text: req.Prompt, TurnPolicies: channels.ReadOnlyTurnPolicies(req.Member.Remote)}); err != nil {
				t.Fatal("warm original prompt rejected")
			}

		case <-deadline:
			t.Fatal("AGY fixture exceeded bounded time")
		}
	}
}
