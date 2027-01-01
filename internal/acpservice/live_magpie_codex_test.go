package acpservice_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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

// Opt-in test of the actual installed Codex ACP adapter through an isolated
// CodeBay channel. Setup-only is the default even when explicitly opted in.
// No existing Codex config, session, credential file or CodeBay state is used.
func TestLiveMagpieCodexACP(t *testing.T) {
	if os.Getenv("CODEBAY_LIVE_MAGPIE_CODEX") != "1" {
		t.Skip("opt-in isolated Codex ACP test")
	}
	key, model := os.Getenv("CODEBAY_MAGPIE_KEY"), os.Getenv("CODEBAY_MAGPIE_MODEL")
	adapter, mcpExe := os.Getenv("CODEBAY_CODEX_ACP_EXE"), os.Getenv("CODEBAY_MAGPIE_MCP_EXE")
	if key == "" || model == "" || strings.ContainsAny(model, "\r\n\"\\") || !filepath.IsAbs(adapter) || !filepath.IsAbs(mcpExe) {
		t.Fatal("missing isolated adapter/gateway setup")
	}
	home, err := os.MkdirTemp("", "codebay-codex-acp-fixture-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// ACP shutdown closes stdin and its dedicated process group, but the
		// adapter's app-server may spend a moment flushing its temporary DB.
		// Retry deletion only on this test's uniquely created temporary HOME.
		for tries := 0; tries < 20; tries++ {
			if err := os.RemoveAll(home); err == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Error("isolated Codex fixture cleanup failed")
	}()
	codexHome := filepath.Join(home, ".codex")
	if err := os.Mkdir(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEBAY_DATA_DIR", filepath.Join(home, "codebay"))
	cfg := fmt.Sprintf(`model = "%s"
model_provider = "magpie"
model_context_window = 1000000
model_max_output_tokens = 512
approval_policy = "never"
sandbox_mode = "read-only"
[model_providers.magpie]
name = "Magpie isolated test"
base_url = "http://127.0.0.1:3425/v1"
env_key = "MAGPIE_GATEWAY_KEY"
wire_api = "responses"
requires_openai_auth = false
`, model)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + codexHome, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "MAGPIE_GATEWAY_KEY=" + key, "MODEL_PROVIDER=magpie", "NO_BROWSER=1", "INITIAL_AGENT_MODE=read-only", "TERM=dumb", "NPM_CONFIG_OFFLINE=true"}
	managed := os.Getenv("CODEBAY_MAGPIE_CODEX_DIRECT") != "1"
	engineKind := ""
	if managed {
		engineKind = acpservice.ContextEngineBuiltin
	}
	events := make(chan any, 1024)
	s := acpservice.New(func(_ string, payload any) {
		select {
		case events <- payload:
		default:
		}
	})
	s.MCP.Executable = mcpExe
	var capabilities, toolCalls atomic.Int64
	var fixture *channelcontext.Fixture
	var req channels.TurnRequest
	marker, prompt := "CODEBAY-ACP-ALPHA", "Do not use tools. Reply exactly CODEBAY-ACP-ALPHA."
	id, project, attempt, cwd := "chan:fixture:topic:codex", "ch:fixture", "fixture", t.TempDir()
	turn := int64(1)
	var rules, turnRules []policy.Rule
	if os.Getenv("CODEBAY_MAGPIE_CODEX_ORIGINAL") == "1" {
		fixture = channelcontext.New(t, "codex", managed)
		req = fixture.Cold
		id, project, attempt, cwd = req.SessionKey, "ch:"+req.Channel.ID, req.Attempt, req.EffectiveWorkDir
		if cwd == "" {
			cwd = req.Member.WorkDir
		}
		turn, prompt, marker = req.MessageID, req.Prompt, channelcontext.ColdMarker
		rules = req.Channel.Policies
		turnRules = channels.ReadOnlyTurnPolicies(req.Member.Remote)
		t.Logf("production channel cold bytes=%d estimated_tokens=%d readonly=%t rules=%d", len(prompt), contextengine.EstimateTokens(prompt), req.ReadOnly, len(rules))
	}
	s.MCP.SetDirectHandler(func(ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
		if fixture != nil {
			if call.Name == "_capabilities" {
				capabilities.Add(1)
			} else {
				toolCalls.Add(1)
			}
			return fixture.Tool(ticket, call)
		}
		if call.Name == "_capabilities" {
			capabilities.Add(1)
			return channelmcp.Result{Text: `{"shared_chat":true,"shared_workspace":true,"shared_files":false,"relay":false,"cron":false}`}
		}
		return channelmcp.Result{Error: "fixture tool disabled"}
	})
	e := contextengine.New(contextengine.Options{Dir: filepath.Join(home, "engine"), Exe: mcpExe})
	s.SetContextEngine(acpservice.NewBuiltinContextEngine(e))
	defer e.Close()
	defer s.CloseAll()
	start := time.Now()
	sent := false
	round, entryStart := 1, 0
	entries := map[int]acp.Entry{}
	attached := false
	var ready, promptSent, markerFirst time.Time
	if err := s.StartOwnedChannel(acpservice.StartParams{ID: id, ProjectID: project, ChannelAttempt: attempt, ChannelTurn: turn, Agent: "codex", Cwd: cwd, Argv: []string{adapter}, Env: env, Model: model, BillionContext: managed, ContextEngine: engineKind, Policies: rules, TurnPolicies: turnRules}); err != nil {
		t.Fatal("isolated startup refused")
	}
	deadline := time.After(80 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatalf("ACP deadline; sent=%t capability_calls=%d", sent, capabilities.Load())
		case ev := <-events:
			// Reconstruct exactly the production event stream, as the UI does.
			switch item := ev.(type) {
			case acpservice.EntryEvent:
				entries[item.Index] = item.Entry
			case acpservice.AppendEvent:
				entry := entries[item.Index]
				entry.Text += item.Text
				entries[item.Index] = entry
			case acpservice.SnapshotEvent:
				entries = map[int]acp.Entry{}
				for i, e := range item.Entries {
					entries[i] = e
				}
			case acpservice.MetaEvent:
				if item.MCPAttached != nil {
					attached = *item.MCPAttached
				}
			}
			if sent && markerFirst.IsZero() {
				for index, entry := range entries {
					if index >= entryStart && entry.Kind == acp.EntryAgent && strings.Contains(entry.Text, marker) {
						markerFirst = time.Now()
						break
					}
				}
			}
			status, ok := ev.(acpservice.StatusEvent)
			if !ok {
				continue
			}

			if status.Status == acpservice.StatusFailed {
				text := strings.ToLower(status.Error)
				var categories []string
				for _, word := range []string{"initialize", "session", "auth", "provider", "model", "mcp", "timeout", "deadline", "not found", "config", "invalid", "unsupported", "connection", "responses", "http", "401", "403", "404", "429", "500", "eof", "internal error", "unknown", "closed", "context"} {
					if strings.Contains(text, word) {
						categories = append(categories, word)
					}
				}
				t.Fatalf("ACP failed after %dms sent=%t categories=%v", time.Since(start).Milliseconds(), sent, categories)
			}
			if status.Status == acpservice.StatusReady && !sent {
				ready = time.Now()
				config, _, _, _ := s.SessionConfigOptions(id)
				opt, ok := acp.FindConfig(config, "model")
				actual := opt.CurrentValue
				var decoded string
				if json.Unmarshal([]byte(actual), &decoded) == nil {
					actual = decoded
				}
				entryStart = len(entries)
				if fixture != nil {
					if err := fixture.Hub.OnSessionIDWithEngine(req.Channel.ID, req.Topic.ID, req.Member.ID, status.SessionID, engineKind); err != nil {
						t.Fatal(err)
					}
					// The adapter may advertise MCP attachment in the subsequent
					// MetaEvent; the active fixture cannot infer tool discovery yet.
				}
				t.Logf("Codex ACP ready managed_requested=%t startup_ms=%d model_option=%t exact_model=%t channel_attached_so_far=%t capability_calls=%d", managed, ready.Sub(start).Milliseconds(), ok, actual == model, attached, capabilities.Load())

				if actual != model {
					t.Fatal("selected model not confirmed; no model request sent")
				}
				if os.Getenv("CODEBAY_MAGPIE_CODEX_PROMPT") != "1" {
					return
				}
				sent = true
				promptSent = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: attempt, ChannelTurn: turn, Text: prompt, TurnPolicies: turnRules}); err != nil {
					t.Fatal("isolated prompt refused")
				}
				continue
			}
			if !sent || status.Reason != protocol.ReasonTurnComplete {
				continue
			}
			visible := false
			var actualReply string
			lastIndex := -1
			for i, entry := range entries {
				if i >= entryStart && i > lastIndex && entry.Kind == acp.EntryAgent && strings.Contains(entry.Text, marker) {
					visible = true
					actualReply = entry.Text
					lastIndex = i
				}
			}
			entryStart = len(entries)
			provider := status.SessionID

			if status.Context == nil {
				t.Fatalf("no context snapshot; fact_ok=%t", visible)
			}
			snap := status.Context
			if !markerFirst.IsZero() {
				t.Logf("Codex first verified marker_ms=%d", markerFirst.Sub(promptSent).Milliseconds())
			}
			t.Logf("Codex ACP completed managed=%t ready_ms=%d reply_ms=%d total_ms=%d fact_ok=%t used=%d window=%d proxy=%s input=%d output=%d health=%s reason=%s", snap.Managed, ready.Sub(start).Milliseconds(), time.Since(promptSent).Milliseconds(), time.Since(start).Milliseconds(), visible, snap.Used, snap.Size, snap.ProxyUsage, snap.ProxyInput, snap.ProxyOutput, snap.BuiltinHealth, snap.BuiltinReason)
			if managed {
				reading := e.Usage(context.Background(), contextengine.UsageQuery{SessionID: id, ProviderID: provider, Start: promptSent.UnixMilli(), End: time.Now().UnixMilli()})
				t.Logf("Codex ACP route engine_window=%d proxy=%s input=%d", reading.Window, reading.ProxyUsage, reading.Input)
			}
			if fixture != nil {
				t.Logf("production channel round=%d exact_reply=%t channel_attached=%t channel_capability_calls=%d channel_tool_calls=%d", round, channelcontext.VerifyReply(actualReply, marker), attached, capabilities.Load(), toolCalls.Load())
				if !channelcontext.VerifyReply(actualReply, marker) {
					t.Fatal("production prompt exact acceptance not met")
				}
			} else if !visible {
				t.Fatal("synthetic fact did not match")
			}
			if managed && (!snap.Managed || snap.ProxyUsage != "measured" || snap.ProxyInput == 0) {
				t.Fatal("managed Codex request bypassed actual proxy metering")
			}
			if fixture != nil && managed && round == 1 && os.Getenv("CODEBAY_MAGPIE_CODEX_WARM") == "1" {
				req = fixture.CompleteColdAndNextWithReply(t, actualReply)
				if req.ResetSession {
					t.Fatal("production warm delta unexpectedly resets session")
				}
				round++
				marker, prompt, attempt, turn = channelcontext.WarmMarker, req.Prompt, req.Attempt, req.MessageID
				markerFirst = time.Time{}
				t.Logf("production channel warm bytes=%d estimated_tokens=%d readonly=%t", len(prompt), contextengine.EstimateTokens(prompt), req.ReadOnly)
				promptSent = time.Now()
				if err := s.PromptOwnedChannel(acpservice.PromptParams{ID: id, ChannelAttempt: attempt, ChannelTurn: turn, Text: prompt, TurnPolicies: turnRules}); err != nil {
					t.Fatal("production warm prompt refused")
				}
				continue
			}
			return
		}
	}
}
